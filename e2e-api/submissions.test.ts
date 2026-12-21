import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient, type ApiClient } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import {
  createCourse,
  createUser,
  enrolUser,
  login,
  loggedInUser,
  type FixtureCourse,
  type FixtureUser,
} from './lib/fixtures.ts';

// Exercise-submission and grading contracts (design §9.4). The load-bearing
// lines a Go port has to reproduce:
//   - PUT validates anchors against the SNAPSHOT — frozen for the life of the
//     submission from the first save on, so later edits to the lesson never
//     move a stored anchor;
//   - draft -> submitted -> returned are one-way transitions enforced per
//     route: PUT refuses anything but 'draft', submit is idempotent (a retry
//     changes nothing and earns nothing), grade refuses a 'draft';
//   - `returned_at` is stamped once (coalesce) and exactly ONE
//     `exercise_returned` event exists per submission, owned by the STUDENT;
//   - policy: exercise routes are student SELF cells (teachers 403 even on
//     their own account); SAVING and SUBMITTING additionally require an ACTIVE
//     enrolment — a fact the matrix cannot express, checked after policy;
//     grading is teacher OWN_COURSE plus an ANY_COURSE cell for admins (§5:
//     they grade anything); the queue is a teacher role floor — no admin cell;

const url = () => inject('CONTRACT_API_URL');

let db: Pool;
beforeAll(() => {
  db = createDb(inject('CONTRACT_DB_URL'));
});
afterAll(async () => {
  await db.end();
});

/** A lesson's blocks, written literally (never through api-go/internal/content/parse.go). */
const CODE_SOURCE = 'package main\n\nfunc main() {\n\tprintln("bug")\n}\n'; // 5 lines as codeLineCount counts them
const EXERCISE_BLOCKS = [
  { type: 'prose', markdown: 'Fix the bug below.', html: '<p>Fix the bug below.</p>' },
  { type: 'code', language: 'go', source: CODE_SOURCE },
  {
    type: 'rubric',
    criteria: [
      { name: 'Correctness', max: 5, track: 'foundations' },
      { name: 'Style', max: 3 },
    ],
  },
];
/** An exercise that declares no rubric — grading it may only add annotations. */
const NO_RUBRIC_BLOCKS = [
  { type: 'prose', markdown: 'Annotate this one.', html: '<p>Annotate this one.</p>' },
  { type: 'code', language: 'go', source: CODE_SOURCE },
];

/** A course with an exercise, a rubric-less exercise, a reading lesson and a quiz. */
async function exerciseCourse(ownerId?: string): Promise<FixtureCourse> {
  return createCourse(db, {
    ownerId,
    visibility: 'open',
    lessons: [
      { slug: 'ex', kind: 'exercise', blocks: EXERCISE_BLOCKS },
      { slug: 'no-rubric', kind: 'exercise', blocks: NO_RUBRIC_BLOCKS },
      { slug: 'reading', kind: 'lesson' },
      { slug: 'quizl', kind: 'quiz', blocks: [{ type: 'quiz', questions: [] }] },
    ],
  });
}

/** createUser + login (+ ACTIVE enrolment when a course is given), KEEPING the fixture user (its handle is needed later). */
async function signIn(roles: string[], courseId?: string): Promise<{ client: ApiClient; user: FixtureUser }> {
  const user = await createUser(db, { roles });
  if (courseId) await enrolUser(db, user.id, courseId);
  return { client: await loginOf(user), user };
}

/** Log in a fixture user created earlier. */
async function loginOf(user: FixtureUser): Promise<ApiClient> {
  const client = createClient(url());
  const res = await login(client, user.email, user.password);
  if (res.status !== 200) throw new Error(`loginOf failed with ${res.status}: ${res.text}`);
  return client;
}

const asRecord = (value: unknown): Record<string, unknown> => value as Record<string, unknown>;
const asRecords = (value: unknown): Record<string, unknown>[] => value as Record<string, unknown>[];

/** The wire shape every submission route serializes — no `awarded`. */
const SUBMISSION_KEYS = [
  'id',
  'lessonSlug',
  'status',
  'snapshot',
  'snapshotHash',
  'annotations',
  'rubricScores',
  'submittedAt',
  'returnedAt',
  'createdAt',
  'updatedAt',
];

const annotation = (
  blockIndex: number,
  startLine: number,
  endLine: number,
  body: string,
  extra: Record<string, unknown> = {},
) => ({ blockIndex, startLine, endLine, body, ...extra });

const rowsOf = async (sql: string, params: unknown[] = []) => (await db.query(sql, params)).rows;

const gradePath = (course: FixtureCourse, lessonSlug: string, userId: string) =>
  `/api/v1/courses/${course.slug}/lessons/${lessonSlug}/submissions/${userId}/grade`;

describe('GET /api/v1/courses/:courseSlug/lessons/:lessonSlug/submission', () => {
  it('orders lookups before policy, and answers 404 until a submission exists', async () => {
    const course = await exerciseCourse();
    const student = await loggedInUser(db, url(), { roles: ['student'] });

    const noCourse = await student.get('/api/v1/courses/no-such/lessons/ex/submission');
    expect(noCourse.status).toBe(404);
    expect(noCourse.json).toEqual({ message: 'Course not found: no-such' });

    // Archived lessons are invisible, exactly like on the lesson route.
    const archived = await createCourse(db, {
      visibility: 'open',
      lessons: [{ slug: 'ex', kind: 'exercise', blocks: EXERCISE_BLOCKS, archived: true }],
    });
    for (const [path, message] of [
      [`/api/v1/courses/${course.slug}/lessons/nope/submission`, 'Lesson not found: nope'],
      [`/api/v1/courses/${archived.slug}/lessons/ex/submission`, 'Lesson not found: ex'],
    ] as const) {
      const res = await student.get(path);
      expect(res.status).toBe(404);
      expect(res.json).toEqual({ message });
    }

    // Policy after the lookups — and lesson:exercise:read is a STUDENT SELF
    // cell, so anonymous AND teachers (even the course owner) are refused.
    const anon = await createClient(url()).get(`/api/v1/courses/${course.slug}/lessons/ex/submission`);
    expect(anon.status).toBe(403);
    expect(anon.json).toEqual({ message: 'Forbidden' });

    for (const roles of [['teacher'], ['admin']] as const) {
      const actor = await loggedInUser(db, url(), { roles });
      const res = await actor.get(`/api/v1/courses/${course.slug}/lessons/ex/submission`);
      expect(res.status).toBe(403);
      expect(res.json).toEqual({ message: 'Forbidden' });
    }

    // A student with no submission gets a 404 on the SUBMISSION, not an empty
    // object. Note there is deliberately NO kind check on this route: asking
    // for a reading lesson's submission is also a 404, never a 409.
    const none = await student.get(`/api/v1/courses/${course.slug}/lessons/ex/submission`);
    expect(none.status).toBe(404);
    expect(none.json).toEqual({ message: 'No submission yet for lesson: ex' });

    const reading = await student.get(`/api/v1/courses/${course.slug}/lessons/reading/submission`);
    expect(reading.status).toBe(404);
    expect(reading.json).toEqual({ message: 'No submission yet for lesson: reading' });
  });
});

