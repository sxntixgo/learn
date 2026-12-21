import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient, setCookies, type ApiClient, type ApiResponse } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import { createCourse, createUser, login, type FixtureCourse } from './lib/fixtures.ts';
import { uniqueSuffix } from './lib/server.ts';

// ONE LONG USER STORY against the shared instance: a teacher arrives with an
// account and no budget; a course appears in the database as SQL, hidden, and
// gets published over HTTP; an admin funds an invite budget; the teacher's
// link turns a stranger into an enrolled learner; the learner reads, passes a
// quiz, drafts and submits an exercise; the teacher grades from the queue; the
// learner exports everything they are — then erases themselves through the
// API, which doubles as this file's cleanup. Each stage asserts the exact wire
// shape the NEXT stage consumes, so the narrative is also a cross-route
// contract: a Go port must carry every value forward unchanged. The stages run
// in order and share state on purpose — that ordering IS the test.

const url = () => inject('CONTRACT_API_URL');
const dbUrl = () => inject('CONTRACT_DB_URL');

let db: Pool;

beforeAll(() => {
  db = createDb(dbUrl());
});

// ---------------------------------------------------------------------------
// The lesson content, as literal block JSON — never parsed through the Go content pipeline.
// ---------------------------------------------------------------------------

/** Three questions, two on track `foundations`; correct choices at 0, 1, 2. */
const QUIZ_BLOCKS: unknown[] = [
  { type: 'prose', markdown: 'Answer the quiz below.', html: '<p>Answer the quiz below.</p>' },
  {
    type: 'quiz',
    pass: 0.5,
    questions: [
      {
        prompt: 'One?',
        track: 'foundations',
        choices: [{ text: 'a', correct: true }, { text: 'b' }],
      },
      {
        prompt: 'Two?',
        track: 'foundations',
        choices: [{ text: 'a' }, { text: 'b', correct: true }],
      },
      { prompt: 'Three?', choices: [{ text: 'a' }, { text: 'b' }, { text: 'c', correct: true }] },
    ],
  },
];

/** An exercise whose rubric drives the teacher's grade call. */
const EXERCISE_BLOCKS: unknown[] = [
  { type: 'prose', markdown: 'Fix the bug below.', html: '<p>Fix the bug below.</p>' },
  {
    type: 'code',
    language: 'go',
    source: ['package main', '', 'func main() {', '\tprintln("hi")', '}'].join('\n'),
  },
  {
    type: 'rubric',
    criteria: [
      { name: 'Correctness', max: 5, track: 'foundations' },
      { name: 'Style', max: 3 },
    ],
  },
];

/** The wire shape every submission route serializes; `awarded` only on submit. */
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

const rec = (value: unknown): Record<string, unknown> => value as Record<string, unknown>;
const recs = (value: unknown): Record<string, unknown>[] => value as Record<string, unknown>[];
const jsonOf = <T>(res: ApiResponse): T => res.json as T;

/** Log a fixture user in on a fresh cookie jar (throws rather than continues). */
async function signIn(user: { email: string; password: string }): Promise<ApiClient> {
  const client = createClient(url());
  const res = await login(client, user.email, user.password);
  if (res.status !== 200) throw new Error(`login failed with ${res.status}: ${res.text}`);
  return client;
}

// ---------------------------------------------------------------------------
// Story state, filled stage by stage. `null` ids mean "the story never got
// that far" so afterAll stays safe after a mid-story failure.
// ---------------------------------------------------------------------------

let teacherId: string | null = null;
let teacherClient: ApiClient;
let course: FixtureCourse;
let observerId: string | null = null;
let observerClient: ApiClient;
let adminId: string | null = null;
let inviteToken: string;
let learnerEmail: string;
let learnerHandle: string;
let learnerId: string | null = null;
let learnerClient: ApiClient;
const LEARNER_PASSWORD = 'transcript-learner-9x';
let submissionId: string;

// ---------------------------------------------------------------------------
// Cleanup. Every wipe tolerates "already gone". activity_events is append-only
// BY TRIGGER and its cascade is blocked by the same trigger, so erasing a user
// who generated events needs the transaction-local GUC on one dedicated
// connection — the escape hatch account.test.ts documents.
// ---------------------------------------------------------------------------

