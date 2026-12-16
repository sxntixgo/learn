import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient, type ApiClient } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import {
  addActivity,
  awardBadge,
  awardDegree,
  createBadge,
  createCourse,
  createDegree,
  createUser,
  enrolUser,
  removeBadges,
  removeDegrees,
  setLessonProgress,
} from './lib/fixtures.ts';
import { startApiServer, type ApiHandle } from './lib/server.ts';

// The five /me data endpoints: courses, activity feed, heatmap, badges and
// degrees. None is rate-limited, so they all run against the shared instance.
// What gets pinned here is what the web dashboard reads verbatim: key sets and
// order, clamping rules for query parameters, rounding, streak arithmetic on
// UTC day buckets and earned-first ordering.

const dbUrl = () => inject('CONTRACT_DB_URL');

let api: ApiHandle;
let url: string;
let db: Pool;

beforeAll(async () => {
  api = await startApiServer({ databaseUrl: dbUrl() });
  url = api.baseUrl;
  db = createDb(dbUrl());
});

afterAll(async () => {
  await db.end();
  await api.stop();
});

async function login(email: string, password: string): Promise<ApiClient> {
  const client = createClient(url);
  const res = await client.post('/api/v1/auth/login', { email, password });
  if (res.status !== 200) throw new Error(`login failed: ${res.status} ${JSON.stringify(res.json)}`);
  return client;
}

async function wipeUser(userId: string): Promise<void> {
  // activity_events is append-only BY TRIGGER, and its user_id FK cascade is
  // blocked by that same trigger (migration 0017's bug write-up). The only
  // sanctioned erasure is the transaction-local GUC it introduces — used here
  // on one dedicated connection, because `set local` dies with the tx.
  const client = await db.connect();
  try {
    await client.query('begin');
    await client.query(`select set_config('app.erasing_user', $1, true)`, [userId]);
    await client.query('delete from users where id = $1', [userId]); // cascades the rest
    await client.query('commit');
  } finally {
    await client.query('rollback').catch(() => undefined);
    client.release();
  }
}

type Body = Record<string, unknown>;

// ---------------------------------------------------------------------------
describe('GET /api/v1/me/courses', () => {
  it('refuses the anonymous caller at the policy layer', async () => {
    const res = await createClient(url).get('/api/v1/me/courses');
    expect(res.status).toBe(403); // not 401 — can() refuses, and always with a JSON body
    expect(res.json).toEqual({ message: 'Forbidden' });
  });

  it('is an empty array for a user with no enrolments', async () => {
    const fresh = await createUser(db);
    const client = await login(fresh.email, fresh.password);
    const res = await client.get('/api/v1/me/courses');
    expect(res.status).toBe(200);
    expect(res.json).toEqual([]); // an array, not {courses: []}
    await wipeUser(fresh.id);
  });

  it('reports active enrolments as percent-complete rows ordered by title', async () => {
    const user = await createUser(db);
    const client = await login(user.email, user.password);

    // Unique title prefix → ordering can be asserted absolutely, and nothing
    // another test file seeded can leak in.
    const stamp = Date.now();
    const alpha = await createCourse(db, {
      title: `Zz MeData ${stamp} Alpha`,
      lessons: [{ slug: 'a1' }, { slug: 'a2' }, { slug: 'a3' }],
    });
    const gamma = await createCourse(db, { title: `Zz MeData ${stamp} Gamma`, lessons: [{ slug: 'g1' }] });
    const withdrawn = await createCourse(db, { title: `Zz MeData ${stamp} Withdrawn` });

    await enrolUser(db, user.id, alpha.id);
    await enrolUser(db, user.id, gamma.id);
    await enrolUser(db, user.id, withdrawn.id);
    // Direct SQL is the only way to get there — and exactly what the route's
    // e.status = 'active' filter drops.
    await db.query(`update enrollments set status = 'withdrawn' where user_id = $1 and course_id = $2`, [
      user.id,
      withdrawn.id,
    ]);

    await setLessonProgress(db, user.id, alpha.lessons[0]!.id);
    await setLessonProgress(db, user.id, alpha.lessons[1]!.id); // 2 of 3 — deliberately not the last one
    await setLessonProgress(db, user.id, gamma.lessons[0]!.id);

    const res = await client.get('/api/v1/me/courses');
    expect(res.status).toBe(200);
    const rows = res.json as Body[];

    expect(rows.map((r) => r.title)).toEqual([`Zz MeData ${stamp} Alpha`, `Zz MeData ${stamp} Gamma`]);

    expect(Object.keys(rows[0]!)).toEqual(['slug', 'title', 'totalLessons', 'completedLessons', 'percent']);
    // 2/3 → Math.round → 67. Not floor (66), not a float.
    expect(rows[0]).toMatchObject({ slug: alpha.slug, totalLessons: 3, completedLessons: 2, percent: 67 });
    expect(rows[1]).toMatchObject({ slug: gamma.slug, totalLessons: 1, completedLessons: 1, percent: 100 });

    await db.query('delete from courses where id = any($1::uuid[])', [[alpha.id, gamma.id, withdrawn.id]]);
    await wipeUser(user.id);
  });
});