describe('PUT /api/v1/courses/:courseSlug/lessons/:lessonSlug/submission', () => {
  it('refuses both write routes without ACTIVE enrolment, leaving no row behind', async () => {
    const course = await exerciseCourse();
    const { client: student, user } = await signIn(['student']);

    // Policy's SELF cell lets any logged-in student through — the ENROLMENT is
    // what §9.4 restricts to learners of the course (same fact the quiz submit
    // route and courses detail report). 403 after policy, before kind/body: a
    // stranger learns nothing about the lesson from either write route.
    const draft = await student.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, { annotations: [] });
    expect(draft.status).toBe(403);
    expect(draft.json).toEqual({ message: 'You are not enrolled in this course.' });
    const sent = await student.post(`/api/v1/courses/${course.slug}/lessons/ex/submission/submit`);
    expect(sent.status).toBe(403);
    // Even a malformed body is refused as an outsider, not answered 400.
    const garbage = await student.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, { annotations: 'x' });
    expect(garbage.status).toBe(403);

    // Refusals wrote NOTHING — no submission row, and no progress either.
    expect(await rowsOf(`select id from exercise_submissions where user_id = $1`, [user.id])).toEqual([]);
    expect(await rowsOf(`select state from lesson_progress where user_id = $1`, [user.id])).toEqual([]);

    // 'invited' and 'withdrawn' are not 'active': neither may write.
    await enrolUser(db, user.id, course.id, 'invited');
    expect(
      (await student.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, { annotations: [] })).status,
    ).toBe(403);
    await enrolUser(db, user.id, course.id, 'withdrawn');
    expect((await student.post(`/api/v1/courses/${course.slug}/lessons/ex/submission/submit`)).status).toBe(403);

    // ACTIVE enrolment is the only missing fact: both routes answer then.
    await enrolUser(db, user.id, course.id);
    const saved = await student.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, { annotations: [] });
    expect(saved.status).toBe(200);
    expect((await student.post(`/api/v1/courses/${course.slug}/lessons/ex/submission/submit`)).status).toBe(200);

    // Reads stay open regardless — the withdrawn learner still GETs the work
    // they left behind (the gate is on WRITES only).
    await enrolUser(db, user.id, course.id, 'withdrawn');
    const seen = await student.get(`/api/v1/courses/${course.slug}/lessons/ex/submission`);
    expect(seen.status).toBe(200);
    expect(asRecord(seen.json).status).toBe('submitted');
  });

  it('creates a draft with the exact wire shape, replacing annotations wholesale', async () => {
    const course = await exerciseCourse();
    const { client: student, user } = await signIn(['student'], course.id);

    // `annotations` is required — an absent key is not an empty array.
    const noKey = await student.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, {});
    expect(noKey.status).toBe(400);
    expect(noKey.json).toEqual({
      message: 'annotations must be an array of { blockIndex, startLine, endLine, body }.',
    });

    const first = await student.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, {
      annotations: [
        annotation(1, 4, 4, '  the println is a typo  ', { track: 'foundations' }),
        annotation(1, 3, 3, 'main looks fine'),
      ],
    });
    expect(first.status).toBe(200);
    const body = asRecord(first.json);
    expect(Object.keys(body)).toEqual(SUBMISSION_KEYS);
    expect(body.lessonSlug).toBe('ex');
    expect(body.status).toBe('draft');
    // Bodies are trimmed on the way in; tracks kept verbatim. Ordered by
    // (block_index, start_line, end_line, ...) — sent 4-then-3, back 3-then-4.
    expect(body.annotations).toEqual([
      {
        id: expect.stringMatching(/^[0-9a-f-]{36}$/),
        blockIndex: 1,
        startLine: 3,
        endLine: 3,
        body: 'main looks fine',
        track: null,
        parentId: null,
        authorId: user.id,
        createdAt: expect.any(String),
      },
      {
        id: expect.stringMatching(/^[0-9a-f-]{36}$/),
        blockIndex: 1,
        startLine: 4,
        endLine: 4,
        body: 'the println is a typo',
        track: 'foundations',
        parentId: null,
        authorId: user.id,
        createdAt: expect.any(String),
      },
    ]);
    expect(body.rubricScores).toEqual([]);
    expect(body.submittedAt).toBeNull();
    expect(body.returnedAt).toBeNull();
    expect(body.snapshotHash).toMatch(/^[0-9a-f]{64}$/);
    // The snapshot is the lesson AS PRESENTED — for exercise blocks (no quiz),
    // verbatim.
    expect(body.snapshot).toEqual(EXERCISE_BLOCKS);

    const stored = await rowsOf(
      `select status, snapshot_hash from exercise_submissions where user_id = $1 and lesson_id = $2`,
      [user.id, course.lessons[0]!.id],
    );
    expect(stored).toHaveLength(1);
    expect(stored[0].status).toBe('draft');
    expect(stored[0].snapshot_hash).toBe(body.snapshotHash);

    // A second save REPLACES the set: old rows are gone, not appended to.
    const second = await student.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, {
      annotations: [annotation(1, 1, 2, 'only this one now')],
    });
    expect(second.status).toBe(200);
    expect(asRecords(asRecord(second.json).annotations)).toHaveLength(1);
    expect((await rowsOf(`select id from annotations where submission_id = $1`, [body.id])).length).toBe(1);

    // An empty array is a legitimate save: it clears every annotation.
    const cleared = await student.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, {
      annotations: [],
    });
    expect(asRecord(cleared.json).annotations).toEqual([]);
    expect((await rowsOf(`select id from annotations where submission_id = $1`, [body.id])).length).toBe(0);

    // Wrong kind is 409, naming the actual kind — after policy, before body.
    const wrongKind = await student.put(`/api/v1/courses/${course.slug}/lessons/reading/submission`, {
      annotations: 'nope',
    });
    expect(wrongKind.status).toBe(409);
    expect(wrongKind.json).toEqual({
      message: 'Only lessons of kind "exercise" have submissions; this lesson is kind "lesson".',
    });
    const quizKind = await student.put(`/api/v1/courses/${course.slug}/lessons/quizl/submission`, {
      annotations: [],
    });
    expect(quizKind.status).toBe(409);
    expect(quizKind.json).toEqual({
      message: 'Only lessons of kind "exercise" have submissions; this lesson is kind "quiz".',
    });

    // Teachers cannot save even on their own account — the cell is student SELF.
    const teacher = await loggedInUser(db, url(), { roles: ['teacher'] });
    const refused = await teacher.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, {
      annotations: [],
    });
    expect(refused.status).toBe(403);

    // Drafting completed nothing and emitted nothing.
    expect(await rowsOf(`select state from lesson_progress where user_id = $1`, [user.id])).toEqual([]);
    expect(await rowsOf(`select type from activity_events where user_id = $1`, [user.id])).toEqual([]);
  });

  it('refuses malformed annotations and out-of-range anchors, leaving no row behind', async () => {
    const course = await exerciseCourse();
    const { client: student, user } = await signIn(['student'], course.id);
    const put = (annotations: unknown) =>
      student.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, { annotations });

    for (const [value, message] of [
      [{}, 'annotations must be an array of { blockIndex, startLine, endLine, body }.'],
      [[null], 'annotations[0] must be an object.'],
      [[annotation(-1, 1, 1, 'x')], 'annotations[0].blockIndex must be a non-negative integer.'],
      [[annotation(1, 0, 1, 'x')], 'annotations[0].startLine must be an integer of at least 1.'],
      [[annotation(1, 1, 0.5, 'x')], 'annotations[0].endLine must be an integer of at least 1.'],
      // Backwards ranges are refused, never swapped.
      [[annotation(1, 4, 2, 'x')], 'annotations[0]: endLine (2) is before startLine (4).'],
      [[{ blockIndex: 1, startLine: 1, endLine: 1, body: '   ' }], 'annotations[0].body must be a non-empty string.'],
      [[annotation(1, 1, 1, 'x'.repeat(10_001))], 'annotations[0].body exceeds 10000 characters.'],
      [[annotation(1, 1, 1, 'x', { track: '  ' })], 'annotations[0].track must be a non-empty string when present.'],
      [Array.from({ length: 501 }, () => ({})), 'A submission may carry at most 500 annotations.'],
    ] as const) {
      const res = await put(value);
      expect(res.status).toBe(400);
      expect(res.json).toEqual({ message });
    }

    // Anchors are checked against the snapshot's REAL blocks and line counts:
    // block 0 is prose, block 2 a rubric — only index 1 is annotatable. The
    // trailing newline does not count as a line: this source has 5.
    for (const [value, message] of [
      [[annotation(0, 1, 1, 'x')], 'annotations[0]: block 0 of this submission is not an annotatable code block.'],
      [[annotation(2, 1, 1, 'x')], 'annotations[0]: block 2 of this submission is not an annotatable code block.'],
      [[annotation(9, 1, 1, 'x')], 'annotations[0]: block 9 of this submission is not an annotatable code block.'],
      [[annotation(1, 1, 6, 'x')], 'annotations[0]: lines 1-6 fall outside block 1, which has 5 lines.'],
    ] as const) {
      const res = await put(value);
      expect(res.status).toBe(400);
      expect(res.json).toEqual({ message });
    }

    // Every rejection above rolled back BEFORE the row was created: a failed
    // first save leaves no half-started submission.
    expect(await rowsOf(`select id from exercise_submissions where user_id = $1`, [user.id])).toEqual([]);
  });

  it('validates against the FROZEN snapshot, not the live lesson', async () => {
    const course = await exerciseCourse();
    const first = await signIn(['student'], course.id);
    const second = await signIn(['student'], course.id);

    // First student anchors lines 3-5 and saves.
    const created = await first.client.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, {
      annotations: [annotation(1, 3, 5, 'anchored while the code was this long')],
    });
    expect(created.status).toBe(200);

    // Shrink the lesson's code block to one line — the stored snapshot must not care.
    await db.query(`update lessons set blocks = $2::jsonb where id = $1`, [
      course.lessons[0]!.id,
      JSON.stringify([EXERCISE_BLOCKS[0], { type: 'code', language: 'go', source: 'package main\n' }]),
    ]);

    // The existing draft still validates against ITS snapshot (lines 3-5 are
    // gone from the lesson but live on in the submission), and its snapshot is
    // unchanged.
    const again = await first.client.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, {
      annotations: [annotation(1, 3, 5, 'still fine')],
    });
    expect(again.status).toBe(200);
    expect(asRecord(again.json).snapshot).toEqual(EXERCISE_BLOCKS);

    // A brand-new submission now snapshots the NEW content — line 4 no longer exists.
    const fresh = await second.client.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, {
      annotations: [annotation(1, 3, 5, 'too late')],
    });
    expect(fresh.status).toBe(400);
    expect(fresh.json).toEqual({
      message: 'annotations[0]: lines 3-5 fall outside block 1, which has 1 lines.',
    });
  });
});