async function wipeUser(userId: string | null): Promise<void> {
  if (!userId) return;
  const client = await db.connect();
  try {
    await client.query('begin');
    await client.query(`select set_config('app.erasing_user', $1, true)`, [userId]);
    await client.query(
      `delete from invites
        where issued_by = $1
           or email = (select email from users where id = $1)`,
      [userId]
    );
    await client.query('delete from users where id = $1', [userId]); // cascades the rest
    await client.query('commit');
  } finally {
    await client.query('rollback').catch(() => undefined);
    client.release();
  }
}

async function dropCourse(): Promise<void> {
  if (!course) return;
  await db.query('delete from invites where course_id = $1', [course.id]);
  await db.query('delete from courses where id = $1', [course.id]); // cascades lessons & work
}

describe.sequential('a whole course, end to end', () => {
  afterAll(async () => {
    // Users first: their activity_events carry course_id, and the append-only
    // trigger would block the course cascade until they are gone.
    await wipeUser(learnerId);
    await wipeUser(observerId);
    await wipeUser(adminId);
    await wipeUser(teacherId);
    await dropCourse();
    await db.end();
  });

  it('the teacher arrives: an account, no courses to grade, nothing to invite with', async () => {
    const teacher = await createUser(db, { roles: ['teacher'] });
    teacherId = teacher.id;
    teacherClient = await signIn(teacher);

    const me = await teacherClient.get('/api/v1/me');
    expect(me.status).toBe(200);
    expect(rec(me.json).inviteBudget).toBe(0);
  });

  it('the course exists as SQL only — and hidden means undiscoverable', async () => {
    const teacherIdOrThrow = teacherId!;
    course = await createCourse(db, {
      ownerId: teacherIdOrThrow,
      lessons: [
        { slug: 'reading-room' }, // kind defaults to 'lesson'
        { slug: 'quiz', kind: 'quiz', blocks: QUIZ_BLOCKS },
        { slug: 'exercise', kind: 'exercise', blocks: EXERCISE_BLOCKS },
      ],
    });

    const observer = await createUser(db, { roles: ['student'] });
    observerId = observer.id;
    observerClient = await signIn(observer);

    // The observer cannot even tell the slug is taken: a hidden course answers
    // byte-identically to no course at all (a 403 would confirm existence).
    const view = await observerClient.get(`/api/v1/courses/${course.slug}`);
    expect(view.status).toBe(404);
    expect(view.json).toEqual({ message: `Course not found: ${course.slug}` });

    // Hidden is undiscoverable for writes too — the same 404 before any body.
    const patch = await observerClient.patch(`/api/v1/courses/${course.slug}`, {
      visibility: 'open',
    });
    expect(patch.status).toBe(404);
  });

  it('the teacher publishes, and the course becomes a place students can stand', async () => {
    const published = await teacherClient.patch(`/api/v1/courses/${course.slug}`, {
      visibility: 'open',
    });
    expect(published.status).toBe(200);
    expect(published.json).toEqual({ slug: course.slug, visibility: 'open', ownerId: teacherId });

    // Existence is public now — ownership still is not: the student who just
    // learned the slug exists cannot unpublish it.
    const denied = await observerClient.patch(`/api/v1/courses/${course.slug}`, {
      visibility: 'hidden',
    });
    expect(denied.status).toBe(403);
    expect(denied.json).toEqual({ message: 'Forbidden' });

    const detail = rec(await (await observerClient.get(`/api/v1/courses/${course.slug}`)).json);
    expect(detail.slug).toBe(course.slug);
    expect(detail.visibility).toBe('open');
    expect(detail.enrolled).toBe(false);

    // An open course enrolls itself: join, then leave. (The learner who
    // follows arrives by INVITE instead — both doors exist.)
    const joined = await observerClient.post(`/api/v1/courses/${course.slug}/enrolments`);
    expect(joined.status).toBe(200);
    expect(Object.keys(jsonOf<Record<string, unknown>>(joined))).toEqual([
      'enrolled',
      'enrolledAt',
    ]);
    expect(rec(joined.json).enrolled).toBe(true);

    const left = await observerClient.del(`/api/v1/courses/${course.slug}/enrolments`);
    expect(left.status).toBe(200);
    expect(left.json).toEqual({ enrolled: false }); // soft delete: status becomes 'withdrawn'
  });

  it('an account-creating invite costs budget the teacher does not have', async () => {
    learnerEmail = `transcript-${uniqueSuffix()}@example.invalid`;
    const refused = await teacherClient.post('/api/v1/invites', {
      kind: 'course',
      email: learnerEmail,
      courseSlug: course.slug,
    });
    expect(refused.status).toBe(403);
    expect(refused.json).toEqual({
      message:
        'Inviting someone who has no account yet spends a platform-invite budget, and yours is 0. Ask an admin for one.',
    });
  });

  it('an admin grants the budget — and cannot read the grading queue', async () => {
    const admin = await createUser(db, { roles: ['admin'] });
    adminId = admin.id;
    const adminClient = await signIn(admin);

    const grant = await adminClient.post(`/api/v1/admin/users/${teacherId}/invite-budget`, {
      budget: 2,
    });
    expect(grant.status).toBe(200);
    expect(Object.keys(jsonOf<Record<string, unknown>>(grant))).toEqual([
      'id',
      'email',
      'handle',
      'displayName',
      'roles',
      'inviteBudget',
      'createdAt',
    ]);
    expect(rec(grant.json)).toMatchObject({ id: teacherId, inviteBudget: 2 });

    // §5.1 gives the operator who FUNDS grading no cell for READING the queue
    // (asserted as-is; it reads like a matrix gap next to admin's course:read
    // — recorded in RESULT.md).
    const queue = await adminClient.get('/api/v1/grading/queue');
    expect(queue.status).toBe(403);
    expect(queue.json).toEqual({ message: 'Forbidden' });

    // The spendable number follows the grant.
    const me = await teacherClient.get('/api/v1/me');
    expect(rec(me.json).inviteBudget).toBe(2);
  });

  it('the teacher issues the link and spends one unit of it', async () => {
    const issued = await teacherClient.post('/api/v1/invites', {
      kind: 'course',
      email: learnerEmail,
      courseSlug: course.slug,
    });
    expect(issued.status).toBe(201);
    expect(Object.keys(jsonOf<Record<string, unknown>>(issued))).toEqual([
      'invite',
      'token',
      'acceptPath',
      'remainingBudget',
    ]);
    const created = jsonOf<{
      invite: Record<string, unknown>;
      token: string;
      acceptPath: string;
      remainingBudget: number;
    }>(issued);
    expect(created.invite.createsAccount).toBe(true); // the learner has no account yet
    expect(created.invite.budgetConsumed).toBe(true); // and a course invite spends it
    expect(created.acceptPath).toBe(`/invite/${created.token}`);
    expect(created.remainingBudget).toBe(1); // 2 granted, 1 spent at issue time
    inviteToken = created.token;
  });

  it('a stranger accepts the link and wakes up enrolled — but not logged in', async () => {
    const accept = await createClient(url()).post('/api/v1/invites/accept', {
      token: inviteToken,
      handle: ` tx-${uniqueSuffix()} `, // trimmed and lower-cased by the API
      password: LEARNER_PASSWORD,
      displayName: ' Transcript Learner ',
    });
    expect(accept.status).toBe(201);
    expect(Object.keys(jsonOf<Record<string, unknown>>(accept))).toEqual([
      'user',
      'courseSlug',
      'enrolled',
    ]);
    const body = jsonOf<{ user: Record<string, unknown>; courseSlug: string; enrolled: boolean }>(
      accept
    );
    expect(body.user.email).toBe(learnerEmail);
    expect(body.user.roles).toEqual(['student']); // nothing in an invite grants more (§5)
    expect(body.courseSlug).toBe(course.slug);
    expect(body.enrolled).toBe(true);
    learnerId = String(body.user.id);
    learnerHandle = String(body.user.handle);

    // Accepting is not logging in — the session cookie stays login's job.
    expect(setCookies(accept)).toEqual([]);

    learnerClient = await signIn({ email: learnerEmail, password: LEARNER_PASSWORD });
    const mine = await learnerClient.get('/api/v1/me/courses');
    expect(mine.status).toBe(200);
    const entry = recs(mine.json).find((row) => row.slug === course.slug)!;
    expect(Object.keys(entry)).toEqual([
      'slug',
      'title',
      'totalLessons',
      'completedLessons',
      'percent',
    ]);
    expect(entry.completedLessons).toBe(0);
  });

  it('the learner reads: in_progress first, then a completion that sticks', async () => {
    const opened = await learnerClient.post(
      `/api/v1/courses/${course.slug}/lessons/reading-room/progress`,
      {}
    );
    expect(opened.status).toBe(200);
    expect(Object.keys(jsonOf<Record<string, unknown>>(opened))).toEqual([
      'state',
      'lastPosition',
      'secondsSpent',
      'completedAt',
      'updatedAt',
      'awarded',
    ]);
    expect(rec(opened.json)).toMatchObject({ state: 'in_progress', completedAt: null });

    const done = rec(
      (
        await learnerClient.post(`/api/v1/courses/${course.slug}/lessons/reading-room/progress`, {
          state: 'complete',
        })
      ).json
    );
    expect(done.state).toBe('complete');
    expect(new Date(String(done.completedAt)).getTime()).not.toBeNaN();

    // The write shows up where the reader looks next: on the lesson itself…
    const lesson = rec(
      await (
        await learnerClient.get(`/api/v1/courses/${course.slug}/lessons/reading-room`)
      ).json
    );
    expect(lesson.progress).toEqual({ state: 'complete', lastPosition: null });

    // …and in the rollup every dashboard renders.
    const rollup = await learnerClient.get(`/api/v1/courses/${course.slug}/progress`);
    expect(rollup.status).toBe(200);
    expect(Object.keys(jsonOf<Record<string, unknown>>(rollup))).toEqual([
      'totalLessons',
      'completedLessons',
      'percent',
      'lessons',
    ]);
    expect(rec(rollup.json)).toMatchObject({ totalLessons: 3, completedLessons: 1 });
  });

  it('the learner aces the quiz in one attempt', async () => {
    const scored = await learnerClient.post(`/api/v1/courses/${course.slug}/lessons/quiz/quiz`, {
      answers: [
        { questionIndex: 0, choiceIndex: 0 },
        { questionIndex: 1, choiceIndex: 1 },
        { questionIndex: 2, choiceIndex: 2 },
      ],
    });
    expect(scored.status).toBe(200);
    const body = rec(scored.json);
    expect(Object.keys(body)).toEqual([
      'score',
      'passed',
      'pass',
      'results',
      'trackScores',
      'attempt',
      'awarded',
    ]);
    expect(body.score).toBeCloseTo(1, 10);
    expect(body.passed).toBe(true);
    for (const result of recs(body.results)) expect(result.correct).toBe(true);
    expect(body.trackScores).toEqual({ foundations: { correct: 2, total: 2 } });
    // Nothing is configured to be awarded in this database.
    expect(body.awarded).toEqual({ badges: [], degrees: [] });
  });

  it('the learner drafts an annotation, then submits the exercise', async () => {
    const draft = await learnerClient.put(
      `/api/v1/courses/${course.slug}/lessons/exercise/submission`,
      {
        annotations: [
          {
            blockIndex: 1,
            startLine: 3,
            endLine: 3,
            body: '  the println is the bug  ',
            track: 'foundations',
          },
        ],
      }
    );
    expect(draft.status).toBe(200);
    const draftBody = rec(draft.json);
    expect(Object.keys(draftBody)).toEqual(SUBMISSION_KEYS);
    expect(draftBody.status).toBe('draft');
    // Bodies are trimmed on the way in; the snapshot froze the lesson.
    expect(recs(draftBody.annotations)[0]).toMatchObject({
      body: 'the println is the bug',
      track: 'foundations',
    });
    submissionId = String(draftBody.id);

    const submitted = rec(
      (
        await learnerClient.post(
          `/api/v1/courses/${course.slug}/lessons/exercise/submission/submit`
        )
      ).json
    );
    // Submitting is the only submission write that can award — so `awarded` leads.
    expect(Object.keys(submitted)).toEqual(['awarded', ...SUBMISSION_KEYS]);
    expect(submitted.id).toBe(submissionId); // same row: the draft became submitted
    expect(submitted.status).toBe('submitted');
    expect(new Date(String(submitted.submittedAt)).getTime()).not.toBeNaN();
  });

  it('the teacher finds the submission in the queue', async () => {
    const queue = await teacherClient.get('/api/v1/grading/queue');
    expect(queue.status).toBe(200);
    const item = recs(queue.json).find((row) => row.courseSlug === course.slug)!;
    expect(item).toBeDefined();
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
    expect(item.submissionId).toBe(submissionId);
    expect(item.lessonSlug).toBe('exercise');
    expect(item.userId).toBe(learnerId);
    expect(item.studentHandle).toBe(learnerHandle);
  });

  it('the teacher grades, and the queue lets the learner go', async () => {
    const graded = await teacherClient.post(
      `/api/v1/courses/${course.slug}/lessons/exercise/submissions/${learnerId}/grade`,
      {
        rubricScores: [
          { criterion: 'Correctness', points: 5 },
          { criterion: 'Style', points: 2 },
        ],
      }
    );
    expect(graded.status).toBe(200);
    const body = rec(graded.json);
    // A grade response has no `awarded` key — it would describe the wrong person.
    expect(Object.keys(body)).toEqual(SUBMISSION_KEYS);
    expect(body.id).toBe(submissionId);
    expect(body.status).toBe('returned');

    // max and track come from the rubric DEFINITION, never from the caller.
    const scores = recs(body.rubricScores);
    expect(scores.map((s) => [s.criterion, s.points, s.max])).toEqual([
      ['Correctness', 5, 5],
      ['Style', 2, 3],
    ]);
    for (const score of scores) expect(score.scoredBy).toBe(teacherId);

    // The learner sees their own returned work…
    const view = rec(
      await (
        await learnerClient.get(`/api/v1/courses/${course.slug}/lessons/exercise/submission`)
      ).json
    );
    expect(view.status).toBe('returned');

    // …and the teacher's queue dropped exactly that entry.
    const after = await teacherClient.get('/api/v1/grading/queue');
    expect(recs(after.json).some((row) => row.submissionId === submissionId)).toBe(false);
  });

  it('the learner exports everything they are', async () => {
    const res = await learnerClient.get('/api/v1/me/export');
    expect(res.status).toBe(200);
    expect(res.headers.get('content-disposition')).toBe(
      'attachment; filename="learn-app-export.json"'
    );

    const body = rec(res.json);
    expect(Object.keys(body)).toEqual([
      'exportedAt',
      'profile',
      'enrolments',
      'progress',
      'quizAttempts',
      'submissions',
      'badges',
      'degrees',
      'activity',
    ]);
    // The export speaks SQL column names — snake_case, straight from the row.
    expect(rec(body.profile)).toMatchObject({ handle: learnerHandle, email: learnerEmail });
    // (enrolled_at is the one value here no stage could have predicted.)
    expect(recs(body.enrolments)).toMatchObject([{ course_slug: course.slug, status: 'active' }]);
    expect(recs(body.quizAttempts)).toHaveLength(1);
    const exported = recs(body.submissions).find((row) => row.id === submissionId)!;
    expect(exported.status).toBe('returned');

    // The story's trail: reading completed, exercise submitted and returned.
    expect(recs(body.activity).map((event) => event.type)).toEqual(
      expect.arrayContaining(['lesson_completed', 'exercise_submitted', 'exercise_returned'])
    );
  });

  it('and then asks to be forgotten — the story ends where its data ends', async () => {
    // Destructive actions need the handle typed back; anything else changes nothing.
    const refused = await learnerClient.del('/api/v1/me/account', {
      confirmHandle: 'not-my-handle',
    });
    expect(refused.status).toBe(400);
    expect(refused.json).toEqual({ message: 'confirmHandle must match your own handle' });

    const erased = await learnerClient.del('/api/v1/me/account', { confirmHandle: learnerHandle });
    expect(erased.status).toBe(204);
    expect(erased.text).toBe('');

    // The account is gone on every front the story touched.
    expect((await db.query('select 1 from users where id = $1', [learnerId])).rows).toEqual([]);
    const deadLogin = await createClient(url()).post('/api/v1/auth/login', {
      email: learnerEmail,
      password: LEARNER_PASSWORD,
    });
    expect(deadLogin.status).toBe(401);
    expect(deadLogin.json).toEqual({ message: 'Invalid email or password.' });

    // The cookie the erasure revoked no longer opens the export. (The graded
    // submission itself survives with an anonymized author — migration 0018;
    // submissions.test.ts pins that half.)
    const deadExport = await learnerClient.get('/api/v1/me/export');
    expect(deadExport.status).toBe(403);

    learnerId = null; // the API already erased this user — afterAll must not retry
  });
});
