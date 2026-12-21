import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import { createCourse, createUser, enrolUser, login, loggedInUser, type FixtureCourse, type FixtureLessonOptions, type FixtureUser } from './lib/fixtures.ts';

// Quiz scoring contracts (design §9.1). The load-bearing lines a Go port has
// to reproduce:
//   - order of checks: course 404 -> lesson 404 -> policy 403 -> wrong kind
//     409 -> missing quiz block 422 -> body 400. A malformed body on the wrong
//     KIND is a 409, not a 400;
//   - `results` always has one entry per QUESTION (an unanswered question is
//     `choiceIndex: null`, never an absent row), and answers whose
//     questionIndex is out of range are silently dropped;
//   - every attempt writes a quiz_attempts row — including rejected-by-score
//     ones — while lesson_progress completion and the `quiz_passed` event fire
//     only on the transition INTO complete;
//   - quiz_attempts.score is numeric(4,3): the response carries full precision
//     (1/3), the stored row does not (0.333).

const url = () => inject('CONTRACT_API_URL');

let db: Pool;
beforeAll(() => {
  db = createDb(inject('CONTRACT_DB_URL'));
});
afterAll(async () => {
  await db.end();
});

/**
 * The quiz these tests score against, written as literal block JSON (never
 * built through api-go/internal/content/parse.go): three questions, two on track
 * `foundations`, one untracked; correct choices at indices 0, 1 and 2.
 */
const QUIZ_BLOCKS = [
  { type: 'prose', markdown: 'Answer the quiz below.', html: '<p>Answer the quiz below.</p>' },
  {
    type: 'quiz',
    pass: 0.5,
    questions: [
      { prompt: 'One?', track: 'foundations', choices: [{ text: 'a', correct: true }, { text: 'b' }] },
      { prompt: 'Two?', track: 'foundations', choices: [{ text: 'a' }, { text: 'b', correct: true }] },
      { prompt: 'Three?', choices: [{ text: 'a' }, { text: 'b' }, { text: 'c', correct: true }] },
    ],
  },
];

/** Log an existing fixture user in with a fresh cookie jar. */
async function loginOf(user: FixtureUser) {
  const client = createClient(url());
  const res = await login(client, user.email, user.password);
  if (res.status !== 200) throw new Error(`loginOf failed with ${res.status}: ${res.text}`);
  return client;
}

/** A course holding one lesson of each kind plus a quiz with no quiz block. */
async function quizCourse(overrides: Partial<FixtureLessonOptions> = {}): Promise<FixtureCourse> {
  return createCourse(db, {
    visibility: 'open',
    lessons: [
      { slug: 'q', kind: 'quiz', blocks: QUIZ_BLOCKS, track: { key: 'foundations' }, ...overrides },
      { slug: 'reading', kind: 'lesson' },
      { slug: 'exercise', kind: 'exercise' },
      // kind = quiz with no quiz block: the defensive 422.
      { slug: 'empty-quiz', kind: 'quiz', blocks: [{ type: 'prose', markdown: 'Nothing to answer.', html: '<p>Nothing.</p>' }] },
    ],
  });
}

const attemptRows = (userId: string, lessonId: string) =>
  db.query(
    `select score, passed, answers, track_scores
       from quiz_attempts where user_id = $1 and lesson_id = $2 order by created_at, id`,
    [userId, lessonId],
  );

const eventsFor = (userId: string, lessonId: string) =>
  db.query(`select type, meta from activity_events where user_id = $1 and lesson_id = $2 order by occurred_at`, [
    userId,
    lessonId,
  ]);

async function progressState(userId: string, lessonId: string): Promise<string | undefined> {
  const res = await db.query(`select state from lesson_progress where user_id = $1 and lesson_id = $2`, [userId, lessonId]);
  return res.rows[0]?.state as string | undefined;
}

/** The id of the single student who has attempted a lesson. */
async function onlyAttempter(lessonId: string): Promise<string> {
  const res = await db.query(`select distinct user_id from quiz_attempts where lesson_id = $1`, [lessonId]);
  expect(res.rows).toHaveLength(1);
  return res.rows[0].user_id as string;
}