describe('POST /api/v1/courses/:courseSlug/lessons/:lessonSlug/submission/submit', () => {
  it('creates and completes from nothing, then locks the draft forever', async () => {
    const course = await exerciseCourse();
    const { client: student, user } = await signIn(['student'], course.id);

    // Submitting an exercise never opened is legitimate — no PUT needed.
    const submitted = await student.post(`/api/v1/courses/${course.slug}/lessons/ex/submission/submit`);
    expect(submitted.status).toBe(200);
    const body = asRecord(submitted.json);
    // Submitting is the only submission write that can earn something — and
    // `awarded` comes FIRST in the object, before id.
    expect(Object.keys(body)).toEqual(['awarded', ...SUBMISSION_KEYS]);
    expect(body.status).toBe('submitted');
    expect(body.submittedAt).toEqual(expect.any(String));
    expect(body.returnedAt).toBeNull();
    expect(body.rubricScores).toEqual([]);
    expect(body.awarded).toEqual({ badges: [], degrees: [] });

    // DB effects the response cannot show: completion + exactly one event.
    const progress = await rowsOf(
      `select state, completed_at is not null as done from lesson_progress where user_id = $1 and lesson_id = $2`,
      [user.id, course.lessons[0]!.id],
    );
    expect(progress).toEqual([{ state: 'complete', done: true }]);

    const events = await rowsOf(
      `select type, meta from activity_events where user_id = $1 and lesson_id = $2`,
      [user.id, course.lessons[0]!.id],
    );
    expect(events).toHaveLength(1);
    expect(events[0].type).toBe('exercise_submitted');
    expect(events[0].meta).toEqual({ submissionId: body.id, snapshotHash: body.snapshotHash });

    // A submitted submission is finished work: PUT refuses it.
    const edit = await student.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, { annotations: [] });
    expect(edit.status).toBe(409);
    expect(edit.json).toEqual({
      message: 'This submission has already been submitted; it can no longer be edited.',
    });

    // Retry is idempotent in every observable way: same row, same timestamps,
    // and NO awards on a call that changed nothing.
    const retry = await student.post(`/api/v1/courses/${course.slug}/lessons/ex/submission/submit`);
    expect(retry.status).toBe(200);
    expect(asRecord(retry.json)).toEqual({ ...body, awarded: { badges: [], degrees: [] } });

    // Wrong kind and policy mirror the PUT route (kind after policy, before anything else).
    const teacher = await loggedInUser(db, url(), { roles: ['teacher'] });
    expect((await teacher.post(`/api/v1/courses/${course.slug}/lessons/ex/submission/submit`)).status).toBe(403);
    const wrongKind = await student.post(`/api/v1/courses/${course.slug}/lessons/reading/submission/submit`);
    expect(wrongKind.status).toBe(409);
    expect(wrongKind.json).toEqual({
      message: 'Only lessons of kind "exercise" have submissions; this lesson is kind "lesson".',
    });

    // Still exactly one event and one progress row after all of that.
    expect((await rowsOf(`select id from activity_events where user_id = $1`, [user.id])).length).toBe(1);
    expect((await rowsOf(`select user_id from lesson_progress where user_id = $1`, [user.id])).length).toBe(1);
  });
});