// ---------------------------------------------------------------------------
describe('GET /api/v1/me/activity', () => {
  it('refuses the anonymous caller', async () => {
    const res = await createClient(url).get('/api/v1/me/activity');
    expect(res.status).toBe(403);
    expect(res.json).toEqual({ message: 'Forbidden' });
  });

  it('returns entries newest-first with course and lesson resolved or null', async () => {
    const user = await createUser(db);
    const client = await login(user.email, user.password);
    const course = await createCourse(db, { title: `Zz MeData Feed ${Date.now()}`, lessons: [{ slug: 'l1' }] });

    // Three reference shapes: lesson+course, course only, and dangling both.
    await addActivity(db, user.id, { type: 'lesson_completed', courseId: course.id, lessonId: course.lessons[0]!.id });
    await addActivity(db, user.id, { type: 'quiz_passed', courseId: course.id });

    const res = await client.get('/api/v1/me/activity');
    expect(res.status).toBe(200);
    const entries = res.json as Body[];
    expect(entries.length).toBeGreaterThanOrEqual(2);
    expect(Object.keys(entries[0]!)).toEqual(['type', 'occurredAt', 'course', 'lesson']);

    // Newest first: occurredAt is monotonically non-increasing.
    const times = entries.map((e) => Date.parse(e.occurredAt as string));
    expect([...times].sort((a, b) => b - a)).toEqual(times);

    const withLesson = entries.find((e) => e.type === 'lesson_completed')!;
    expect(withLesson.course).toMatchObject({ slug: course.slug });
    expect(Object.keys(withLesson.course as Body)).toEqual(['slug', 'title']);
    expect(withLesson.lesson).toMatchObject({ slug: 'l1' });

    // A row with no references at all still renders — both keys present, null.
    await addActivity(db, user.id, { type: 'lesson_completed' });
    const dangling = (await client.get('/api/v1/me/activity')).json as Body[];
    const free = dangling.find((e) => e.course === null)!;
    expect(free).toBeDefined();
    expect(Object.keys(free)).toEqual(['type', 'occurredAt', 'course', 'lesson']);

    // The user goes first: their dangling activity rows hold the only FKs
    // into this course, and they leave only via the users cascade.
    await wipeUser(user.id);
    await db.query('delete from courses where id = $1', [course.id]);
  });

  it('clamps the limit parameter instead of refusing it', async () => {
    const user = await createUser(db);
    const client = await login(user.email, user.password);

    // One statement, 105 rows — a generate_series bulk beats round trips.
    await db.query(`insert into activity_events (user_id, type) select $1, 'course_enrolled' from generate_series(1, 105)`, [
      user.id,
    ]);

    const count = async (query: string) => {
      const res = await client.get(`/api/v1/me/activity${query}`);
      expect(res.status).toBe(200); // clamping means no query value is ever a 400
      return (res.json as Body[]).length;
    };

    expect(await count('')).toBe(20); // the default
    expect(await count('?limit=abc')).toBe(20); // NaN → default, NOT an error
    expect(await count('?limit=0')).toBe(1); // clamped up to the minimum
    expect(await count('?limit=-3')).toBe(1);
    expect(await count('?limit=9999')).toBe(100); // clamped down; 105 rows exist

    await wipeUser(user.id);
  });
});

