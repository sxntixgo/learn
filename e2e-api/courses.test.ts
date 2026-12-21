import { randomUUID } from 'node:crypto';
import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import { createCourse, createUser, enrolUser, loggedInUser, setRoles } from './lib/fixtures.ts';
import { uniqueSuffix } from './lib/server.ts';

// Catalog, detail, lesson, enrolment and course-management contracts.
// The lines a Go port has to reproduce:
//   - the 404-vs-403 line for hidden courses (a 403 would confirm existence),
//   - course:list is student-only (§5.1: an admin's door is /courses/manage,
//     which itself denies with a 404, never a 403),
//   - restricted courses are READABLE by any student; only ENROLMENT needs
//     the invite that does not exist yet,
//   - quiz choices lose `correct` at the edge but keep it in the database.

const url = () => inject('CONTRACT_API_URL');

let db: Pool;
beforeAll(() => {
  db = createDb(inject('CONTRACT_DB_URL'));
});
afterAll(async () => {
  await db.end();
});

describe('GET /api/v1/courses', () => {
  it('refuses anonymous, admin and teacher-only callers with the floor 403', async () => {
    const anonymous = createClient(url());
    expect(await anonymous.get('/api/v1/courses')).toMatchObject({ status: 403, json: { message: 'Forbidden' } });

    for (const roles of [['admin'], ['teacher']]) {
      const client = await loggedInUser(db, url(), { roles });
      const res = await client.get('/api/v1/courses');
      expect(res.status).toBe(403);
      // The catalog is the browse-to-enrol surface; §5.1 gives operators no
      // cell there — an admin is not a superset of student.
      expect(res.json).toEqual({ message: 'Forbidden' });
    }
  });

  it('lists open courses to every student and hidden ones only to their owner', async () => {
    const s = uniqueSuffix();
    const owner = await createUser(db); // a plain student owns a hidden course
    const other = await createUser(db);


    const alpha = await createCourse(db, {
      visibility: 'open',
      slug: `alpha-${s}`,
      title: `Alpha ${s}`,
      subtitle: 'Sub A',
      description: 'Desc A',
      tags: ['go', 'http'],
      lessons: [{ slug: 'one' }, { slug: 'two' }],
    });
    const bravo = await createCourse(db, { visibility: 'open', slug: `bravo-${s}`, title: `Bravo ${s}` });
    const restricted = await createCourse(db, { visibility: 'restricted', slug: `restr-${s}`, title: `Delta ${s}` });
    const hidden = await createCourse(db, { ownerId: owner.id, slug: `hidden-${s}`, title: `Zulu ${s}` });

    // Order is by title; the titles above sort Alpha < Bravo < Delta < Zulu.
    const ourSlugs = new Set([alpha.slug, bravo.slug, restricted.slug, hidden.slug]);
    const as = async (client: ReturnType<typeof createClient>) => {
      const res = await client.get('/api/v1/courses');
      expect(res.status).toBe(200);
      return (res.json as Record<string, unknown>[]).filter((r) => ourSlugs.has(r.slug as string));
    };

    const outsiderRows = await as(await loggedInUser(db, url(), { roles: ['student'] }));
    expect(outsiderRows.map((r) => r.slug)).toEqual([alpha.slug, bravo.slug, restricted.slug]);

    // Exact key set and order of a catalog row.
    expect(Object.keys(outsiderRows[0]!)).toEqual([
      'slug',
      'title',
      'subtitle',
      'description',
      'tags',
      'moduleCount',
      'lessonCount',
      'visibility',
    ]);
    expect(outsiderRows[0]).toEqual({
      slug: alpha.slug,
      title: `Alpha ${s}`,
      subtitle: 'Sub A',
      description: 'Desc A',
      tags: ['go', 'http'],
      moduleCount: 1,
      lessonCount: 2,
      visibility: 'open',
    });

    // The owner (a student) additionally sees their own hidden row; a plain
    // student does not.
    const ownerClient = await clientFor(owner);
    expect((await as(ownerClient)).map((r) => r.slug)).toEqual([alpha.slug, bravo.slug, restricted.slug, hidden.slug]);
    const otherClient = await clientFor(other);
    expect((await as(otherClient)).map((r) => r.slug)).not.toContain(hidden.slug);
  });

  it('ignores unknown query parameters — the route takes none', async () => {
    const client = await loggedInUser(db, url(), { roles: ['student'] });
    const plain = await client.get('/api/v1/courses');
    const filtered = await client.get('/api/v1/courses?tag=nonexistent&q=nope&page=7');
    expect(filtered.status).toBe(200);
    // There is no tag/search/pagination contract here yet: the same array.
    expect(filtered.json).toEqual(plain.json);
  });

  it('excludes archived modules from both catalog counts (catalog vs detail)', async () => {
    const s = uniqueSuffix();
    const course = await createCourse(db, {
      visibility: 'open',
      slug: `counts-${s}`,
      title: `Counts ${s}`,
      lessons: [
        { slug: 'live-1', module: { key: 'm-live' } },
        { slug: 'archived', module: { key: 'm-live' }, archived: true },
        { slug: 'under-archived-module', module: { key: 'm-gone' } },
      ],
    });
    await db.query(`update modules set archived_at = now() where course_id = $1 and key = 'm-gone'`, [course.id]);

    const client = await loggedInUser(db, url(), { roles: ['student'] });

    // Catalog: a live lesson under an ARCHIVED module counts in neither
    // number — the detail page will never show it, so the catalog must not
    // promise it either. Archived lessons were already excluded.
    const list = await client.get('/api/v1/courses');
    const row = (list.json as Record<string, unknown>[]).find((r) => r.slug === course.slug)!;
    expect(row.moduleCount).toBe(1);
    expect(row.lessonCount).toBe(1);

    // Detail: the archived module is gone entirely; the archived lesson drops
    // out of its live module, which keeps its row with lessons: [] when empty.
    const detail = await client.get(`/api/v1/courses/${course.slug}`);
    expect(detail.status).toBe(200);
    const modules = (detail.json as { modules: Record<string, unknown>[] }).modules;
    expect(modules.map((m) => m.key)).toEqual(['m-live']);
    expect(modules[0]!.lessons).toEqual([
      { slug: 'live-1', title: 'Live 1', kind: 'lesson', position: 1, track: null, estimateMinutes: null },
    ]);

    // All lessons of a module archived => the module row survives, empty.
    await db.query(`update lessons set archived_at = now() where course_id = $1 and slug = 'live-1'`, [course.id]);
    const after = (await client.get(`/api/v1/courses/${course.slug}`)).json as { modules: Record<string, unknown>[] };
    expect(after.modules).toEqual([{ key: 'm-live', title: 'M Live', position: 1, lessons: [] }]);
  });
});