describe('GET /api/v1/courses/:courseSlug/lessons/:lessonSlug/submissions/:userId', () => {
  it('is the owning-teacher view: OWN_COURSE with an ANY_COURSE cell for admins, 404 for missing rows', async () => {
    const owner = await createUser(db, { roles: ['teacher'] });
    const course = await exerciseCourse(owner.id);
    const student = await signIn(['student'], course.id);
    await student.client.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, {
      annotations: [annotation(1, 4, 4, 'my note')],
    });

    // Anonymous fails the policy gate before anything else — even though this
    // route would answer 403 for a caller who simply cannot grade.
    const anon = await createClient(url()).get(
      `/api/v1/courses/${course.slug}/lessons/ex/submissions/${student.user.id}`,
    );
    expect(anon.status).toBe(403);

    const teacher = await loginOf(owner);
    const ownerView = await teacher.get(`/api/v1/courses/${course.slug}/lessons/ex/submissions/${student.user.id}`);
    expect(ownerView.status).toBe(200);
    expect(Object.keys(asRecord(ownerView.json))).toEqual(SUBMISSION_KEYS); // never a student-flavoured shape
    expect(asRecords(asRecord(ownerView.json).annotations)).toHaveLength(1);

    // A valid-but-unknown user id is a 404 naming the LESSON, not the user.
    const missing = await teacher.get(
      `/api/v1/courses/${course.slug}/lessons/ex/submissions/${crypto.randomUUID()}`,
    );
    expect(missing.status).toBe(404);
    expect(missing.json).toEqual({ message: 'No submission from this student for lesson: ex' });

    // The kind check the sibling routes already run: a non-exercise lesson is
    // a 409 naming the kind, never a quiet 404 that pretends the student just
    // has no row. (Policy still runs FIRST — see the anonymous caller above.)
    const wrongLesson = await teacher.get(
      `/api/v1/courses/${course.slug}/lessons/reading/submissions/${student.user.id}`,
    );
    expect(wrongLesson.status).toBe(409);
    expect(wrongLesson.json).toEqual({
      // The fixture's "reading" slug is a plain kind-"lesson" lesson.
      message: 'Only lessons of kind "exercise" have submissions; this lesson is kind "lesson".',
    });

    // Unknown course still 404s before the policy gate.
    const noCourse = await teacher.get('/api/v1/courses/no-such/lessons/ex/submissions/x');
    expect(noCourse.status).toBe(404);
    expect(noCourse.json).toEqual({ message: 'Course not found: no-such' });

    // submission:grade is teacher OWN_COURSE plus an ANY_COURSE cell for
    // ADMINS (§5: they grade any course's work) — another teacher is refused,
    // an admin sees the same row. The student themself has no cell here either
    // — they read through their own .../submission route.
    for (const [roles, client] of [
      [['teacher'], await loggedInUser(db, url(), { roles: ['teacher'] })],
      [['student'], student.client],
    ] as const) {
      const res = await client.get(`/api/v1/courses/${course.slug}/lessons/ex/submissions/${student.user.id}`);
      expect(res.status, roles.join()).toBe(403);
      expect(res.json).toEqual({ message: 'Forbidden' });
    }

    // An admin owns nothing and is enrolled in nothing — ANY_COURSE still reads.
    const adminView = await (await loggedInUser(db, url(), { roles: ['admin'] })).get(
      `/api/v1/courses/${course.slug}/lessons/ex/submissions/${student.user.id}`,
    );
    expect(adminView.status).toBe(200);
    expect(asRecord(adminView.json).id).toBe(asRecord(ownerView.json).id);

    // The student's own view shows the same row.
    const ownView = await student.client.get(`/api/v1/courses/${course.slug}/lessons/ex/submission`);
    expect(asRecord(ownView.json).id).toBe(asRecord(ownerView.json).id);
  });
});

