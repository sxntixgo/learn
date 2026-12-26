import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import { createCourse, createUser, enrolUser, loggedInUser, setLessonProgress } from './lib/fixtures.ts';
import { uniqueSuffix } from './lib/server.ts';

// Courses, their lessons, and sharing. What has to hold:
//   - a course is for its owner and the people it is shared with; to anybody
//     else, admins included, it answers exactly like a slug that is not there,
//   - only the owner shares it, sees who takes it, and gives it away; an admin
//     can only give an owner to a course that has none,
//   - quiz choices lose `correct` at the edge but keep it in the database.

const url = () => inject('CONTRACT_API_URL');
const forbidden = { status: 403, json: { message: 'Forbidden' } };
const noCourse = (slug: string) => ({ status: 404, json: { message: `Course not found: ${slug}` } });

let db: Pool;
beforeAll(() => {
  db = createDb(inject('CONTRACT_DB_URL'));
});
afterAll(async () => {
  await db.end();
});

describe('GET /api/v1/courses', () => {
  it('lists the courses somebody owns and those shared with them, by title', async () => {
    expect(await createClient(url()).get('/api/v1/courses')).toMatchObject(forbidden);

    const s = uniqueSuffix();
    const owner = await createUser(db);
    const reader = await createUser(db);
    const shared = await createCourse(db, {
      ownerId: owner.id,
      slug: `bravo-${s}`,
      title: `Bravo ${s}`,
      subtitle: 'Sub B',
      description: 'Desc B',
      tags: ['go', 'http'],
      lessons: [{ slug: 'one' }, { slug: 'two' }],
    });
    const own = await createCourse(db, { ownerId: reader.id, slug: `alpha-${s}`, title: `Alpha ${s}` });
    const left = await createCourse(db, { ownerId: owner.id });
    await createCourse(db, { ownerId: owner.id }); // never shared
    await enrolUser(db, reader.id, shared.id);
    await enrolUser(db, reader.id, left.id, 'withdrawn');

    const client = await clientFor(reader);
    const res = await client.get('/api/v1/courses');
    expect(res.status).toBe(200);
    const rows = res.json as Record<string, unknown>[];
    expect(rows.map((r) => r.slug)).toEqual([own.slug, shared.slug]);
    expect(rows[0]).toMatchObject({ owned: true, ownerHandle: reader.handle });
    expect(Object.keys(rows[1]!)).toEqual([
      'slug', 'title', 'subtitle', 'description', 'tags', 'moduleCount', 'lessonCount', 'owned', 'ownerHandle',
    ]);
    expect(rows[1]).toEqual({
      slug: shared.slug,
      title: `Bravo ${s}`,
      subtitle: 'Sub B',
      description: 'Desc B',
      tags: ['go', 'http'],
      moduleCount: 1,
      lessonCount: 2,
      owned: false,
      ownerHandle: owner.handle,
    });

    // An admin is somebody with courses like anybody else.
    expect((await (await loggedInUser(db, url(), { role: 'admin' })).get('/api/v1/courses')).json).toEqual([]);
  });

  it('leaves archived modules and lessons out of the counts and the table of contents', async () => {
    const course = await createCourse(db, {
      lessons: [
        { slug: 'live-1', module: { key: 'm-live' } },
        { slug: 'archived', module: { key: 'm-live' }, archived: true },
        { slug: 'under-archived-module', module: { key: 'm-gone' } },
      ],
    });
    await db.query(`update modules set archived_at = now() where course_id = $1 and key = 'm-gone'`, [course.id]);
    const client = await loggedInUser(db, url(), { taking: [course] });

    expect((await client.get('/api/v1/courses')).json).toMatchObject([{ moduleCount: 1, lessonCount: 1 }]);
    const detail = async () =>
      ((await client.get(`/api/v1/courses/${course.slug}`)).json as { modules: Record<string, unknown>[] }).modules;
    expect(await detail()).toEqual([
      {
        key: 'm-live',
        title: 'M Live',
        position: 1,
        lessons: [{ slug: 'live-1', title: 'Live 1', kind: 'lesson', position: 1, track: null, estimateMinutes: null }],
      },
    ]);
    // All lessons of a module archived => the module stays, empty.
    await db.query(`update lessons set archived_at = now() where course_id = $1 and slug = 'live-1'`, [course.id]);
    expect(await detail()).toEqual([{ key: 'm-live', title: 'M Live', position: 1, lessons: [] }]);
  });
});