describe('GET /api/v1/courses/:courseSlug', () => {
  it('reports an unknown slug as a 404 naming the slug', async () => {
    const client = await loggedInUser(db, url(), { roles: ['student'] });
    const res = await client.get('/api/v1/courses/nope-not-here');
    expect(res.status).toBe(404);
    expect(res.json).toEqual({ message: 'Course not found: nope-not-here' });
  });

  it('answers a hidden course with the same 404 an unknown slug gets', async () => {
    const stranger = await createUser(db); // owner of nothing relevant
    const hidden = await createCourse(db, { ownerId: stranger.id });
    const client = await loggedInUser(db, url(), { roles: ['student'] });

    const asStudent = await client.get(`/api/v1/courses/${hidden.slug}`);
    expect(asStudent.status).toBe(404);
    // Byte-identical to the unknown-slug answer: a 403 would confirm existence.
    expect(asStudent.json).toEqual({ message: `Course not found: ${hidden.slug}` });

    const asAnonymous = await createClient(url()).get(`/api/v1/courses/${hidden.slug}`);
    expect(asAnonymous.status).toBe(404);
  });

  it('refuses anonymous and teacher-only callers of a listed course with the policy 403', async () => {
    const open = await createCourse(db, { visibility: 'open' });

    const anon = await createClient(url()).get(`/api/v1/courses/${open.slug}`);
    expect(anon.status).toBe(403);
    // Existence is already public (the catalog lists it), so this 403s where a
    // hidden course 404s.
    expect(anon.json).toEqual({ message: 'Forbidden' });

    const teacher = await loggedInUser(db, url(), { roles: ['teacher'] });
    const asTeacher = await teacher.get(`/api/v1/courses/${open.slug}`);
    expect(asTeacher.status).toBe(403);
  });

  it('serves an admin every course detail — manage:read has no visibility gate', async () => {
    const owner = await createUser(db, { roles: ['teacher', 'student'] });
    const hidden = await createCourse(db, { ownerId: owner.id });
    const admin = await loggedInUser(db, url(), { roles: ['admin'] });

    const res = await admin.get(`/api/v1/courses/${hidden.slug}`);
    // course:list is student-only, but detail passes on course:read OR
    // course:manage:read — the latter is unconditional for admins (§5.2). An
    // admin is how a freshly-imported hidden course gets read at all.
    expect(res.status).toBe(200);
    const body = res.json as Record<string, unknown>;
    expect(body.visibility).toBe('hidden');
    expect(body.canPublish).toBe(true); // admin holds course:visibility:set on ANY_COURSE
  });

  it('serves the full detail shape to a student in exact key order', async () => {
    const owner = await createUser(db, { roles: ['teacher'] });
    const s = uniqueSuffix();
    const course = await createCourse(db, {
      ownerId: owner.id,
      visibility: 'open',
      slug: `detail-${s}`,
      title: `Detail ${s}`,
      subtitle: 'the subtitle',
      description: 'the description',
      tags: ['go'],
      lessons: [
        { slug: 'l1', module: { key: 'm1' }, track: { key: 'depth', hue: 'teal' } },
        { slug: 'l2', module: { key: 'm1' }, kind: 'exercise', estimateMinutes: 15 },
        { slug: 'l3', module: { key: 'm2', title: 'Second Module', position: 7 }, position: 7 },
      ],
    });

    const client = await loggedInUser(db, url(), { roles: ['student'] });
    const res = await client.get(`/api/v1/courses/${course.slug}`);
    expect(res.status).toBe(200);

    const body = res.json as Record<string, unknown>;
    expect(Object.keys(body)).toEqual([
      'slug',
      'title',
      'subtitle',
      'description',
      'tags',
      'tracks',
      'modules',
      'visibility',
      'enrolled',
      'canPublish',
    ]);
    expect(body).toEqual({
      slug: course.slug,
      title: `Detail ${s}`,
      subtitle: 'the subtitle',
      description: 'the description',
      tags: ['go'],
      tracks: [{ key: 'depth', name: 'Depth', hue: 'teal', blurb: null }],
      modules: [
        {
          key: 'm1',
          title: 'M1',
          position: 1,
          lessons: [
            { slug: 'l1', title: 'L1', kind: 'lesson', position: 1, track: 'depth', estimateMinutes: null },
            { slug: 'l2', title: 'L2', kind: 'exercise', position: 2, track: null, estimateMinutes: 15 },
          ],
        },
        { key: 'm2', title: 'Second Module', position: 7, lessons: [{ slug: 'l3', title: 'L3', kind: 'lesson', position: 7, track: null, estimateMinutes: null }] },
      ],
      visibility: 'open',
      enrolled: false, // the enrolled flag counts only status = 'active'
      canPublish: false, // a plain student never may publish — even the owner if they lack the teacher role
    });

    // Owner-teacher reading their own open course: they are NOT a student
    // here (roles teacher only) so course:read denies and manage:read answers
    // instead — with canPublish true.
    const asOwner = await clientFor(owner);
    const ownerDetail = await asOwner.get(`/api/v1/courses/${course.slug}`);
    expect(ownerDetail.status).toBe(200);
    expect((ownerDetail.json as { canPublish: boolean }).canPublish).toBe(true);
  });

  it('shows restricted courses to any student — reading is not enrolling', async () => {
    const restricted = await createCourse(db, { visibility: 'restricted' });
    const client = await loggedInUser(db, url(), { roles: ['student'] });
    const res = await client.get(`/api/v1/courses/${restricted.slug}`);
    expect(res.status).toBe(200);
    expect((res.json as { enrolled: boolean }).enrolled).toBe(false);
  });

  it('counts only active enrolments in the enrolled flag', async () => {
    const s = uniqueSuffix();
    const course = await createCourse(db, { visibility: 'open', slug: `enr-flag-${s}` });
    const student = await createUser(db);
    await enrolUser(db, student.id, course.id, 'withdrawn');
    const client = await clientFor(student);
    const asEnrolled = (await client.get(`/api/v1/courses/${course.slug}`)).json as { enrolled: boolean };
    expect(asEnrolled.enrolled).toBe(false);

    await enrolUser(db, student.id, course.id, 'invited');
    expect(((await client.get(`/api/v1/courses/${course.slug}`)).json as { enrolled: boolean }).enrolled).toBe(false);

    await enrolUser(db, student.id, course.id, 'active');
    expect(((await client.get(`/api/v1/courses/${course.slug}`)).json as { enrolled: boolean }).enrolled).toBe(true);
  });
});