describe('POST /api/v1/courses/:courseSlug/lessons/:lessonSlug/submissions/:userId/grade', () => {
  it('gives admins an ANY_COURSE cell for reading and grading', async () => {
    const owner = await createUser(db, { roles: ['teacher'] });
    const course = await exerciseCourse(owner.id);
    const student = await signIn(['student'], course.id);
    await student.client.post(`/api/v1/courses/${course.slug}/lessons/ex/submission/submit`);

    // The admin owns no course and is enrolled in none — grading used to be
    // unreachable for them entirely. BOTH gates of this route must open at
    // once: submission:grade, and rubric:score for the score array.
    const adminUser = await createUser(db, { roles: ['admin'] });
    const graded = await (await loginOf(adminUser)).post(gradePath(course, 'ex', student.user.id), {
      rubricScores: [
        { criterion: 'Correctness', points: 4 },
        { criterion: 'Style', points: 2 },
      ],
    });
    expect(graded.status).toBe(200);
    const body = asRecord(graded.json);
    expect(body.status).toBe('returned');
    expect(asRecords(body.rubricScores).map((s) => [s.criterion, s.points, s.scoredBy])).toEqual([
      ['Correctness', 4, adminUser.id],
      ['Style', 2, adminUser.id],
    ]);

    // Not a shadow copy: the owning teacher reads back THE row they own.
    const ownerView = await (await loginOf(owner)).get(
      `/api/v1/courses/${course.slug}/lessons/ex/submissions/${student.user.id}`,
    );
    expect(asRecord(ownerView.json).id).toBe(body.id);

    // And the student is the one notified, exactly once.
    expect(
      (await rowsOf(`select id from activity_events where user_id = $1 and type = 'exercise_returned'`, [
        student.user.id,
      ])).length,
    ).toBe(1);
  });

  it('orders policy and body shape before any submission lookup', async () => {
    const owner = await createUser(db, { roles: ['teacher'] });
    const course = await exerciseCourse(owner.id);
    const teacher = await loginOf(owner);
    const student = await signIn(['student'], course.id);
    const path = gradePath(course, 'ex', student.user.id);

    // Policy first: a student (even "grading" their own id) and an anonymous
    // caller 403 whatever the body says.
    expect((await student.client.post(path, { rubricScores: 'garbage' })).status).toBe(403);
    expect((await createClient(url()).post(path)).status).toBe(403);

    // The rubric gate is SEPARATE from submission:grade (MATRIX keeps them as
    // two cells of one row so a future TA split needs no route change) — but
    // both are teacher OWN_COURSE today, so an outsider teacher 403s on the
    // first gate and the split is not observable through HTTP.
    const outsider = await loggedInUser(db, url(), { roles: ['teacher'] });
    expect(
      (await outsider.post(path, { rubricScores: [{ criterion: 'Correctness', points: 1 }] })).status,
    ).toBe(403);

    // Wrong kind is 409 before body validation.
    const wrongKind = await teacher.post(gradePath(course, 'reading', student.user.id), {
      rubricScores: 'garbage',
    });
    expect(wrongKind.status).toBe(409);

    // Shape errors are answered BEFORE the submission row is even looked for:
    // garbage bodies against a student who has never submitted get 400s.
    for (const [bodyValue, message] of [
      [{ rubricScores: 'x' }, 'rubricScores must be an array of { criterion, points }.'],
      [{ rubricScores: [3] }, 'rubricScores[0] must be an object.'],
      [{ rubricScores: [{ criterion: '  ', points: 1 }] }, 'rubricScores[0].criterion must be a non-empty string.'],
      [{ rubricScores: [{ criterion: 'a', points: -1 }] }, 'rubricScores[0].points must be a non-negative number.'],
      [
        { rubricScores: [{ criterion: 'a', points: Number.NaN }] },
        'rubricScores[0].points must be a non-negative number.',
      ],
      [{ annotations: 'x' }, 'annotations must be an array of { parentId?, blockIndex?, startLine?, endLine?, body, track? }.'],
      [{ annotations: [{ parentId: 5, body: 'x' }] }, 'annotations[0].parentId must be a string or null.'],
      [
        // A reply (parentId set) carries no anchor of its own — sending one is refused, never ignored.
        { annotations: [{ parentId: crypto.randomUUID(), blockIndex: 1, startLine: 1, endLine: 1, body: 'x' }] },
        'annotations[0] is a reply (parentId set) — blockIndex/startLine/endLine are derived from the annotation it replies to and must not be sent.',
      ],
      // ...and a top-level annotation MUST carry one.
      [{ annotations: [{ body: 'no anchor' }] }, 'annotations[0].blockIndex must be a non-negative integer (required on a top-level annotation).'],
      [
        { annotations: Array.from({ length: 501 }, (_, i) => ({ blockIndex: 1, startLine: 1, endLine: 1, body: `n${i}` })) },
        'A single grade call may add at most 500 annotations.',
      ],
    ] as const) {
      const res = await teacher.post(path, bodyValue);
      expect(res.status).toBe(400);
      expect(res.json).toEqual({ message });
    }

    // Only now: no submission row means 404 with the teacher's own wording.
    const missing = await teacher.post(path, {});
    expect(missing.status).toBe(404);
    expect(missing.json).toEqual({ message: 'No submission from this student for lesson: ex' });

    // A draft is not gradeable — 409 with the flow named.
    await student.client.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, { annotations: [] });
    const draft = await teacher.post(path, {});
    expect(draft.status).toBe(409);
    expect(draft.json).toEqual({
      message: 'This submission is still a draft; there is nothing to grade until the student submits it.',
    });

    // Nothing was graded anywhere in all of the above (scoped to THIS course —
    // other tests share the database).
    expect(
      await rowsOf(
        `select s.id from exercise_submissions s join lessons l on l.id = s.lesson_id
           where l.course_id = $1 and s.status <> 'draft'`,
        [course.id],
      ),
    ).toEqual([]);
  });

  it('matches rubricScores against the FROZEN snapshot, exactly once each', async () => {
    const owner = await createUser(db, { roles: ['teacher'] });
    const course = await exerciseCourse(owner.id);
    const teacher = await loginOf(owner);
    const student = await signIn(['student'], course.id);
    await student.client.post(`/api/v1/courses/${course.slug}/lessons/ex/submission/submit`);

    for (const [rubricScores, message] of [
      [[], 'rubricScores must cover every declared criterion; missing: Correctness, Style.'],
      [[{ criterion: 'Bogus', points: 1 }], 'rubricScores: "Bogus" is not a criterion declared on this exercise (declared: Correctness, Style).'],
      [
        [
          { criterion: 'Correctness', points: 1 },
          { criterion: 'Correctness', points: 2 },
        ],
        'rubricScores: "Correctness" is scored twice in the same request.',
      ],
      [[{ criterion: 'Style', points: 4 }], 'rubricScores: "Style" must score between 0 and 3, got 4.'],
      [[{ criterion: 'Correctness', points: 1 }], 'rubricScores must cover every declared criterion; missing: Style.'],
    ] as const) {
      const res = await teacher.post(gradePath(course, 'ex', student.user.id), { rubricScores });
      expect(res.status).toBe(400);
      expect(res.json).toEqual({ message });
    }

    // An exercise with NO rubric block refuses any scores at all — and the
    // criteria are read from the FROZEN snapshot: rewrite the live lesson's
    // rubric and the old names are still what gets matched.
    const bare = await signIn(['student'], course.id);
    await bare.client.post(`/api/v1/courses/${course.slug}/lessons/no-rubric/submission/submit`);
    const noRubric = await teacher.post(gradePath(course, 'no-rubric', bare.user.id), {
      rubricScores: [{ criterion: 'Correctness', points: 1 }],
    });
    expect(noRubric.status).toBe(400);
    expect(noRubric.json).toEqual({ message: 'This exercise has no rubric block; rubricScores must be empty.' });

    await db.query(`update lessons set blocks = $2::jsonb where id = $1`, [
      course.lessons[0]!.id,
      JSON.stringify([...EXERCISE_BLOCKS.slice(0, 2), { type: 'rubric', criteria: [{ name: 'Clarity', max: 2 }] }]),
    ]);
    const staleName = await teacher.post(gradePath(course, 'ex', student.user.id), {
      rubricScores: [{ criterion: 'Clarity', points: 1 }],
    });
    expect(staleName.status).toBe(400);
    expect(staleName.json).toEqual({
      message: 'rubricScores: "Clarity" is not a criterion declared on this exercise (declared: Correctness, Style).',
    });

    // Teacher annotations anchor against the snapshot with the same rule as
    // the student's own PUT — one rule for "does this anchor exist", not two.
    const badAnchor = await teacher.post(gradePath(course, 'no-rubric', bare.user.id), {
      annotations: [annotation(0, 1, 1, 'prose is not code')],
    });
    expect(badAnchor.status).toBe(400);
    expect(badAnchor.json).toEqual({
      message: 'annotations[0]: block 0 of this submission is not an annotatable code block.',
    });

    // A reply's parent must live on THIS submission — another student's
    // annotation id, valid uuid and all, simply is not there.
    const other = await signIn(['student'], course.id);
    await other.client.put(`/api/v1/courses/${course.slug}/lessons/no-rubric/submission`, {
      annotations: [annotation(1, 1, 1, 'someone else note')],
    });
    const foreignId = asRecords(
      asRecord((await other.client.get(`/api/v1/courses/${course.slug}/lessons/no-rubric/submission`)).json).annotations,
    )[0]!.id as string;
    const crossSubmission = await teacher.post(gradePath(course, 'no-rubric', bare.user.id), {
      annotations: [{ parentId: foreignId, body: 'replying across submissions' }],
    });
    expect(crossSubmission.status).toBe(400);
    expect(crossSubmission.json).toEqual({
      message: 'annotations[0].parentId does not name an existing annotation on this submission.',
    });

    // Meanwhile the bare exercise grades fine with zero scores.
    const ok = await teacher.post(gradePath(course, 'no-rubric', bare.user.id), { rubricScores: [] });
    expect(ok.status).toBe(200);
  });

  it('grades in one call, returns once, and upserts scores in place', async () => {
    const owner = await createUser(db, { roles: ['teacher'] });
    const course = await exerciseCourse(owner.id);
    const teacher = await loginOf(owner);
    const student = await signIn(['student'], course.id);

    // Student drafts an annotation and submits.
    const draft = await student.client.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, {
      annotations: [annotation(1, 4, 4, 'is this the bug?')],
    });
    expect(draft.status).toBe(200);
    const studentNoteId = asRecords(asRecord(draft.json).annotations)[0]!.id as string;
    await student.client.post(`/api/v1/courses/${course.slug}/lessons/ex/submission/submit`);

    // One call: full rubric + a top-level annotation + a reply to the STUDENT'S.
    const graded = await teacher.post(gradePath(course, 'ex', student.user.id), {
      rubricScores: [
        { criterion: 'Correctness', points: 4 },
        { criterion: 'Style', points: 2 },
      ],
      annotations: [
        annotation(1, 3, 3, 'the real bug is the println typo'),
        { parentId: studentNoteId, body: 'yes - see the other note' },
      ],
    });
    expect(graded.status).toBe(200);
    const body = asRecord(graded.json);
    // The grade response has NO `awarded` key — it would describe the wrong person.
    expect(Object.keys(body)).toEqual(SUBMISSION_KEYS);
    expect(body.status).toBe('returned');
    expect(body.returnedAt).toEqual(expect.any(String));

    // max/track come from the rubric DEFINITION, never the caller; scores ordered by criterion name.
    expect(body.rubricScores).toEqual([
      {
        id: expect.stringMatching(/^[0-9a-f-]{36}$/),
        criterion: 'Correctness',
        points: 4, // Number, not the numeric(4,2) string pg returns internally
        max: 5,
        track: 'foundations',
        scoredBy: owner.id,
        createdAt: expect.any(String),
        updatedAt: expect.any(String),
      },
      {
        id: expect.stringMatching(/^[0-9a-f-]{36}$/),
        criterion: 'Style',
        points: 2,
        max: 3,
        track: null,
        scoredBy: owner.id,
        createdAt: expect.any(String),
        updatedAt: expect.any(String),
      },
    ]);

    // Student's annotation survives untouched; the teacher's top-level one and
    // the reply (anchor DERIVED from its parent) sit in anchor order.
    const notes = asRecords(body.annotations);
    expect(notes).toHaveLength(3);
    expect(notes[0]).toMatchObject({ startLine: 3, authorId: owner.id, parentId: null });
    expect(notes[1]).toMatchObject({ id: studentNoteId, authorId: student.user.id, parentId: null });
    const reply = notes.find((n) => n.parentId === studentNoteId)!;
    expect(reply).toMatchObject({
      blockIndex: 1,
      startLine: 4,
      endLine: 4,
      body: 'yes - see the other note',
      authorId: owner.id,
    });

    // Exactly ONE exercise_returned event — owned by the STUDENT, naming the grader.
    const events = await rowsOf(
      `select user_id, type, meta from activity_events where type = 'exercise_returned' and lesson_id = $1`,
      [course.lessons[0]!.id],
    );
    expect(events).toEqual([
      { user_id: student.user.id, type: 'exercise_returned', meta: { submissionId: body.id, gradedBy: owner.id } },
    ]);

    // Re-submitting a RETURNED submission is idempotent like any non-draft: 200, unchanged.
    const resubmitted = await student.client.post(`/api/v1/courses/${course.slug}/lessons/ex/submission/submit`);
    expect(asRecord(resubmitted.json).status).toBe('returned');

    // Re-grading: scores UPSERT in place (same ids), returned_at is NOT re-stamped,
    // annotations are INSERT-only (the student's note and the first reply survive),
    // and still exactly one exercise_returned event.
    const beforeReturnedAt = body.returnedAt;
    const scoreIds = asRecords(body.rubricScores).map((r) => r.id);
    const regrade = await teacher.post(gradePath(course, 'ex', student.user.id), {
      rubricScores: [
        { criterion: 'Correctness', points: 5 },
        { criterion: 'Style', points: 3 },
      ],
    });
    expect(regrade.status).toBe(200);
    const rebody = asRecord(regrade.json);
    expect(asRecords(rebody.rubricScores).map((r) => r.id)).toEqual(scoreIds);
    expect(asRecords(rebody.rubricScores)[0]!.points).toBe(5);
    expect(rebody.returnedAt).toBe(beforeReturnedAt);
    expect(asRecords(rebody.annotations)).toHaveLength(3); // nothing was deleted, nothing re-added
    expect((await rowsOf(`select id from activity_events where type = 'exercise_returned' and lesson_id = $1`, [course.lessons[0]!.id]))).toHaveLength(1);

    // The student sees the returned state on their own view — and can no longer edit.
    const ownView = await student.client.get(`/api/v1/courses/${course.slug}/lessons/ex/submission`);
    expect(asRecord(ownView.json).status).toBe('returned');
    expect(asRecord(ownView.json).rubricScores).toEqual(rebody.rubricScores);
    const edit = await student.client.put(`/api/v1/courses/${course.slug}/lessons/ex/submission`, { annotations: [] });
    expect(edit.status).toBe(409);
    expect(edit.json).toEqual({
      message: 'This submission has been graded and returned; it can no longer be edited.',
    });

    // Grading cannot reply to a reply — one level, refused rather than flattened.
    // (Every grade call on a rubric'd exercise must re-carry the FULL score set —
    // coverage is checked before annotation shape.)
    const fullScores = {
      rubricScores: [
        { criterion: 'Correctness', points: 5 },
        { criterion: 'Style', points: 3 },
      ],
    };
    const deep = await teacher.post(gradePath(course, 'ex', student.user.id), {
      ...fullScores,
      annotations: [{ parentId: reply.id, body: 'third level' }],
    });
    expect(deep.status).toBe(400);
    expect(deep.json).toEqual({ message: 'annotations[0]: cannot reply to a reply — threading is one level.' });

    // And an unknown parent uuid on this route says so, 400.
    const ghost = await teacher.post(gradePath(course, 'ex', student.user.id), {
      ...fullScores,
      annotations: [{ parentId: crypto.randomUUID(), body: 'nobody' }],
    });
    expect(ghost.status).toBe(400);
    expect(ghost.json).toEqual({
      message: 'annotations[0].parentId does not name an existing annotation on this submission.',
    });
  });
});

