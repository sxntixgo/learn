import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import { createCourse, createUser, enrolUser, loggedInUser, login, type FixtureCourse } from './lib/fixtures.ts';

// Progress contracts (design §9.1): one row per (user, lesson), idempotent
// writes, an append-only activity_events trail emitted only on the transition
// INTO complete. The load-bearing lines a Go port has to reproduce:
//   - body validation runs before ANY lookup — even an unknown course 400s;
//   - completion by direct action is reserved to kind = 'lesson' (409 else);
//   - seconds_spent replaces, last_position coalesces — different update
//     semantics on adjacent columns of the same statement.

const url = () => inject('CONTRACT_API_URL');

let db: Pool;
beforeAll(() => {
  db = createDb(inject('CONTRACT_DB_URL'));
});
afterAll(async () => {
  await db.end();
});

async function studentClient() {
  return loggedInUser(db, url(), { roles: ['student'] });
}

/** The actor's activity_events for one lesson, as plain rows. */
async function eventsFor(userId: string, lessonId: string) {
  const res = await db.query(
    `select type, course_id, lesson_id, meta from activity_events where user_id = $1 and lesson_id = $2 order by occurred_at`,
    [userId, lessonId],
  );
  return res.rows;
}

describe('POST /api/v1/courses/:courseSlug/lessons/:lessonSlug/progress', () => {
  it('validates the body before looking anything up', async () => {
    const client = await studentClient();

    // Unknown course, invalid state — the 400 wins. Order matters to a port:
    // `Invalid state` must precede the course/lesson lookups.
    const badState = await client.post('/api/v1/courses/no-such/lessons/nope/progress', { state: 'nearly' });
    expect(badState.status).toBe(400);
    expect(badState.json).toEqual({ message: 'Invalid state: nearly' }); // the bad value verbatim, stringified

    for (const secondsSpent of [-1, 1.5, '30', {}]) {
      const res = await client.post('/api/v1/courses/no-such/lessons/nope/progress', { secondsSpent });
      expect(res.status).toBe(400);
      expect(res.json).toEqual({ message: 'secondsSpent must be a non-negative integer' });
    }

    // Well-formed body, unknown course => now the lookup answers.
    const noCourse = await client.post('/api/v1/courses/no-such/lessons/x/progress', { state: 'in_progress' });
    expect(noCourse.status).toBe(404);
    expect(noCourse.json).toEqual({ message: 'Course not found: no-such' });

    const course = await createCourse(db, { visibility: 'open', lessons: [{ slug: 'p1' }] });
    // Archived lesson (and archived module) are invisible here exactly as on
    // the GET lesson route.
    const archived = await createCourse(db, {
      visibility: 'open',
      lessons: [
        { slug: 'gone', archived: true },
        { slug: 'under-archived-module', module: { key: 'm-old' } },
      ],
    });
    await db.query(`update modules set archived_at = now() where course_id = $1 and key = 'm-old'`, [archived.id]);

    for (const [target, slug] of [
      [course, 'gone'],
      [archived, 'under-archived-module'],
    ] as [FixtureCourse, string][]) {
      const res = await client.post(`/api/v1/courses/${target.slug}/lessons/${slug}/progress`, { state: 'in_progress' });
      expect(res.status).toBe(404);
      expect(res.json).toEqual({ message: `Lesson not found: ${slug}` });
    }

    // Policy runs AFTER the lookups: anonymous on a real open lesson 403s.
    const anon = await createClient(url()).post(`/api/v1/courses/${course.slug}/lessons/p1/progress`, {});
    expect(anon.status).toBe(403);
    expect(anon.json).toEqual({ message: 'Forbidden' });

    // lesson:progress:write is a student SELF cell — operators have none.
    for (const roles of [['admin'], ['teacher']]) {
      const actor = await loggedInUser(db, url(), { roles });
      const res = await actor.post(`/api/v1/courses/${course.slug}/lessons/p1/progress`, { state: 'in_progress' });
      expect(res.status).toBe(403);
    }
  });

  it('creates an in_progress row from an empty body, with the exact response shape', async () => {
    const course = await createCourse(db, { visibility: 'open', lessons: [{ slug: 'l' }] });
    const client = await studentClient();

    const res = await client.post(`/api/v1/courses/${course.slug}/lessons/l/progress`, {});
    expect(res.status).toBe(200);
    const body = res.json as Record<string, unknown>;
    expect(Object.keys(body)).toEqual(['state', 'lastPosition', 'secondsSpent', 'completedAt', 'updatedAt', 'awarded']);
    // No state given => a brand-new row starts in_progress (a revisit of a
    // complete lesson without `state` keeps it complete — tested below).
    expect(body.state).toBe('in_progress');
    expect(body.lastPosition).toBeNull();
    expect(body.secondsSpent).toBe(0);
    expect(body.completedAt).toBeNull();
    expect(new Date(String(body.updatedAt)).getTime()).not.toBeNaN();
    // Nothing is configured to be awarded in this database.
    expect(body.awarded).toEqual({ badges: [], degrees: [] });

    const rows = await db.query('select state, seconds_spent from lesson_progress where lesson_id = $1', [course.lessons[0]!.id]);
    expect(rows.rows).toHaveLength(1); // upsert target (user_id, lesson_id)

    // An in_progress write emits NO activity event — only completion does.
    const studentId = await db.query(
      `select u.id from users u join lesson_progress lp on lp.user_id = u.id where lp.lesson_id = $1`,
      [course.lessons[0]!.id],
    );
    expect(await eventsFor(studentId.rows[0].id, course.lessons[0]!.id)).toEqual([]);

    // The write is visible through the lesson GET's `progress` field…
    const lesson = (await client.get(`/api/v1/courses/${course.slug}/lessons/l`)).json as { progress: unknown };
    expect(lesson.progress).toEqual({ state: 'in_progress', lastPosition: null });

    // …and through the course rollup, with state defaulting to not_started
    // for untouched lessons.
    const rollup = await client.get(`/api/v1/courses/${course.slug}/progress`);
    expect(rollup.status).toBe(200);
    expect(Object.keys(rollup.json as object)).toEqual(['totalLessons', 'completedLessons', 'percent', 'lessons']);
  });

  it('records completion once: idempotent `complete`, one activity event, preserved timestamp', async () => {
    const course = await createCourse(db, { visibility: 'open', lessons: [{ slug: 'l' }] });
    const lessonId = course.lessons[0]!.id;
    const client = await studentClient();

    const first = await client.post(`/api/v1/courses/${course.slug}/lessons/l/progress`, { state: 'complete' });
    expect(first.status).toBe(200);
    const body = first.json as Record<string, unknown>;
    expect(body.state).toBe('complete');
    expect(new Date(String(body.completedAt)).getTime()).not.toBeNaN();

    // The trail row the API itself never reads back here — DB-only proof.
    const userId = (await db.query('select user_id from lesson_progress where lesson_id = $1', [lessonId])).rows[0].user_id;
    expect(await eventsFor(userId, lessonId)).toEqual([{ type: 'lesson_completed', course_id: course.id, lesson_id: lessonId, meta: {} }]);

    // Repeat identical request: still one row, completed_at NOT moved (§6),
    // and NO second event — the transition is what emits, not the write.
    const second = (await client.post(`/api/v1/courses/${course.slug}/lessons/l/progress`, { state: 'complete' })).json as Record<
      string,
      unknown
    >;
    expect(second.completedAt).toBe(body.completedAt);
    expect((await db.query('select count(*)::int as n from lesson_progress where lesson_id = $1', [lessonId])).rows[0].n).toBe(1);
    const events = await db.query(`select count(*)::int as n from activity_events where user_id = $1 and type = 'lesson_completed'`, [
      userId,
    ]);
    expect(events.rows[0].n).toBe(1);

    // Omitting `state` on a complete lesson does NOT demote it.
    const revisit = (await client.post(`/api/v1/courses/${course.slug}/lessons/l/progress`, { lastPosition: 'p:01:00' })).json as {
      state: string;
      completedAt: string;
      lastPosition: string;
    };
    expect(revisit.state).toBe('complete');
    expect(revisit.completedAt).toBe(body.completedAt); // completion survives
    expect(revisit.lastPosition).toBe('p:01:00');

    // Going BACK to in_progress clears completed_at (the column follows the
    // state), but activity_events is append-only: the event stays.
    const back = (await client.post(`/api/v1/courses/${course.slug}/lessons/l/progress`, { state: 'in_progress' })).json as {
      state: string;
      completedAt: unknown;
    };
    expect(back).toMatchObject({ state: 'in_progress', completedAt: null });
    const events2 = await db.query(`select count(*)::int as n from activity_events where user_id = $1 and type = 'lesson_completed'`, [
      userId,
    ]);
    expect(events2.rows[0].n).toBe(1); // history is not rewritten

    // Completing a second time after the demotion counts as a NEW transition.
    await client.post(`/api/v1/courses/${course.slug}/lessons/l/progress`, { state: 'complete' });
    const events3 = await db.query(`select count(*)::int as n from activity_events where user_id = $1 and type = 'lesson_completed'`, [
      userId,
    ]);
    expect(events3.rows[0].n).toBe(2);
  });

  it('replaces seconds_spent but only ever improves last_position', async () => {
    const course = await createCourse(db, { visibility: 'open', lessons: [{ slug: 'l' }] });
    const client = await studentClient();
    const post = (body: unknown) => client.post(`/api/v1/courses/${course.slug}/lessons/l/progress`, body);

    const a = (await post({ lastPosition: 'p:00:30', secondsSpent: 42 })).json as Record<string, unknown>;
    expect(a).toMatchObject({ lastPosition: 'p:00:30', secondsSpent: 42 });

    // Omitted => preserved (coalesce on update; the insert default 0 only
    // applies to rows that never existed).
    const b = (await post({ state: 'in_progress' })).json as Record<string, unknown>;
    expect(b).toMatchObject({ lastPosition: 'p:00:30', secondsSpent: 42 });

    // Provided => REPLACED, not accumulated — an explicit 0 replaces too.
    const c = (await post({ secondsSpent: 7 })).json as Record<string, unknown>;
    expect(c.secondsSpent).toBe(7);
    const d = (await post({ secondsSpent: 0 })).json as Record<string, unknown>;
    expect(d.secondsSpent).toBe(0);

    // last_position can never be CLEARED through this endpoint: an explicit
    // null coalesces to the stored value just like an omitted one.
    const e = (await post({ lastPosition: null })).json as Record<string, unknown>;
    expect(e.lastPosition).toBe('p:00:30');

    // And a non-null write moves it anywhere — "position" is opaque text.
    const f = (await post({ lastPosition: 'backwards:on' })).json as Record<string, unknown>;
    expect(f.lastPosition).toBe('backwards:on');
  });

  it('refuses to complete exercises and quizzes with a 409 naming the kind', async () => {
    const course = await createCourse(db, {
      visibility: 'open',
      lessons: [
        { slug: 'ex', kind: 'exercise' },
        { slug: 'qz', kind: 'quiz' },
        { slug: 'ls', kind: 'lesson' },
      ],
    });
    const client = await studentClient();

    for (const [slug, kind] of [
      ['ex', 'exercise'],
      ['qz', 'quiz'],
    ]) {
      const res = await client.post(`/api/v1/courses/${course.slug}/lessons/${slug}/progress`, { state: 'complete' });
      expect(res.status).toBe(409);
      expect(res.json).toEqual({
        message: `Only lessons of kind "lesson" can be marked complete directly; this lesson is kind "${kind}", which completes through its own mechanism, not this endpoint.`,
      });
    }

    // The 409 writes NOTHING: no progress row at all for the exercise.
    const ex = await db.query(
      `select count(*)::int as n from lesson_progress lp join lessons l on l.id = lp.lesson_id
       where l.slug = 'ex' and l.course_id = $1`,
      [course.id],
    );
    expect(ex.rows[0].n).toBe(0);

    // in_progress on an exercise is fine — only `complete` is gated.
    expect((await client.post(`/api/v1/courses/${course.slug}/lessons/ex/progress`, { state: 'in_progress' })).status).toBe(200);

    // And a real lesson still completes next door.
    expect((await client.post(`/api/v1/courses/${course.slug}/lessons/ls/progress`, { state: 'complete' })).status).toBe(200);
  });

  it('refuses both progress doors on a hidden course a stranger cannot find', async () => {
    const owner = await createUser(db, { roles: ['teacher', 'student'] });
    const hidden = await createCourse(db, { ownerId: owner.id, lessons: [{ slug: 'secret' }] });
    const client = await studentClient();

    // The read doors 404 on this course (§5 visibility) — the progress
    // routes hide it the same way instead of taking writes by slug.
    expect((await client.get(`/api/v1/courses/${hidden.slug}`)).status).toBe(404);

    const write = await client.post(`/api/v1/courses/${hidden.slug}/lessons/secret/progress`, { state: 'complete' });
    expect(write.status).toBe(404);
    expect(write.json).toEqual({ message: `Course not found: ${hidden.slug}` });

    // And the rollup hides too — a stranger cannot even learn it exists.
    const rollup = await client.get(`/api/v1/courses/${hidden.slug}/progress`);
    expect(rollup.status).toBe(404);
    expect(rollup.json).toEqual({ message: `Course not found: ${hidden.slug}` });

    // The OWNER keeps both doors open — hiding means "not visible to
    // strangers", never "not operable by the account that owns it" (it
    // discovers via manage:read and writes with its student cell).
    const ownerClient = await createClient(url());
    expect((await login(ownerClient, owner.email, owner.password)).status).toBe(200);
    expect((await ownerClient.post(`/api/v1/courses/${hidden.slug}/lessons/secret/progress`, { state: 'complete' })).status).toBe(200);
    expect(((await ownerClient.get(`/api/v1/courses/${hidden.slug}/progress`)).json as { completedLessons: number })
      .completedLessons).toBe(1);
  });

  it('is invisible to one student and unforgeable for another', async () => {
    const course = await createCourse(db, { visibility: 'open', lessons: [{ slug: 'l' }] });
    const a = await studentClient();
    const b = await studentClient();

    await a.post(`/api/v1/courses/${course.slug}/lessons/l/progress`, { state: 'complete' });

    // B's rollup is untouched — no cross-user bleed in either direction.
    const forB = (await b.get(`/api/v1/courses/${course.slug}/progress`)).json as { lessons: unknown[] };
    expect(forB.lessons).toEqual([{ slug: 'l', kind: 'lesson', state: 'not_started' }]);

    // The write always keys off the AUTHENTICATED actor; there is no userId
    // in the contract to forge with (a body field named userId is ignored).
    const forged = await b.post(`/api/v1/courses/${course.slug}/lessons/l/progress`, { state: 'complete', userId: 'someone-else' });
    expect(forged.status).toBe(200);
    const forBAgain = (await b.get(`/api/v1/courses/${course.slug}/progress`)).json as { completedLessons: number };
    expect(forBAgain.completedLessons).toBe(1); // B completed it, not A — and A's row is still 1 event each
  });
});