describe('GET /api/v1/courses/:courseSlug/lessons/:lessonSlug', () => {
  const blocksFixture = [
    { type: 'heading', level: 2, text: 'Setup' },
    { type: 'prose', markdown: 'Do the thing.', html: '<p>Do the thing.</p>' },
    { type: 'code', language: 'go', source: 'package main\n', caption: null },
  ];

  async function lessonFixture() {
    const course = await createCourse(db, {
      visibility: 'open',
      lessons: [
        { slug: 'a1', module: { key: 'm-a' } },
        { slug: 'a2', module: { key: 'm-a' }, blocks: blocksFixture },
        { slug: 'b1', module: { key: 'm-b' }, track: { key: 'craft' }, estimateMinutes: 9 },
      ],
    });
    return course;
  }

  it('returns the stored block array verbatim with prev/next spanning modules', async () => {
    const course = await lessonFixture();
    const client = await loggedInUser(db, url(), { roles: ['student'] });

    const res = await client.get(`/api/v1/courses/${course.slug}/lessons/a2`);
    expect(res.status).toBe(200);
    const body = res.json as Record<string, unknown>;
    expect(Object.keys(body)).toEqual([
      'slug',
      'title',
      'kind',
      'track',
      'estimateMinutes',
      'blocks',
      'prev',
      'next',
      'progress',
    ]);
    // Blocks leave exactly as stored — no id injection, no reordering.
    expect(body.blocks).toEqual(blocksFixture);
    // prev/next follow (module position, lesson position) across the module
    // boundary rather than wrapping inside one module.
    expect(body.prev).toEqual({ slug: 'a1', title: 'A1' });
    expect(body.next).toEqual({ slug: 'b1', title: 'B1' });
    expect(body.track).toBeNull();
    expect(body.progress).toBeNull();

    const first = (await client.get(`/api/v1/courses/${course.slug}/lessons/a1`)).json as Record<string, unknown>;
    expect(first.prev).toBeNull();
    const last = (await client.get(`/api/v1/courses/${course.slug}/lessons/b1`)).json as Record<string, unknown>;
    expect(last.next).toBeNull();
    expect(last.track).toBe('craft');
    expect(last.estimateMinutes).toBe(9);
  });

  it('strips `correct` from quiz choices at the edge — and keeps it in the database', async () => {
    const stored = [
      {
        type: 'quiz',
        questions: [
          { id: 'q1', text: 'Pick one?', choices: [{ id: 'c1', text: 'Yes', correct: true }, { id: 'c2', text: 'No', correct: false }] },
        ],
      },
    ];
    const course = await createCourse(db, { visibility: 'open', lessons: [{ slug: 'quiz-1', kind: 'quiz', blocks: stored }] });
    const client = await loggedInUser(db, url(), { roles: ['student'] });

    const res = await client.get(`/api/v1/courses/${course.slug}/lessons/quiz-1`);
    expect(res.status).toBe(200);
    expect((res.json as { blocks: unknown[] }).blocks).toEqual([
      { type: 'quiz', questions: [{ id: 'q1', text: 'Pick one?', choices: [{ id: 'c1', text: 'Yes' }, { id: 'c2', text: 'No' }] }] },
    ]);
    // Not even present in the wire bytes.
    expect(res.text).not.toContain('"correct"');

    const row = await db.query('select blocks from lessons where course_id = $1 and slug = $2', [course.id, 'quiz-1']);
    expect((row.rows[0].blocks as typeof stored)[0].questions[0]!.choices[0]).toEqual({ id: 'c1', text: 'Yes', correct: true });
  });

  it('hides a hidden course before the lesson lookup ever runs', async () => {
    const owner = await createUser(db, { roles: ['teacher'] });
    const hidden = await createCourse(db, { ownerId: owner.id, lessons: [{ slug: 'secret' }] });
    const client = await loggedInUser(db, url(), { roles: ['student'] });

    // The lesson EXISTS; the actor still learns only that the course does not.
    const res = await client.get(`/api/v1/courses/${hidden.slug}/lessons/secret`);
    expect(res.status).toBe(404);
    expect(res.json).toEqual({ message: `Course not found: ${hidden.slug}` });

    const anon = await createClient(url()).get(`/api/v1/courses/${hidden.slug}/lessons/nope`);
    expect(anon.status).toBe(404); // hidden check runs before the lesson query
  });

  it('reports unknown and archived lessons as `Lesson not found`, after course checks', async () => {
    const open = await createCourse(db, { visibility: 'open', lessons: [{ slug: 'live' }, { slug: 'gone', archived: true }] });
    const client = await loggedInUser(db, url(), { roles: ['student'] });

    expect((await client.get(`/api/v1/courses/${open.slug}/lessons/unknown`)).json).toEqual({
      message: 'Lesson not found: unknown',
    });
    // An archived lesson is invisible at its own exact slug.
    const archived = await client.get(`/api/v1/courses/${open.slug}/lessons/gone`);
    expect(archived.status).toBe(404);
    expect(archived.json).toEqual({ message: 'Lesson not found: gone' });

    // Unknown COURSE still wins over lesson wording.
    expect((await client.get('/api/v1/courses/no-such-course/lessons/live')).json).toEqual({
      message: 'Course not found: no-such-course',
    });
  });

  it('serves lesson content to any authenticated student without enrolment, and nobody else', async () => {
    const open = await createCourse(db, { visibility: 'open', lessons: [{ slug: 'l' }] });
    // A student who never enrolled reads the full body — §12 requires only
    // authentication for lesson content.
    const student = await loggedInUser(db, url(), { roles: ['student'] });
    expect((await student.get(`/api/v1/courses/${open.slug}/lessons/l`)).status).toBe(200);

    // Policy runs AFTER the lookup: an anonymous caller with a real lesson
    // slug gets 403 (the course is public), never the 404 a hidden course gives.
    const anon = await createClient(url()).get(`/api/v1/courses/${open.slug}/lessons/l`);
    expect(anon.status).toBe(403);
    expect(anon.json).toEqual({ message: 'Forbidden' });

    // Teacher-only actors have no lesson:read cell at all.
    const teacher = await loggedInUser(db, url(), { roles: ['teacher'] });
    expect((await teacher.get(`/api/v1/courses/${open.slug}/lessons/l`)).status).toBe(403);
  });

  it('echoes the actor’s own progress row without requiring enrolment', async () => {
    const open = await createCourse(db, { visibility: 'open', lessons: [{ slug: 'l' }] });
    const student = await createUser(db);
    await db.query(
      `insert into lesson_progress (user_id, lesson_id, state, last_position) values ($1, $2, 'in_progress', 'p:00:42')`,
      [student.id, open.lessons[0]!.id],
    );

    const client = await clientFor(student);
    const res = await client.get(`/api/v1/courses/${open.slug}/lessons/l`);
    expect(res.status).toBe(200); // no enrolment row exists at all
    expect((res.json as { progress: unknown }).progress).toEqual({ state: 'in_progress', lastPosition: 'p:00:42' });
  });
});