// ---------------------------------------------------------------------------
describe('GET /api/v1/me/heatmap', () => {
  it('refuses the anonymous caller', async () => {
    const res = await createClient(url).get('/api/v1/me/heatmap');
    expect(res.status).toBe(403);
    expect(res.json).toEqual({ message: 'Forbidden' });
  });

  it('defaults to UTC and counts seeded events into exact day buckets', async () => {
    const user = await createUser(db);
    const client = await login(user.email, user.password);

    // Noon UTC lands on the same calendar day for every viewer offset in ±12h.
    const now = new Date();
    const noonUtcToday = Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate(), 12);
    const dayKey = (back: number) => new Date(noonUtcToday - back * 86_400_000).toISOString().slice(0, 10);

    await addActivity(db, user.id, { type: 'lesson_completed', occurredAt: new Date(noonUtcToday) });
    await addActivity(db, user.id, { type: 'lesson_completed', occurredAt: new Date(noonUtcToday - 1000) }); // same day
    await addActivity(db, user.id, { type: 'quiz_passed', occurredAt: new Date(noonUtcToday - 86_400_000) });
    await addActivity(db, user.id, { type: 'badge_awarded', occurredAt: new Date(noonUtcToday - 2 * 86_400_000) });

    const res = await client.get('/api/v1/me/heatmap');
    expect(res.status).toBe(200);
    const body = res.json as Body;
    expect(Object.keys(body)).toEqual(['timezone', 'timezoneSource', 'days', 'maxCount', 'currentStreak', 'longestStreak']);

    // No stored preference on a fresh account → the fallback zone, tagged.
    expect(body.timezone).toBe('UTC');
    expect(body.timezoneSource).toBe('default');

    const days = body.days as Body[];
    expect(days).toHaveLength(53 * 7); // full year of weeks by default
    expect(Object.keys(days[0]!)).toEqual(['date', 'count']);

    const byDate = new Map(days.map((d) => [d.date, d.count]));
    expect(byDate.get(dayKey(0))).toBe(2);
    expect(byDate.get(dayKey(1))).toBe(1);
    expect(byDate.get(dayKey(2))).toBe(1);

    // maxCount is the busiest bucket — the web grid scales its greens by it.
    expect(body.maxCount).toBe(2);

    // Today counts → streak is exactly 3: days -1 and -4 are empty, so it
    // cannot run further either way.
    expect(body.currentStreak).toBe(3);
    expect(body.longestStreak).toBe(3); // the seeded run IS the longest one

    await wipeUser(user.id);
  });

  it('clamps weeks and keeps the window ending today', async () => {
    const user = await createUser(db);
    const client = await login(user.email, user.password);

    const shape = async (query: string) => {
      const res = await client.get(`/api/v1/me/heatmap${query}`);
      expect(res.status).toBe(200);
      return res.json as Body;
    };

    expect((await shape('?weeks=2')).days).toHaveLength(14);
    expect((await shape('?weeks=0')).days).toHaveLength(7); // clamped up to 1 week
    expect((await shape('?weeks=999')).days).toHaveLength(53 * 7); // clamped down to 53
    expect((await shape('?weeks=abc')).days).toHaveLength(53 * 7); // NaN → default

    const today = new Date().toISOString().slice(0, 10);
    for (const query of ['', '?weeks=2', '?weeks=999']) {
      const days = (await shape(query)).days as Body[];
      expect(days[days.length - 1]!.date).toBe(today); // window ends at UTC today
      expect(new Set(days.map((d) => d.date)).size).toBe(days.length); // no duplicate buckets
    }

    await wipeUser(user.id);
  });
});