describe('GET /api/v1/courses/:courseSlug', () => {
  it('answers a course that is not shared exactly like one that does not exist', async () => {
    const owner = await createUser(db);
    const course = await createCourse(db, { ownerId: owner.id });
    for (const role of ['user', 'admin'] as const) {
      const client = await loggedInUser(db, url(), { role });
      expect(await client.get('/api/v1/courses/nope-not-here')).toMatchObject(noCourse('nope-not-here'));
      expect(await client.get(`/api/v1/courses/${course.slug}`)).toMatchObject(noCourse(course.slug));
    }
    expect(await createClient(url()).get(`/api/v1/courses/${course.slug}`)).toMatchObject(forbidden);
  });

  it('serves the full detail in exact key order, to the reader and to the owner', async () => {
    const owner = await createUser(db);
    const s = uniqueSuffix();
    const course = await createCourse(db, {
      ownerId: owner.id,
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
    const res = await (await loggedInUser(db, url(), { taking: [course] })).get(`/api/v1/courses/${course.slug}`);
    expect(res.status).toBe(200);
    expect(Object.keys(res.json as object)).toEqual([
      'slug', 'title', 'subtitle', 'description', 'tags', 'tracks', 'modules', 'owned', 'ownerHandle',
    ]);
    const detail = {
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
        {
          key: 'm2',
          title: 'Second Module',
          position: 7,
          lessons: [{ slug: 'l3', title: 'L3', kind: 'lesson', position: 7, track: null, estimateMinutes: null }],
        },
      ],
      owned: false,
      ownerHandle: owner.handle,
    };
    expect(res.json).toEqual(detail);
    expect((await (await clientFor(owner)).get(`/api/v1/courses/${course.slug}`)).json).toEqual({ ...detail, owned: true });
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
    const client = await loggedInUser(db, url(), { taking: [course] });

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
    const course = await createCourse(db, { lessons: [{ slug: 'quiz-1', kind: 'quiz', blocks: stored }] });
    const client = await loggedInUser(db, url(), { taking: [course] });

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

  it('says nothing about the lessons of a course that is not shared with the caller', async () => {
    const owner = await createUser(db);
    const course = await createCourse(db, { ownerId: owner.id, lessons: [{ slug: 'secret' }] });
    for (const role of ['user', 'admin'] as const) {
      const res = await (await loggedInUser(db, url(), { role })).get(`/api/v1/courses/${course.slug}/lessons/secret`);
      expect(res).toMatchObject(noCourse(course.slug));
    }
    const anon = await createClient(url()).get(`/api/v1/courses/${course.slug}/lessons/secret`);
    expect(anon).toMatchObject({ status: 403, json: { message: 'Forbidden' } });
  });

  it('reports unknown and archived lessons as `Lesson not found`', async () => {
    const course = await createCourse(db, { lessons: [{ slug: 'live' }, { slug: 'gone', archived: true }] });
    const client = await loggedInUser(db, url(), { taking: [course] });

    expect((await client.get(`/api/v1/courses/${course.slug}/lessons/unknown`)).json).toEqual({
      message: 'Lesson not found: unknown',
    });
    // An archived lesson is invisible at its own exact slug.
    const archived = await client.get(`/api/v1/courses/${course.slug}/lessons/gone`);
    expect(archived.status).toBe(404);
    expect(archived.json).toEqual({ message: 'Lesson not found: gone' });

    // Unknown COURSE still wins over lesson wording.
    expect((await client.get('/api/v1/courses/no-such-course/lessons/live')).json).toEqual({
      message: 'Course not found: no-such-course',
    });
  });

  it('echoes the actor’s own progress row', async () => {
    const course = await createCourse(db, { lessons: [{ slug: 'l' }] });
    const learner = await createUser(db);
    await enrolUser(db, learner.id, course.id);
    await db.query(
      `insert into lesson_progress (user_id, lesson_id, state, last_position) values ($1, $2, 'in_progress', 'p:00:42')`,
      [learner.id, course.lessons[0]!.id],
    );

    const client = await clientFor(learner);
    const res = await client.get(`/api/v1/courses/${course.slug}/lessons/l`);
    expect(res.status).toBe(200);
    expect((res.json as { progress: unknown }).progress).toEqual({ state: 'in_progress', lastPosition: 'p:00:42' });
  });
});

describe('/api/v1/courses/:courseSlug/people', () => {
  it('shares a course by username, at once, and stops sharing it', async () => {
    const owner = await createUser(db);
    const reader = await createUser(db, { displayName: 'Rea Der' });
    const course = await createCourse(db, { ownerId: owner.id, lessons: [{ slug: 'l1' }, { slug: 'l2' }] });
    const people = `/api/v1/courses/${course.slug}/people`;
    const [asOwner, asReader] = [await clientFor(owner), await clientFor(reader)];

    expect((await asOwner.get(people)).json).toEqual([]);
    const shared = await asOwner.post(people, { username: ` @${reader.handle.toUpperCase()} ` });
    expect(shared.status).toBe(200);
    expect(Object.keys((shared.json as object[])[0]!)).toEqual([
      'id', 'handle', 'displayName', 'since', 'completedLessons', 'totalLessons',
    ]);
    expect(shared.json).toMatchObject([
      { id: reader.id, handle: reader.handle, displayName: 'Rea Der', completedLessons: 0, totalLessons: 2 },
    ]);
    expect((await asReader.get('/api/v1/courses')).json).toMatchObject([{ slug: course.slug, owned: false }]);
    expect((await asReader.get('/api/v1/me/courses')).json).toEqual([
      { slug: course.slug, title: expect.any(String), totalLessons: 2, completedLessons: 0, percent: 0 },
    ]);

    await setLessonProgress(db, reader.id, course.lessons[0]!.id);
    // Twice changes nothing.
    expect((await asOwner.post(people, { username: reader.handle })).json).toMatchObject([{ completedLessons: 1 }]);

    const stopped = await asOwner.del(`${people}/${reader.id}`);
    expect(stopped).toMatchObject({ status: 200, json: [] });
    expect(await asReader.get(`/api/v1/courses/${course.slug}`)).toMatchObject(noCourse(course.slug));
    expect(await asOwner.del(`${people}/not-an-id`)).toMatchObject({ status: 200, json: [] });
    // Their progress is there when it is shared again.
    expect((await asOwner.post(people, { username: reader.handle })).json).toMatchObject([{ completedLessons: 1 }]);

    const log = await db.query(`select actor_id, action, meta from audit_log where target = $1 order by occurred_at, id`, [course.slug]);
    expect(log.rows.map((r) => r.action).sort()).toEqual(['course.shared', 'course.shared', 'course.shared', 'course.unshared']);
    expect(log.rows.find((r) => r.action === 'course.shared')).toMatchObject({ actor_id: owner.id, meta: { to: reader.id, courseId: course.id } });
  });

  it('names what is wrong with the username', async () => {
    const owner = await createUser(db);
    const off = await createUser(db, { status: 'off' });
    const course = await createCourse(db, { ownerId: owner.id });
    const client = await clientFor(owner);
    for (const [username, status, message] of [
      [undefined, 400, 'username must be the username of an account.'],
      [7, 400, 'username must be the username of an account.'],
      [owner.handle, 400, 'This course is yours already.'],
      ['nobody-here', 404, 'There is no user called nobody-here.'],
      [off.handle, 404, `There is no user called ${off.handle}.`],
    ] as const) {
      expect(await client.post(`/api/v1/courses/${course.slug}/people`, { username })).toMatchObject({ status, json: { message } });
    }
  });

  it('is for the owner only', async () => {
    const owner = await createUser(db);
    const reader = await createUser(db);
    const course = await createCourse(db, { ownerId: owner.id });
    await enrolUser(db, reader.id, course.id);
    const people = `/api/v1/courses/${course.slug}/people`;
    const calls = (client: Awaited<ReturnType<typeof clientFor>>) => [
      client.get(people), client.post(people, { username: reader.handle }), client.del(`${people}/${reader.id}`),
    ];
    for (const call of [...calls(await clientFor(reader)), ...calls(createClient(url()))]) expect(await call).toMatchObject(forbidden);
    for (const call of calls(await loggedInUser(db, url(), { role: 'admin' }))) expect(await call).toMatchObject(noCourse(course.slug));
  });
});

describe('DELETE /api/v1/courses/:courseSlug/enrolments', () => {
  it('lets somebody leave a course, and not their own', async () => {
    const owner = await createUser(db);
    const reader = await createUser(db);
    const course = await createCourse(db, { ownerId: owner.id });
    await enrolUser(db, reader.id, course.id);
    const enrolments = `/api/v1/courses/${course.slug}/enrolments`;

    expect(await createClient(url()).del(enrolments)).toMatchObject(forbidden);
    expect(await (await clientFor(owner)).del(enrolments)).toMatchObject(forbidden);
    const client = await clientFor(reader);
    const left = await client.del(enrolments);
    expect(left.status).toBe(200);
    expect(left.json).toEqual({ enrolled: false });
    expect((await client.get('/api/v1/courses')).json).toEqual([]);
    // The row stays, so that coming back finds everything.
    const row = await db.query('select status from enrollments where user_id = $1', [reader.id]);
    expect(row.rows).toEqual([{ status: 'withdrawn' }]);
    expect(await client.del(enrolments)).toMatchObject(noCourse(course.slug));
  });
});

describe('GET /api/v1/courses/manage', () => {
  it("lists somebody's own courses, and for an admin also those without an owner", async () => {
    expect(await createClient(url()).get('/api/v1/courses/manage')).toMatchObject(forbidden);
    const owner = await createUser(db);
    const own = await createCourse(db, { ownerId: owner.id });
    const orphan = await createCourse(db);
    await enrolUser(db, (await createUser(db)).id, own.id);
    await enrolUser(db, (await createUser(db)).id, own.id, 'withdrawn');

    const res = await (await clientFor(owner)).get('/api/v1/courses/manage');
    expect(Object.keys((res.json as object[])[0]!)).toEqual(['slug', 'title', 'ownerId', 'ownerHandle', 'people']);
    expect(res.json).toMatchObject([{ slug: own.slug, ownerId: owner.id, ownerHandle: owner.handle, people: 1 }]);

    const admins = (await (await loggedInUser(db, url(), { role: 'admin' })).get('/api/v1/courses/manage')).json as Record<string, unknown>[];
    expect(admins.map((r) => r.slug)).toContain(orphan.slug);
    expect(admins.map((r) => r.slug)).not.toContain(own.slug);
    expect(admins.find((r) => r.slug === orphan.slug)).toMatchObject({ ownerId: null, ownerHandle: null, people: 0 });
  });
});

describe('PATCH /api/v1/courses/:courseSlug', () => {
  it('gives a course to somebody else, and keeps it readable for who gave it', async () => {
    const [owner, heir] = [await createUser(db), await createUser(db)];
    const course = await createCourse(db, { ownerId: owner.id });
    await enrolUser(db, heir.id, course.id);
    const path = `/api/v1/courses/${course.slug}`;
    const client = await clientFor(owner);

    expect(await client.patch(path, {})).toMatchObject({ status: 400, json: { message: 'owner must be the username of an account.' } });
    expect(await client.patch(path, { owner: 'nobody-here' })).toMatchObject({ status: 404 });
    const heirClient = await clientFor(heir);
    expect(await heirClient.patch(path, { owner: heir.handle })).toMatchObject(forbidden);

    const moved = await client.patch(path, { owner: heir.handle });
    expect(moved.status).toBe(200);
    expect(moved.json).toEqual({ slug: course.slug, ownerId: heir.id, ownerHandle: heir.handle });
    expect((await client.get('/api/v1/courses')).json).toMatchObject([{ slug: course.slug, owned: false, ownerHandle: heir.handle }]);
    expect((await heirClient.get(`${path}/people`)).json).toMatchObject([{ id: owner.id }]);
    const log = await db.query(`select action, meta from audit_log where target = $1`, [course.slug]);
    expect(log.rows).toEqual([
      { action: 'course.ownership_transferred', meta: { from: owner.id, to: heir.id, courseId: course.id } },
    ]);
  });

  it('lets an admin give an owner to a course without one, and to no other', async () => {
    const [owner, heir] = [await createUser(db), await createUser(db)];
    const owned = await createCourse(db, { ownerId: owner.id });
    const orphan = await createCourse(db);
    const admin = await loggedInUser(db, url(), { role: 'admin' });
    expect(await admin.patch(`/api/v1/courses/${owned.slug}`, { owner: heir.handle })).toMatchObject(noCourse(owned.slug));
    expect(await (await clientFor(owner)).patch(`/api/v1/courses/${orphan.slug}`, { owner: owner.handle })).toMatchObject(noCourse(orphan.slug));
    expect((await admin.patch(`/api/v1/courses/${orphan.slug}`, { owner: heir.handle })).status).toBe(200);
    expect((await (await clientFor(heir)).get('/api/v1/courses')).json).toMatchObject([{ slug: orphan.slug, owned: true }]);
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