describe('POST /api/v1/courses/:courseSlug/enrolments', () => {
  it('refuses every actor §5.1 does not seat there — after the hidden-course 404', async () => {
    const open = await createCourse(db, { visibility: 'open' });
    const restricted = await createCourse(db, { visibility: 'restricted' });
    const hidden = await createCourse(db, {});

    const student = await loggedInUser(db, url(), { roles: ['student'] });
    expect((await student.post('/api/v1/courses/nope/enrolments')).status).toBe(404);
    // restricted: listed, exists, but enrolment needs the invite Phase 13 owns.
    const restr = await student.post(`/api/v1/courses/${restricted.slug}/enrolments`);
    expect(restr.status).toBe(403);
    expect(restr.json).toEqual({ message: 'This course requires an invite to join.' });

    // hidden and not yours: the 404 fires BEFORE any policy check.
    expect((await student.post(`/api/v1/courses/${hidden.slug}/enrolments`)).status).toBe(404);

    const admin = await loggedInUser(db, url(), { roles: ['admin'] });
    // §5.1: an admin genuinely cannot enrol — but on a hidden course the
    // existence check answers first (manage:read makes it discoverable), so
    // the wording is the plain 403…
    expect((await admin.post(`/api/v1/courses/${hidden.slug}/enrolments`)).json).toEqual({ message: 'Forbidden' });
    // …while on a RESTRICTED course an admin gets the invite wording too,
    // because the route branches on visibility, not on why can() said no.
    expect((await admin.post(`/api/v1/courses/${restricted.slug}/enrolments`)).json).toEqual({
      message: 'This course requires an invite to join.',
    });

    const teacher = await loggedInUser(db, url(), { roles: ['teacher'] });
    expect((await teacher.post(`/api/v1/courses/${open.slug}/enrolments`)).status).toBe(403);

    const anon = createClient(url());
    expect((await anon.post(`/api/v1/courses/${open.slug}/enrolments`)).json).toEqual({ message: 'Forbidden' });
  });

  it('enrols a student in an open course, idempotently, with enrolled_at preserved', async () => {
    const s = uniqueSuffix();
    const course = await createCourse(db, { visibility: 'open', slug: `join-${s}`, title: `Join ${s}` });
    const client = await loggedInUser(db, url(), { roles: ['student'] });

    const first = await client.post(`/api/v1/courses/${course.slug}/enrolments`);
    expect(first.status).toBe(200);
    expect(Object.keys(first.json as object)).toEqual(['enrolled', 'enrolledAt']);
    expect((first.json as { enrolled: boolean }).enrolled).toBe(true);

    const row = await db.query('select status, enrolled_at from enrollments where course_id = $1', [course.id]);
    expect(row.rows[0].status).toBe('active');
    // The response is the database's own timestamp.
    expect(new Date((first.json as { enrolledAt: string }).enrolledAt).toISOString()).toBe(
      new Date(row.rows[0].enrolled_at).toISOString(),
    );

    const second = await client.post(`/api/v1/courses/${course.slug}/enrolments`);
    // Upsert on (user_id, course_id): status refreshed, enrolled_at NOT touched.
    expect((second.json as { enrolledAt: string }).enrolledAt).toBe((first.json as { enrolledAt: string }).enrolledAt);

    // The effect is visible through GET /me/courses with its own exact shape.
    const mine = await client.get('/api/v1/me/courses');
    expect(mine.status).toBe(200);
    const entry = (mine.json as Record<string, unknown>[]).find((r) => r.slug === course.slug)!;
    expect(Object.keys(entry)).toEqual(['slug', 'title', 'totalLessons', 'completedLessons', 'percent']);

    // A withdrawn row is reactivated on the same row — no second enrolment.
    const late = await createUser(db);
    await enrolUser(db, late.id, course.id, 'withdrawn');
    const before = (await db.query('select enrolled_at from enrollments where user_id = $1', [late.id])).rows[0].enrolled_at;
    const lateClient = await clientFor(late);
    const react = (await lateClient.post(`/api/v1/courses/${course.slug}/enrolments`)).json as { enrolledAt: string };
    expect((await db.query('select status from enrollments where user_id = $1', [late.id])).rows[0].status).toBe('active');
    expect(new Date(react.enrolledAt).toISOString()).toBe(new Date(before).toISOString());
  });

  it('lets a teacher-student enrol in their OWN hidden course (§5 self-enrolment)', async () => {
    const owner = await createUser(db, { roles: ['teacher', 'student'] });
    const own = await createCourse(db, { ownerId: owner.id }); // defaults to hidden
    const client = await clientFor(owner);
    expect((await client.post(`/api/v1/courses/${own.slug}/enrolments`)).status).toBe(200);
  });
});