describe('GET /api/v1/grading/queue', () => {
  it('is a teacher-only floor scoped to owned courses, submitted-only, oldest first', async () => {
    const owner = await createUser(db, { roles: ['teacher'] });
    const course = await exerciseCourse(owner.id);
    const otherOwner = await createUser(db, { roles: ['teacher'] });
    const other = await exerciseCourse(otherOwner.id);

    // Anonymous, students and ADMINS have no cell: submission:queue:read is a
    // teacher role floor by design — the list is scoped to OWNED courses, so an
    // ownerless admin would only ever see an empty one.
    for (const client of [
      createClient(url()),
      await loggedInUser(db, url(), { roles: ['student'] }),
      await loggedInUser(db, url(), { roles: ['admin'] }),
    ]) {
      const res = await client.get('/api/v1/grading/queue');
      expect(res.status).toBe(403);
      expect(res.json).toEqual({ message: 'Forbidden' });
    }

    const teacher = await loginOf(owner);
    expect((await teacher.get('/api/v1/grading/queue')).json).toEqual([]); // own courses, nothing in yet

    const a = await signIn(['student'], course.id);
    const b = await signIn(['student'], course.id);
    await a.client.post(`/api/v1/courses/${course.slug}/lessons/ex/submission/submit`);
    await b.client.post(`/api/v1/courses/${course.slug}/lessons/ex/submission/submit`);

    // A draft — even on another teacher's course, visible to ITS owner only as
    // a non-draft — must never appear.
    const c = await signIn(['student'], other.id);
    await c.client.put(`/api/v1/courses/${other.slug}/lessons/ex/submission`, { annotations: [] });
    expect((await (await loginOf(otherOwner)).get('/api/v1/grading/queue')).json).toEqual([]);

    const queue = await teacher.get('/api/v1/grading/queue');
    expect(queue.status).toBe(200);
    const items = asRecords(queue.json);
    expect(items.map((i) => i.userId)).toEqual([a.user.id, b.user.id]); // oldest submitted first
    for (const item of items) {
      expect(Object.keys(item)).toEqual([
        'submissionId',
        'courseSlug',
        'courseTitle',
        'lessonSlug',
        'lessonTitle',
        'userId',
        'studentDisplayName',
        'studentHandle',
        'submittedAt',
      ]);
      expect(item.courseSlug).toBe(course.slug);
      expect(item.lessonSlug).toBe('ex');
      expect(item.studentDisplayName).toBeNull(); // createUser defaults display_name to null
    }

    // Grading one takes it out of the queue (status is no longer 'submitted').
    await teacher.post(gradePath(course, 'ex', a.user.id), {
      rubricScores: [
        { criterion: 'Correctness', points: 1 },
        { criterion: 'Style', points: 1 },
      ],
    });
    expect(asRecords((await teacher.get('/api/v1/grading/queue')).json).map((i) => i.userId)).toEqual([b.user.id]);

    // Archiving the lesson drops every entry for it — a queue row must always
    // resolve when clicked into.
    await db.query(`update lessons set archived_at = now() where id = $1`, [course.lessons[0]!.id]);
    expect((await teacher.get('/api/v1/grading/queue')).json).toEqual([]);
  });
});