describe('POST /api/v1/courses/:courseSlug/lessons/:lessonSlug/quiz', () => {
  it('orders lookups, policy and kind checks before body validation', async () => {
    const course = await quizCourse();
    const student = await loggedInUser(db, url(), { roles: ['student'] });

    // Unknown course first, then unknown lesson. Archived lessons are as
    // invisible here as on the GET lesson route.
    const noCourse = await student.post('/api/v1/courses/no-such/lessons/q/quiz', { answers: [] });
    expect(noCourse.status).toBe(404);
    expect(noCourse.json).toEqual({ message: 'Course not found: no-such' });

    const archived = await createCourse(db, { visibility: 'open', lessons: [{ slug: 'q', kind: 'quiz', blocks: QUIZ_BLOCKS, archived: true }] });
    for (const [slug, target] of [['nope', course], ['q', archived]] as [string, FixtureCourse][]) {
      const res = await student.post(`/api/v1/courses/${target.slug}/lessons/${slug}/quiz`, { answers: [] });
      expect(res.status).toBe(404);
      expect(res.json).toEqual({ message: `Lesson not found: ${slug}` });
    }

    // Policy after the lookups: anonymous on a real open quiz lesson 403s.
    const anon = await createClient(url()).post(`/api/v1/courses/${course.slug}/lessons/q/quiz`, { answers: [] });
    expect(anon.status).toBe(403);
    expect(anon.json).toEqual({ message: 'Forbidden' });

    // lesson:quiz:submit is a student SELF cell — operators have none, not
    // even on their own accounts.
    for (const roles of [['teacher'], ['admin']]) {
      const actor = await loggedInUser(db, url(), { roles });
      const res = await actor.post(`/api/v1/courses/${course.slug}/lessons/q/quiz`, { answers: [] });
      expect(res.status).toBe(403);
      expect(res.json).toEqual({ message: 'Forbidden' });
    }

    // Wrong kind is 409 and names the actual kind; a quiz-kind lesson with no
    // quiz block is the defensive 422. Both are decided BEFORE the body is
    // looked at, so garbage answers still produce them.
    const wrongKind = await student.post(`/api/v1/courses/${course.slug}/lessons/reading/quiz`, { answers: 'nope' });
    expect(wrongKind.status).toBe(409);
    expect(wrongKind.json).toEqual({
      message: 'Only lessons of kind "quiz" can be scored through this endpoint; this lesson is kind "lesson".',
    });

    const exercise = await student.post(`/api/v1/courses/${course.slug}/lessons/exercise/quiz`, { answers: [] });
    expect(exercise.status).toBe(409);
    expect(exercise.json).toEqual({
      message: 'Only lessons of kind "quiz" can be scored through this endpoint; this lesson is kind "exercise".',
    });

    const noBlock = await student.post(`/api/v1/courses/${course.slug}/lessons/empty-quiz/quiz`, { answers: [{}] });
    expect(noBlock.status).toBe(422);
    expect(noBlock.json).toEqual({ message: `Lesson "empty-quiz" has no quiz block to score against.` });

    // Only now does the body get checked.
    const badBody = await student.post(`/api/v1/courses/${course.slug}/lessons/q/quiz`, { answers: [{}] });
    expect(badBody.status).toBe(400);
    expect(badBody.json).toEqual({ message: 'answers must be an array of { questionIndex: number, choiceIndex: number }.' });

    // Nothing was attempted anywhere by all of the above — not even a row for
    // the student who made every call.
    const attempts = await db.query(`select count(*)::int as n from quiz_attempts where lesson_id = any($1::uuid[])`, [
      course.lessons.map((l) => l.id),
    ]);
    expect(attempts.rows[0].n).toBe(0);
  });

  it('scores a partial attempt with the exact response shape, and no completion', async () => {
    const course = await quizCourse();
    const client = await loggedInUser(db, url(), { roles: ['student'] });

    const res = await client.post(`/api/v1/courses/${course.slug}/lessons/q/quiz`, {
      answers: [
        { questionIndex: 0, choiceIndex: 0 }, // right
        { questionIndex: 1, choiceIndex: 0 }, // wrong (the answer is 1)
      ],
    });
    expect(res.status).toBe(200);

    const body = res.json as Record<string, unknown>;
    expect(Object.keys(body)).toEqual(['score', 'passed', 'pass', 'results', 'trackScores', 'attempt', 'awarded']);
    expect(body.score).toBeCloseTo(1 / 3, 10); // full precision in the response
    expect(body.passed).toBe(false);
    expect(body.pass).toBe(0.5);
    expect(body.results).toEqual([
      { questionIndex: 0, track: 'foundations', choiceIndex: 0, correctChoiceIndex: 0, correct: true },
      { questionIndex: 1, track: 'foundations', choiceIndex: 0, correctChoiceIndex: 1, correct: false },
      // Unanswered questions are present with a null choice, never absent.
      { questionIndex: 2, track: null, choiceIndex: null, correctChoiceIndex: 2, correct: false },
    ]);
    expect(body.trackScores).toEqual({ foundations: { correct: 1, total: 2 } }); // untracked excluded
    const attempt = body.attempt as Record<string, unknown>;
    expect(attempt.id).toMatch(/^[0-9a-f-]{36}$/);
    expect(new Date(String(attempt.createdAt)).getTime()).not.toBeNaN();
    expect(body.awarded).toEqual({ badges: [], degrees: [] });

    const userId = await onlyAttempter(course.lessons[0]!.id);
    const rows = (await attemptRows(userId, course.lessons[0]!.id)).rows;
    expect(rows).toHaveLength(1);
    // numeric(4,3): the row keeps three decimals where the response kept all of them.
    expect(rows[0].score).toBe('0.333');
    expect(rows[0].passed).toBe(false);
    // What is STORED is the scored result set, not the caller's answers: no
    // request ever sent `correctChoiceIndex`, and yet it is in the row.
    expect(rows[0].answers).toEqual(body.results);
    expect(rows[0].track_scores).toEqual({ foundations: { correct: 1, total: 2 } });

    // A failed attempt completes nothing and emits nothing.
    expect(await progressState(userId, course.lessons[0]!.id)).toBeUndefined();
    expect((await eventsFor(userId, course.lessons[0]!.id)).rows).toEqual([]);
  });

  it('records completion once across retakes', async () => {
    const course = await quizCourse();
    const client = await loggedInUser(db, url(), { roles: ['student'] });
    const lessonId = course.lessons[0]!.id;
    const post = (answers: unknown[]) => client.post(`/api/v1/courses/${course.slug}/lessons/q/quiz`, { answers });

    // Fail first: no attempt-side effects at all (previous test), so the
    // counts below start from one row and zero events.
    await post([{ questionIndex: 0, choiceIndex: 1 }]);

    const pass = await post([
      { questionIndex: 0, choiceIndex: 0 },
      { questionIndex: 1, choiceIndex: 1 },
      { questionIndex: 2, choiceIndex: 2 },
    ]);
    expect(pass.status).toBe(200);
    expect((pass.json as Record<string, unknown>).passed).toBe(true);

    const userId = await onlyAttempter(lessonId);
    expect(await progressState(userId, lessonId)).toBe('complete');

    let events = (await eventsFor(userId, lessonId)).rows;
    expect(events).toHaveLength(1); // the transition INTO complete
    expect(events[0].type).toBe('quiz_passed');
    expect(events[0].meta).toEqual({ score: 1, trackScores: { foundations: { correct: 2, total: 2 } } });

    const completedAt = await db.query(`select completed_at from lesson_progress where user_id = $1 and lesson_id = $2`, [
      userId,
      lessonId,
    ]);

    // Retaking is always allowed and always appends an attempt row; passing
    // again changes neither the completion timestamp nor the event count.
    const retake = await post([
      { questionIndex: 0, choiceIndex: 1 }, // one wrong: score 2/3, still >= pass 0.5
      { questionIndex: 1, choiceIndex: 1 },
      { questionIndex: 2, choiceIndex: 2 },
    ]);
    expect((retake.json as Record<string, unknown>).passed).toBe(true);

    const attempts = (await attemptRows(userId, lessonId)).rows;
    expect(attempts).toHaveLength(3); // failed, passed, passed-again
    expect(attempts[1].score).toBe('1.000');
    expect(attempts[2].score).toBe('0.667');

    events = (await eventsFor(userId, lessonId)).rows;
    expect(events).toHaveLength(1); // still exactly one quiz_passed, ever
    const afterRetake = await db.query(`select completed_at from lesson_progress where user_id = $1 and lesson_id = $2`, [
      userId,
      lessonId,
    ]);
    expect(afterRetake.rows[0].completed_at).toEqual(completedAt.rows[0].completed_at);
  });

  it('accepts out-of-range and duplicated answers; rejects non-integer indices', async () => {
    const course = await quizCourse();
    const client = await loggedInUser(db, url(), { roles: ['student'] });
    const lessonId = course.lessons[0]!.id;

    // questionIndex 9 / -1 match no question and are dropped without a word;
    // the attempt is still written (append-only history).
    const ignored = await client.post(`/api/v1/courses/${course.slug}/lessons/q/quiz`, {
      answers: [
        { questionIndex: 9, choiceIndex: 0 },
        { questionIndex: -1, choiceIndex: 2 },
      ],
    });
    expect(ignored.status).toBe(200);
    const ignoredBody = ignored.json as Record<string, unknown>;
    expect(ignoredBody.score).toBe(0);
    expect(ignoredBody.passed).toBe(false);
    expect((ignoredBody.results as unknown[]).map((r) => (r as { choiceIndex: number | null }).choiceIndex)).toEqual([
      null,
      null,
      null,
    ]);

    // Two answers for one question: a Map keyed by questionIndex means the LAST wins.
    const duplicated = await client.post(`/api/v1/courses/${course.slug}/lessons/q/quiz`, {
      answers: [
        { questionIndex: 0, choiceIndex: 1 }, // wrong
        { questionIndex: 0, choiceIndex: 0 }, // right — this one counts
      ],
    });
    const dupResults = (duplicated.json as Record<string, unknown>).results as Array<{ correct: boolean }>;
    expect(dupResults[0]!.correct).toBe(true);

    for (const answers of [
      undefined,
      'nope',
      {},
      [{ questionIndex: '0', choiceIndex: 0 }], // stringified index
      [{ questionIndex: 0.5, choiceIndex: 0 }], // fractional index
      [{ questionIndex: 0 }], // missing choiceIndex
      [null],
    ] as unknown[]) {
      const res = await client.post(`/api/v1/courses/${course.slug}/lessons/q/quiz`, { answers });
      expect(res.status).toBe(400);
      expect(res.json).toEqual({ message: 'answers must be an array of { questionIndex: number, choiceIndex: number }.' });
    }

    // An empty answers array is valid — a quiz submitted blank scores 0.
    const blank = await client.post(`/api/v1/courses/${course.slug}/lessons/q/quiz`, { answers: [] });
    expect(blank.status).toBe(200);
    expect((blank.json as Record<string, unknown>).score).toBe(0);

    // Only the four accepted calls wrote rows.
    const userId = await onlyAttempter(lessonId);
    expect((await attemptRows(userId, lessonId)).rows).toHaveLength(3);
  });

  it('scores an empty quiz as 0 and passes it at a threshold of 0', async () => {
    // Boundary a port must not "fix": score is 0 when there are no questions,
    // and `passed` is `score >= pass`, so an empty quiz with pass: 0 completes.
    const course = await createCourse(db, {
      visibility: 'open',
      lessons: [{ slug: 'zero', kind: 'quiz', blocks: [{ type: 'quiz', pass: 0, questions: [] }] }],
    });
    const client = await loggedInUser(db, url(), { roles: ['student'] });

    const res = await client.post(`/api/v1/courses/${course.slug}/lessons/zero/quiz`, { answers: [] });
    expect(res.status).toBe(200);
    const body = res.json as Record<string, unknown>;
    expect(body.score).toBe(0);
    expect(body.passed).toBe(true);
    expect(body.results).toEqual([]);
    expect(body.trackScores).toEqual({});

    const userId = await onlyAttempter(course.lessons[0]!.id);
    expect(await progressState(userId, course.lessons[0]!.id)).toBe('complete');
  });

  it('ignores course visibility and enrolment: any student may attempt', async () => {
    // The route checks only the SELF-student cell (can.ts's `lesson:quiz:submit`) —
    // never enrollment, never visibility. Asserted as-is, not as an aspiration;
    // see RESULT.md.
    const course = await quizCourse();
    await db.query(`update courses set visibility = 'restricted' where id = $1`, [course.id]);

    const member = await createUser(db, { roles: ['student'] });
    await enrolUser(db, member.id, course.id);

    for (const client of [await loggedInUser(db, url(), { roles: ['student'] }), await loginOf(member)]) {
      const res = await client.post(`/api/v1/courses/${course.slug}/lessons/q/quiz`, { answers: [] });
      expect(res.status).toBe(200);
    }
  });
});