describe('DELETE /api/v1/courses/:courseSlug/enrolments', () => {
  it('withdraws the active row and is idempotent; visibility cannot lock the door', async () => {
    const s = uniqueSuffix();
    const course = await createCourse(db, { visibility: 'open', slug: `leave-${s}` });
    const student = await createUser(db);
    await enrolUser(db, student.id, course.id);

    const client = await clientFor(student);
    expect((await client.get('/api/v1/me/courses')).json).toMatchObject([{ slug: course.slug }]);

    const off = await client.del(`/api/v1/courses/${course.slug}/enrolments`);
    expect(off.status).toBe(200);
    // Soft delete: only the enrolled flag leaves.
    expect(Object.keys(off.json as object)).toEqual(['enrolled']);
    expect(off.json).toEqual({ enrolled: false });

    const row = await db.query('select status from enrollments where user_id = $1 and course_id = $2', [student.id, course.id]);
    expect(row.rows[0].status).toBe('withdrawn'); // the fact survives as history
    expect((await client.get('/api/v1/me/courses')).json).toEqual([]);

    // Idempotent: withdrawing a withdrawn row is still { enrolled: false }.
    expect((await client.del(`/api/v1/courses/${course.slug}/enrolments`)).status).toBe(200);

    // Leaving is gated by its own action, course:leave: a still-active member
    // can self-service out even once the course turns `restricted`.
    const owner = await createUser(db, { roles: ['teacher', 'student'] });
    await db.query('update courses set owner_id = $1 where id = $2', [owner.id, course.id]);
    await enrolUser(db, student.id, course.id); // back to active
    const ownerClient = await clientFor(owner);
    expect((await ownerClient.patch(`/api/v1/courses/${course.slug}`, { visibility: 'restricted' })).status).toBe(200);

    const offAgain = await client.del(`/api/v1/courses/${course.slug}/enrolments`);
    expect(offAgain.status).toBe(200);
    expect((await db.query('select status from enrollments where user_id = $1', [student.id])).rows[0].status)
      .toBe('withdrawn');

    // …but re-ENROLLING under the restriction stays refused: that is what
    // course:enrol still gates.
    expect((await client.post(`/api/v1/courses/${course.slug}/enrolments`)).status).toBe(403);
  });

  it('refuses callers with no course:leave cell and unknown courses', async () => {
    const open = await createCourse(db, { visibility: 'open' });
    expect((await createClient(url()).del(`/api/v1/courses/${open.slug}/enrolments`)).json).toEqual({ message: 'Forbidden' });

    const student = await loggedInUser(db, url(), { roles: ['student'] });
    expect((await student.del('/api/v1/courses/nope/enrolments')).status).toBe(404);

    // Like POST, DELETE hides the existence of a hidden course from a
    // stranger: 404, not the bare policy 403.
    const hidden = await createCourse(db, {});
    expect((await student.del(`/api/v1/courses/${hidden.slug}/enrolments`)).status).toBe(404);

    const admin = await loggedInUser(db, url(), { roles: ['admin'] });
    expect((await admin.del(`/api/v1/courses/${open.slug}/enrolments`)).status).toBe(403);
  });
});