// ---------------------------------------------------------------------------
describe('GET /api/v1/me/badges', () => {
  it('refuses the anonymous caller', async () => {
    const res = await createClient(url).get('/api/v1/me/badges');
    expect(res.status).toBe(403);
    expect(res.json).toEqual({ message: 'Forbidden' });
  });

  it('lists earned first, shows progress toward unearned, hides undecodable', async () => {
    const user = await createUser(db);
    const client = await login(user.email, user.password);
    const stamp = Date.now();
    const slugA = `zz-me-badge-a-${stamp}`; // wants 3 completed courses — user has none
    const slugB = `zz-me-badge-b-${stamp}`; // same criterion, but manually awarded
    const slugC = `zz-me-badge-c-${stamp}`; // undecodable criteria → absent from the response

    // Criteria naming a NONEXISTENT course also count as undecodable (probed),
    // hence the slug-free criterion here.
    const badgeB = await createBadge(db, { slug: slugB, title: 'Zz ME B', criteria: { type: 'courses_completed', count: 3 } });
    await createBadge(db, { slug: slugA, title: 'Zz ME A', criteria: { type: 'courses_completed', count: 3 } });
    await createBadge(db, { slug: slugC, title: 'Zz ME C', criteria: { nonsense: true } });

    const res = await client.get('/api/v1/me/badges');
    expect(res.status).toBe(200);
    let ours = (res.json as Body[]).filter((b) => String(b.slug).startsWith('zz-me-badge-'));

    // Both decidable badges are listed — this user has earned nothing yet, so
    // both carry progress toward a target they have not met.
    expect([...ours.map((b) => b.slug)].sort()).toEqual([slugA, slugB].sort());
    const a = ours[0]!;
    expect(Object.keys(a)).toEqual(['slug', 'title', 'description', 'courseSlug', 'criteria', 'earned', 'awardedAt', 'progress']);
    expect(a.earned).toBe(false);
    expect(a.awardedAt).toBeNull();
    // The criteria JSON round-trips verbatim — the API does not reshape it.
    expect(a.criteria).toEqual({ type: 'courses_completed', count: 3 });
    // Undecodable criteria are NOT listed at all: no error, just absent.
    expect(ours.some((b) => b.slug === slugC)).toBe(false);

    await awardBadge(db, user.id, badgeB.id);
    ours = ((await client.get('/api/v1/me/badges')).json as Body[]).filter((b) => String(b.slug).startsWith('zz-me-badge-'));

    // Earned sorts first even though B was created second.
    expect(ours.map((b) => b.slug)).toEqual([slugB, slugA]);
    const earned = ours[0]!;
    expect(earned.earned).toBe(true);
    expect(Number.isNaN(Date.parse(String(earned.awardedAt)))).toBe(false); // a real timestamp

    // And the unearned one's progress block is exact: 0 of 3 courses, 0%.
    const progress = ours[1]!.progress as Body;
    expect(Object.keys(progress)).toEqual(['current', 'target', 'percent', 'unit']);
    expect(progress).toEqual({ current: 0, target: 3, percent: 0, unit: 'courses' });

    await removeBadges(db, [slugA, slugB, slugC]);
    await wipeUser(user.id);
  });
});

// ---------------------------------------------------------------------------
describe('GET /api/v1/me/degrees', () => {
  it('refuses the anonymous caller', async () => {
    const res = await createClient(url).get('/api/v1/me/degrees');
    expect(res.status).toBe(403);
    expect(res.json).toEqual({ message: 'Forbidden' });
  });

  it('reports percent complete and flips earned on award', async () => {
    const user = await createUser(db);
    const client = await login(user.email, user.password);
    const stamp = Date.now();
    const slug = `zz-me-degree-${stamp}`;

    const done = await createCourse(db, { title: `Zz MeData Degree Course ${stamp}`, lessons: [{ slug: 'd1' }] });
    await enrolUser(db, user.id, done.id);
    await setLessonProgress(db, user.id, done.lessons[0]!.id);

    const degree = await createDegree(db, { slug, title: 'Zz ME Degree', requiredSlugs: [done.slug, 'zz-nope-course'] });

    const res = await client.get('/api/v1/me/degrees');
    expect(res.status).toBe(200);
    const mine = (res.json as Body[]).find((d) => d.slug === slug)!;
    expect(Object.keys(mine)).toEqual([
      'slug',
      'title',
      'description',
      'earned',
      'awardedAt',
      'required',
      'electives',
      'satisfiable',
      'missingCourses',
      'percent',
    ]);

    expect(mine.earned).toBe(false);
    expect(mine.awardedAt).toBeNull();
    // 1 of 2 required courses → half way, integer percent.
    expect(mine.percent).toBe(50);
    const required = mine.required as Body[];
    expect(required.find((r) => r.slug === done.slug)).toMatchObject({ completed: true });
    // A dangling required slug is NOT hidden — it shows up as an impossible
    // requirement and keeps `satisfiable` false.
    expect(required.find((r) => r.slug === 'zz-nope-course')).toMatchObject({ completed: false });

    await awardDegree(db, user.id, degree.id);
    const after = (await client.get('/api/v1/me/degrees')).json as Body[];
    const nowEarned = after.find((d) => d.slug === slug)!;
    expect(nowEarned.earned).toBe(true);
    expect(Number.isNaN(Date.parse(String(nowEarned.awardedAt)))).toBe(false);

    await removeDegrees(db, [slug]);
    await db.query('delete from courses where id = $1', [done.id]);
    await wipeUser(user.id);
  });
});