describe('GET /api/v1/courses/:courseSlug/progress', () => {
  async function enrolledWithProgress() {
    const course = await createCourse(db, {
      visibility: 'open',
      lessons: [
        { slug: 'a1', module: { key: 'm1' } },
        { slug: 'a2', module: { key: 'm1' }, kind: 'exercise' },
        { slug: 'b1', module: { key: 'm2' } },
        { slug: 'archived', archived: true },
      ],
    });
    await db.query(`update lessons set archived_at = now() where course_id = $1 and slug = 'archived'`, [course.id]);
    return course;
  }

  it('answers an unknown course with a 404 before policy — anonymous gets the policy 403', async () => {
    const student = await studentClient();
    const missing = await student.get('/api/v1/courses/no-such/progress');
    expect(missing.status).toBe(404); // even a student with nothing to read gets not-found, not Forbidden
    expect(missing.json).toEqual({ message: 'Course not found: no-such' });

    const open = await createCourse(db, { visibility: 'open', lessons: [{ slug: 'l' }] });
    const anon = await createClient(url()).get(`/api/v1/courses/${open.slug}/progress`);
    expect(anon.status).toBe(403); // the course exists; anonymous simply has no cell
    expect(anon.json).toEqual({ message: 'Forbidden' });

    for (const roles of [['admin'], ['teacher']]) {
      const actor = await loggedInUser(db, url(), { roles });
      expect((await actor.get(`/api/v1/courses/${open.slug}/progress`)).status).toBe(403);
    }
  });

  it('rolls up state per lesson in reading order, with rounded percent', async () => {
    const course = await enrolledWithProgress();
    const client = await studentClient();

    // Nothing touched yet: everyone is not_started and the floor is 0.
    const empty = (await client.get(`/api/v1/courses/${course.slug}/progress`)).json as Record<string, unknown>;
    expect(empty).toEqual({
      totalLessons: 3, // archived lesson excluded; ARCHIVED MODULES too — see below
      completedLessons: 0,
      percent: 0,
      lessons: [
        { slug: 'a1', kind: 'lesson', state: 'not_started' },
        { slug: 'a2', kind: 'exercise', state: 'not_started' },
        { slug: 'b1', kind: 'lesson', state: 'not_started' },
      ],
    });

    await client.post(`/api/v1/courses/${course.slug}/lessons/a1/progress`, { state: 'complete' });
    await client.post(`/api/v1/courses/${course.slug}/lessons/b1/progress`, { state: 'in_progress' });

    const mid = (await client.get(`/api/v1/courses/${course.slug}/progress`)).json as Record<string, unknown>;
    // 1 of 3 => Math.round(33.33) = 33 — rounding, not flooring.
    expect(mid).toEqual({
      totalLessons: 3,
      completedLessons: 1,
      percent: 33,
      lessons: [
        { slug: 'a1', kind: 'lesson', state: 'complete' },
        { slug: 'a2', kind: 'exercise', state: 'not_started' },
        { slug: 'b1', kind: 'lesson', state: 'in_progress' },
      ],
    });

    // in_progress is NOT completion for the rollup; only complete counts.
    await client.post(`/api/v1/courses/${course.slug}/lessons/a2/progress`, { state: 'in_progress' });
    const still = (await client.get(`/api/v1/courses/${course.slug}/progress`)).json as { percent: number };
    expect(still.percent).toBe(33);

    // 2/3 => Math.round(66.67) = 67 — rounding goes both ways.
    await client.post(`/api/v1/courses/${course.slug}/lessons/b1/progress`, { state: 'complete' });
    const two = (await client.get(`/api/v1/courses/${course.slug}/progress`)).json as { percent: number; completedLessons: number };
    expect(two).toMatchObject({ completedLessons: 2, percent: 67 });

    // A lesson under an ARCHIVED module leaves the rollup entirely — even a
    // completed one. (Contrast with GET /courses' catalog counts.)
    await db.query(`update modules set archived_at = now() where course_id = $1 and key = 'm2'`, [course.id]);
    const after = (await client.get(`/api/v1/courses/${course.slug}/progress`)).json as {
      totalLessons: number;
      completedLessons: number;
      percent: number;
    };
    expect(after).toMatchObject({ totalLessons: 2, completedLessons: 1, percent: 50 });

    // A course with no visible lessons has percent 0 and never divides by zero.
    const bare = await createCourse(db, { visibility: 'open' });
    expect((await client.get(`/api/v1/courses/${bare.slug}/progress`)).json).toEqual({
      totalLessons: 0,
      completedLessons: 0,
      percent: 0,
      lessons: [],
    });

    // The rollup agrees with /me/courses for enrolled students.
    const member = await createUser(db);
    await enrolUser(db, member.id, course.id);
    const memberClient = await loginFor(member.email, member.password);
    await memberClient.post(`/api/v1/courses/${course.slug}/lessons/a1/progress`, { state: 'complete' });
    const mine = ((await memberClient.get('/api/v1/me/courses')).json as Record<string, unknown>[]).find(
      (r) => r.slug === course.slug,
    )!;
    expect(mine).toMatchObject({ totalLessons: 2, completedLessons: 1, percent: 50 }); // same archived-module rule
  });

  it('reports only the caller’s own progress — there is no way to ask about another user', async () => {
    const course = await enrolledWithProgress();
    const a = await studentClient();
    await a.post(`/api/v1/courses/${course.slug}/lessons/a1/progress`, { state: 'complete' });

    // A query parameter naming another user changes nothing (and is not an
    // error): the route reads only the session.
    const b = await studentClient();
    const withParam = await b.get(`/api/v1/courses/${course.slug}/progress?userId=whatever`);
    expect((withParam.json as { completedLessons: number }).completedLessons).toBe(0);

    // Enrolment is not required to read one's own rollup either.
    const stranger = await studentClient();
    expect((await stranger.get(`/api/v1/courses/${course.slug}/progress`)).status).toBe(200);
  });
});

// --- helpers ----------------------------------------------------------------

async function loginFor(email: string, password: string) {
  const client = createClient(url());
  const res = await client.post('/api/v1/auth/login', { email, password });
  if (res.status !== 200) throw new Error(`login failed (${res.status}): ${res.text}`);
  return client;
}