describe('GET /api/v1/courses/manage', () => {
  it('denies students and anonymous with a 404 — never the 403 this verb usually gives', async () => {
    const student = await loggedInUser(db, url(), { roles: ['student'] });
    for (const client of [student, createClient(url())]) {
      const res = await client.get('/api/v1/courses/manage');
      expect(res.status).toBe(404);
      // This listing refuses to exist for anyone it is not the screen for.
      expect(res.json).toEqual({ message: 'Not found' });
    }
  });

  it('scopes a teacher to owned rows and an admin to all rows, ordered by title', async () => {
    const s = uniqueSuffix();
    const teacher = await createUser(db, { roles: ['teacher'] });
    const mineA = await createCourse(db, { ownerId: teacher.id, slug: `t-a-${s}`, title: `Aardvark ${s}` });
    const mineB = await createCourse(db, { ownerId: teacher.id, visibility: 'open', slug: `t-b-${s}`, title: `Zebra ${s}` });
    const foreign = await createCourse(db, { slug: `t-c-${s}`, title: `Midland ${s}` });

    const asTeacher = await clientFor(teacher);
    const teacherRes = await asTeacher.get('/api/v1/courses/manage');
    expect(teacherRes.status).toBe(200);
    const rows = (teacherRes.json as Record<string, unknown>[]).filter((r) => [mineA.slug, mineB.slug, foreign.slug].includes(r.slug as string));
    // Own rows only — and both visibilities: manage ignores visibility entirely.
    expect(rows.map((r) => r.slug)).toEqual([mineA.slug, mineB.slug]);
    expect(Object.keys(rows[0]!)).toEqual(['slug', 'title', 'visibility', 'ownerId', 'ownerHandle']);
    expect(rows[0]).toEqual({
      slug: mineA.slug,
      title: `Aardvark ${s}`,
      visibility: 'hidden',
      ownerId: teacher.id,
      ownerHandle: teacher.handle,
    });

    const admin = await loggedInUser(db, url(), { roles: ['admin'] });
    const adminRows = ((await admin.get('/api/v1/courses/manage')).json as Record<string, unknown>[]).filter((r) =>
      [mineA.slug, mineB.slug, foreign.slug].includes(r.slug as string),
    );
    expect(adminRows.map((r) => r.slug)).toEqual([mineA.slug, foreign.slug, mineB.slug]); // title order
    expect(adminRows[1]).toMatchObject({ ownerId: null, ownerHandle: null });
  });

  it('answers a course-scope manage denial as “not found”, even for courses that are merely hidden', async () => {
    const otherTeacher = await createUser(db, { roles: ['teacher'] });
    const s = uniqueSuffix();
    const hidden = await createCourse(db, { slug: `mg-h-${s}`, title: `MG Hidden ${s}` });
    const open = await createCourse(db, { visibility: 'open', slug: `mg-o-${s}`, title: `MG Open ${s}` });

    const strangerTeacher = await clientFor(otherTeacher);
    // Existing but unmanageable => identical wording to a 404. A hidden course
    // leaks nothing even in the manage screen that has no visibility gate for
    // its owner/admin — outsiders get the plain not-found either way.
    expect((await strangerTeacher.get(`/api/v1/courses/${hidden.slug}/manage`)).json).toEqual({
      message: `Course not found: ${hidden.slug}`,
    });
    expect((await strangerTeacher.get(`/api/v1/courses/${open.slug}/manage`)).status).toBe(404);

    const student = await loggedInUser(db, url(), { roles: ['student'] });
    expect((await student.get(`/api/v1/courses/${open.slug}/manage`)).status).toBe(404);

    // Owner (teacher) and admin both get the settings screen; keys in order.
    const owner = await createUser(db, { roles: ['teacher', 'student'] });
    await db.query('update courses set owner_id = $1, subtitle = $2, description = $3 where id = $4', [
      owner.id,
      'sub',
      'desc',
      open.id,
    ]);
    const body = ((await (await clientFor(owner)).get(`/api/v1/courses/${open.slug}/manage`)).json) as Record<string, unknown>;
    expect(Object.keys(body)).toEqual(['slug', 'title', 'subtitle', 'description', 'ownerId', 'visibility']);
    expect(body).toEqual({ slug: open.slug, title: `MG Open ${s}`, subtitle: 'sub', description: 'desc', ownerId: owner.id, visibility: 'open' });

    const admin = await loggedInUser(db, url(), { roles: ['admin'] });
    expect(((await admin.get(`/api/v1/courses/${hidden.slug}/manage`)).json as { visibility: string }).visibility).toBe('hidden');
  });
});