describe('deleting the grader (migration 0018)', () => {
  it('survives its author: scores and feedback stay, attribution goes null', async () => {
    const owner = await createUser(db, { roles: ['teacher'] });
    const course = await exerciseCourse(owner.id);
    const teacherClient = await loginOf(owner);
    const student = await signIn(['student'], course.id);
    await student.client.post(`/api/v1/courses/${course.slug}/lessons/ex/submission/submit`);

    const graded = await teacherClient.post(gradePath(course, 'ex', student.user.id), {
      rubricScores: [
        { criterion: 'Correctness', points: 4 },
        { criterion: 'Style', points: 2 },
      ],
      annotations: [annotation(1, 3, 3, 'see the typo')],
    });
    expect(graded.status).toBe(200);

    // The teacher deletes their own account through the API.
    const deleted = await teacherClient.del('/api/v1/me/account', { confirmHandle: owner.handle });
    expect(deleted.status).toBe(204);
    expect(deleted.text).toBe('');

    // The feedback survives every step; only attribution becomes null —
    // annotations.author_id and rubric_scores.scored_by are on delete set null.
    const view = await student.client.get(`/api/v1/courses/${course.slug}/lessons/ex/submission`);
    expect(view.status).toBe(200);
    const body = asRecord(view.json);
    expect(body.status).toBe('returned'); // status untouched by the deletion cascade
    expect(asRecords(body.rubricScores).map((s) => [s.criterion, s.points, s.scoredBy])).toEqual([
      ['Correctness', 4, null],
      ['Style', 2, null],
    ]);
    const notes = asRecords(body.annotations);
    expect(notes).toHaveLength(1);
    expect(notes[0]).toMatchObject({ body: 'see the typo', authorId: null });

    // The student keeps their own returned event with a DANGLING gradedBy —
    // meta is jsonb, no FK, so migration 0018 could not and did not touch it.
    const events = await rowsOf(
      `select user_id, meta from activity_events where type = 'exercise_returned' and lesson_id = $1`,
      [course.lessons[0]!.id],
    );
    expect(events).toHaveLength(1);
    expect(events[0].user_id).toBe(student.user.id);
    expect(asRecord(events[0].meta).gradedBy).toBe(owner.id);

    // courses.owner_id is on delete set null too, so the orphaned course leaves
    // the teacher path entirely: OWN_COURSE has no owner to match. The admin's
    // ANY_COURSE cell is not about ownership — it survives its course losing
    // one, and §5 makes admins able to grade exactly such orphans.
    const newTeacher = await loggedInUser(db, url(), { roles: ['teacher'] });
    expect((await newTeacher.post(gradePath(course, 'ex', student.user.id), {})).status).toBe(403);
    const admin = await loggedInUser(db, url(), { roles: ['admin'] });
    const orphanView = await admin.get(`/api/v1/courses/${course.slug}/lessons/ex/submissions/${student.user.id}`);
    expect(orphanView.status).toBe(200);
    expect(asRecord(orphanView.json).status).toBe('returned');

    // The queue is scoped by owner_id as well — while a live teacher's own
    // submission still lands in their queue.
    const survivor = await createUser(db, { roles: ['teacher'] });
    const survivorCourse = await exerciseCourse(survivor.id);
    const s2 = await signIn(['student'], survivorCourse.id);
    await s2.client.post(`/api/v1/courses/${survivorCourse.slug}/lessons/ex/submission/submit`);
    expect(
      asRecords((await (await loginOf(survivor)).get('/api/v1/grading/queue')).json).map((i) => i.userId),
    ).toEqual([s2.user.id]);
  });
});