describe('PATCH /api/v1/courses/:courseSlug', () => {
  it('runs lookups and body validation BEFORE the policy check', async () => {
    const s = uniqueSuffix();
    const open = await createCourse(db, { visibility: 'open', slug: `pv-${s}`, title: `PV ${s}` });
    const hidden = await createCourse(db, { slug: `ph-${s}`, title: `PH ${s}` });
    // A student has no power here at all — and still sees the route's
    // validation, because none of it sits behind can().
    const student = await loggedInUser(db, url(), { roles: ['student'] });

    expect((await student.patch('/api/v1/courses/nope', { visibility: 'open' })).status).toBe(404);
    // hidden and undiscoverable => 404 before the body is even read.
    expect((await student.patch(`/api/v1/courses/${hidden.slug}`, {})).status).toBe(404);

    const empty = await student.patch(`/api/v1/courses/${open.slug}`, {});
    expect(empty.status).toBe(400);
    expect(empty.json).toEqual({ message: 'Provide at least one of: visibility, ownerId.' });

    for (const badVisibility of ['public', '', 42, true]) {
      const res = await student.patch(`/api/v1/courses/${open.slug}`, { visibility: badVisibility });
      expect(res.status).toBe(400);
      // Exact wording, shown even to actors who would then be refused.
      expect(res.json).toEqual({ message: 'visibility must be one of: open, restricted, hidden.' });
    }

    // ownerId's type check runs before the TRANSFER policy too (different
    // order than visibility, which validates-then-authorises per field): a
    // number gets 400 here where a string would get 403 below.
    const badOwner = await student.patch(`/api/v1/courses/${open.slug}`, { ownerId: 7 });
    expect(badOwner.status).toBe(400);
    expect(badOwner.json).toEqual({ message: 'ownerId must be a string user id.' });

    // null is refused too: ownership moves TO an account and is never
    // cleared through this route. Like the number case, the type check runs
    // before policy, so even a student sees the 400 wording.
    const nullOwner = await student.patch(`/api/v1/courses/${open.slug}`, { ownerId: null });
    expect(nullOwner.status).toBe(400);
    expect(nullOwner.json).toEqual({ message: 'ownerId must be a string user id.' });

    // NOW the policy answers for well-formed bodies.
    const denied = await student.patch(`/api/v1/courses/${open.slug}`, { visibility: 'restricted' });
    expect(denied.status).toBe(403);
    expect(denied.json).toEqual({ message: 'Forbidden' });

    // A body of only undefined fields counts as empty ('visibility' in body
    // is false for JSON that cannot express undefined — sending {} matches it).
    expect((await student.patch(`/api/v1/courses/${open.slug}`, { visibility: undefined })).status).toBe(400);
  });

  it('sets visibility, audits the change, and stays silent when nothing moved', async () => {
    const s = uniqueSuffix();
    const owner = await createUser(db, { roles: ['teacher'] });
    const course = await createCourse(db, { ownerId: owner.id, slug: `vis-${s}`, title: `Vis ${s}` }); // hidden
    const client = await clientFor(owner);

    const res = await client.patch(`/api/v1/courses/${course.slug}`, { visibility: 'open' });
    expect(res.status).toBe(200);
    expect(Object.keys(res.json as object)).toEqual(['slug', 'visibility', 'ownerId']);
    expect(res.json).toEqual({ slug: course.slug, visibility: 'open', ownerId: owner.id });

    const stored = await db.query('select visibility from courses where id = $1', [course.id]);
    expect(stored.rows[0].visibility).toBe('open');

    // Design §12: publishing is a privileged action => audit_log, exactly one
    // row, actor/target/meta all pinned.
    const audits = await db.query(
      `select actor_id, action, target, meta from audit_log where action like 'course.%' and target = $1`,
      [course.slug],
    );
    expect(audits.rows).toEqual([
      { actor_id: owner.id, action: 'course.visibility_set', target: course.slug, meta: { from: 'hidden', to: 'open', courseId: course.id } },
    ]);

    // No-op writes no audit row: the log records changes, not attempts.
    await client.patch(`/api/v1/courses/${course.slug}`, { visibility: 'open' });
    const after = await db.query(`select count(*)::int as n from audit_log where target = $1`, [course.slug]);
    expect(after.rows[0].n).toBe(1);
  });

  it('transfers ownership for an admin — with its own audit row and validation', async () => {
    const s = uniqueSuffix();
    const oldOwner = await createUser(db, { roles: ['teacher'] });
    const newOwner = await createUser(db, { roles: ['teacher'] });
    const course = await createCourse(db, { ownerId: oldOwner.id, visibility: 'open', slug: `own-${s}`, title: `Own ${s}` });

    // Only admins hold course:ownership:transfer (§5.2) — not even the owner.
    const asOwner = await clientFor(oldOwner);
    expect((await asOwner.patch(`/api/v1/courses/${course.slug}`, { ownerId: newOwner.id })).status).toBe(403);

    const admin = await loggedInUser(db, url(), { roles: ['admin'] });
    const ghost = randomUUID();
    const unknownTarget = await admin.patch(`/api/v1/courses/${course.slug}`, { ownerId: ghost });
    expect(unknownTarget.status).toBe(400);
    expect(unknownTarget.json).toEqual({ message: `No such user: ${ghost}` });

    const moved = await admin.patch(`/api/v1/courses/${course.slug}`, { ownerId: newOwner.id });
    expect(moved.status).toBe(200);
    expect(moved.json).toEqual({ slug: course.slug, visibility: 'open', ownerId: newOwner.id });

    const audits = await db.query(`select action, meta from audit_log where target = $1 and action = 'course.ownership_transferred'`, [
      course.slug,
    ]);
    expect(audits.rows).toEqual([
      { action: 'course.ownership_transferred', meta: { from: oldOwner.id, to: newOwner.id, courseId: course.id } },
    ]);

    // null does NOT clear the owner any more — same 400 wording a student saw.
    const cleared = await admin.patch(`/api/v1/courses/${course.slug}`, { ownerId: null });
    expect(cleared.status).toBe(400);
    expect(cleared.json).toEqual({ message: 'ownerId must be a string user id.' });
    expect((await db.query('select owner_id from courses where id = $1', [course.id])).rows[0].owner_id)
      .toBe(newOwner.id);

    // A student-owner can publish nothing: visibility:set has no student cell.
    const ownerStudent = await createUser(db);
    const theirs = await createCourse(db, { ownerId: ownerStudent.id, visibility: 'open' });
    const asTheirOwn = await clientFor(ownerStudent);
    expect((await asTheirOwn.patch(`/api/v1/courses/${theirs.slug}`, { visibility: 'restricted' })).status).toBe(403);
  });

  it('re-checks roles against the database — a revoked teacher loses on a live token', async () => {
    const s = uniqueSuffix();
    const owner = await createUser(db, { roles: ['teacher'] });
    const course = await createCourse(db, { ownerId: owner.id, visibility: 'open', slug: `fresh-${s}`, title: `Fresh ${s}` });
    const client = await clientFor(owner);

    // The token still says teacher; the database no longer agrees.
    await setRoles(db, owner.id, ['student']);
    const res = await client.patch(`/api/v1/courses/${course.slug}`, { visibility: 'hidden' });
    expect(res.status).toBe(403);
    expect((await db.query('select visibility from courses where id = $1', [course.id])).rows[0].visibility).toBe('open');
  });
});

// --- helpers ----------------------------------------------------------------

/** A logged-in client for a user createUser put in the database. */
async function clientFor(user: { email: string; password: string }) {
  const client = createClient(url());
  const res = await client.post('/api/v1/auth/login', { email: user.email, password: user.password });
  if (res.status !== 200) throw new Error(`clientFor login failed (${res.status}): ${res.text}`);
  return client;
}
