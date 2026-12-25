import { createHash } from 'node:crypto';
import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient, type ApiClient } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import { startApiServer, type ApiHandle } from './lib/server.ts';
import {
  addActivity,
  awardBadge,
  createBadge,
  createCourse,
  createDegree,
  createUser,
  enrolUser,
  removeBadges,
  removeDegrees,
  setLessonProgress,
  type FixtureUser,
} from './lib/fixtures.ts';

// GET /api/v1/profiles/:handle and the /me/profile settings pair. The load-
// bearing contracts: the serializer's exact key order (web reads field-by-
// field), visibility as a server-side allowlist rather than client-side
// hiding, and the profile limiter — whose bucket is shared by the two public
// routes, so this file boots its OWN instance with a generous limit instead
// of spending the shared instance's budget.

const dbUrl = () => inject('CONTRACT_DB_URL');

let api: ApiHandle;
let url: string;
let db: Pool;

beforeAll(async () => {
  api = await startApiServer({ databaseUrl: dbUrl(), env: { API_PROFILE_RATE_LIMIT: '2000' } });
  url = api.baseUrl;
  db = createDb(dbUrl());
});
afterAll(async () => {
  await api.stop();
  await db.end();
});

async function session(): Promise<{ user: FixtureUser; client: ApiClient }> {
  const user = await createUser(db);
  const client = createClient(url);
  expect((await client.post('/api/v1/auth/login', { email: user.email, password: user.password })).status).toBe(200);
  return { user, client };
}

/** The identicon seed formula from api-go/internal/profiles/serialize.go. */
function identiconSeed(userId: string): string {
  return createHash('sha256').update(`identicon:${userId}`).digest('hex').slice(0, 16);
}

interface ProfileBody {
  handle: string | null;
  displayName: string | null;
  bio: string | null;
  joinedAt: string;
  avatar: Record<string, unknown>;
  noindex: boolean;
  viewer: string;
  sections: Record<string, unknown>;
  visibility?: Record<string, string>;
}

const PROFILE_KEYS = ['handle', 'displayName', 'bio', 'joinedAt', 'avatar', 'noindex', 'viewer', 'sections'];

describe('GET /api/v1/profiles/:handle', () => {
  it('404s unknown and malformed handles identically, with the policy body', async () => {
    const anon = createClient(url);
    for (const handle of ['no-such-handle', 'bad handle!']) {
      const res = await anon.get(`/api/v1/profiles/${encodeURIComponent(handle)}`);
      expect(res.status).toBe(404);
      expect(res.json).toEqual({ message: 'No such profile.' });
    }
  });

  it('shows an anonymous viewer the public shell and NO sections', async () => {
    const { user } = await session();
    const res = await createClient(url).get(`/api/v1/profiles/${user.handle}`);
    expect(res.status).toBe(200);

    const body = res.json as ProfileBody;
    expect(Object.keys(body)).toEqual(PROFILE_KEYS); // exact order: web reads field-by-field
    expect(body.viewer).toBe('anonymous');
    expect(body.sections).toEqual({}); // all five sections default to private
    expect(body.noindex).toBe(true); // migration 0014: profile_noindex DEFAULTS to true
    expect(body.bio).toBeNull();

    // A user with no uploaded avatar gets the identicon descriptor, whose
    // seed is a pure function of the user id.
    expect(Object.keys(body.avatar)).toEqual(['kind', 'seed']);
    expect(body.avatar).toEqual({ kind: 'identicon', seed: identiconSeed(user.id) });

    // Never leaked, for any viewer: the email address in particular.
    const raw = JSON.stringify(res.json);
    expect(raw).not.toContain('email');
  });

  it('shows the owner every section plus their visibility map, and a stranger the same as anonymous', async () => {
    const { user, client } = await session();
    const stranger = await createUser(db);
    const other = createClient(url);
    expect((await other.post('/api/v1/auth/login', { email: stranger.email, password: stranger.password })).status).toBe(200);

    const owner = await client.get(`/api/v1/profiles/${user.handle}`);
    expect(owner.status).toBe(200);
    const body = owner.json as ProfileBody;
    expect(Object.keys(body)).toEqual([...PROFILE_KEYS, 'visibility']); // visibility only for the owner
    expect(body.viewer).toBe('owner');
    expect(Object.keys(body.sections)).toEqual(['badges', 'degrees', 'courses', 'activity_feed', 'activity_heatmap']);
    expect(body.visibility).toEqual({
      badges: 'private',
      degrees: 'private',
      courses: 'private',
      activity_feed: 'private',
      activity_heatmap: 'private',
    });

    const signedIn = await other.get(`/api/v1/profiles/${user.handle}`);
    expect((signedIn.json as ProfileBody).viewer).toBe('signed_in');
    expect((signedIn.json as ProfileBody).sections).toEqual({}); // a session is not a permission
  });

  it('publishes exactly the sections flipped to public, and nothing else', async () => {
    const { user, client } = await session();
    const badge = await createBadge(db, { slug: `zz-pub-${Date.now()}`, criteria: { type: 'course_completed', course: 'zz-nope' } });
    try {
      await awardBadge(db, user.id, badge.id);

      expect((await client.patch('/api/v1/me/profile', { visibility: { badges: 'public' } })).status).toBe(200);

      const anon = (await createClient(url).get(`/api/v1/profiles/${user.handle}`)).json as ProfileBody;
      expect(Object.keys(anon.sections)).toEqual(['badges']); // only the one that was opened
      const entry = (anon.sections.badges as Record<string, unknown>[])[0]!;
      expect(Object.keys(entry)).toEqual(['slug', 'title', 'description', 'courseSlug', 'awardedAt']);
      expect(entry.slug).toBe(badge.slug);

      // And back to private — the row updates in place rather than doubling.
      await client.patch('/api/v1/me/profile', { visibility: { badges: 'private' } });
      const after = (await createClient(url).get(`/api/v1/profiles/${user.handle}`)).json as ProfileBody;
      expect(after.sections).toEqual({});
    } finally {
      await removeBadges(db, [badge.slug]);
    }
  });

  it('serializes the owner courses section as completed/inProgress buckets', async () => {
    const { user, client } = await session();
    const course = await createCourse(db, { title: `Profile Course ${Date.now()}`, lessons: [{ slug: 'one' }, { slug: 'two' }] });
    await enrolUser(db, user.id, course.id);

    // Enrolled with NOTHING completed is neither bucket — the section only
    // shows started or finished courses (api-go/internal/profiles/load.go buckets on
    // completedLessons > 0 / >= total).
    const before = (await client.get(`/api/v1/profiles/${user.handle}`)).json as ProfileBody;
    const empty = before.sections.courses as { completed: unknown[]; inProgress: unknown[] };
    expect(Object.keys(empty)).toEqual(['completed', 'inProgress']);
    expect(empty).toEqual({ completed: [], inProgress: [] });

    await setLessonProgress(db, user.id, course.lessons[0]!.id);
    const started = (await client.get(`/api/v1/profiles/${user.handle}`)).json as ProfileBody;
    const courses = started.sections.courses as { completed: unknown[]; inProgress: Record<string, unknown>[] };
    expect(courses.completed).toEqual([]);
    expect(courses.inProgress).toHaveLength(1);
    // NOTE the shape difference from /api/v1/me/courses: no percent here.
    expect(Object.keys(courses.inProgress[0]!)).toEqual(['slug', 'title', 'totalLessons', 'completedLessons']);

    await setLessonProgress(db, user.id, course.lessons[1]!.id);
    const after = (await client.get(`/api/v1/profiles/${user.handle}`)).json as ProfileBody;
    const moved = after.sections.courses as { completed: Record<string, unknown>[]; inProgress: unknown[] };
    expect(moved.inProgress).toEqual([]);
    expect(moved.completed[0]).toMatchObject({ slug: course.slug, totalLessons: 2, completedLessons: 2 });
  });

  it('counts a finished course towards a degree, as required or as an elective but never both', async () => {
    const { user, client } = await session();
    const [done, open] = [await createCourse(db, { lessons: [{ slug: 'one' }] }), await createCourse(db, { lessons: [{ slug: 'one' }] })];
    await enrolUser(db, user.id, done.id);
    await setLessonProgress(db, user.id, done.lessons[0]!.id);
    const tag = Date.now();
    const slugs = [`zz-half-${tag}`, `zz-elective-${tag}`, `zz-both-${tag}`];
    try {
      await createDegree(db, { slug: slugs[0]!, requiredSlugs: [done.slug, open.slug] });
      await createDegree(db, { slug: slugs[1]!, electivesChoose: 1, electivesFrom: [done.slug, open.slug] });
      await createDegree(db, { slug: slugs[2]!, requiredSlugs: [done.slug], electivesChoose: 2, electivesFrom: [done.slug, open.slug] });
      const body = (await client.get(`/api/v1/profiles/${user.handle}`)).json as ProfileBody;
      const degrees = body.sections.degrees as { slug: string; percent: number; earned: boolean }[];
      expect(slugs.map((slug) => degrees.find((d) => d.slug === slug)?.percent)).toEqual([50, 100, 33]);
      expect(degrees.every((d) => !d.earned)).toBe(true); // earning is the award, not the percentage
    } finally {
      await removeDegrees(db, slugs);
    }
  });

  it('shows the latest activity first, and a day by day count with its streaks', async () => {
    const { user, client } = await session();
    const course = await createCourse(db, { title: 'Knots', lessons: [{ slug: 'one' }] });
    const daysAgo = (n: number) => new Date(Date.now() - n * 24 * 60 * 60 * 1000);
    for (const n of [5, 4, 3, 1, 0]) await addActivity(db, user.id, { type: 'lesson_completed', occurredAt: daysAgo(n), courseId: course.id, lessonId: course.lessons[0]!.id });
    await addActivity(db, user.id, { type: 'badge_awarded', occurredAt: daysAgo(0) });

    const { sections } = (await client.get(`/api/v1/profiles/${user.handle}`)).json as ProfileBody;
    const feed = sections.activity_feed as Record<string, unknown>[];
    expect(feed).toHaveLength(6);
    expect(feed[0]).toMatchObject({ type: 'badge_awarded' });
    expect(feed[0]!.course ?? null).toBeNull();
    expect(feed[5]).toMatchObject({ type: 'lesson_completed', course: { slug: course.slug, title: 'Knots' }, lesson: { slug: 'one' } });
    const heatmap = sections.activity_heatmap as { days: { count: number }[]; maxCount: number; currentStreak: number; longestStreak: number };
    expect(heatmap).toMatchObject({ maxCount: 2, currentStreak: 2, longestStreak: 3 });
    expect(heatmap.days.slice(-6).map((d) => d.count)).toEqual([1, 1, 1, 0, 1, 2]);
  });
});

describe('GET /api/v1/me/profile', () => {
  it('is refused for anonymous callers with the policy 403', async () => {
    const res = await createClient(url).get('/api/v1/me/profile');
    expect(res.status).toBe(403);
    expect(res.json).toEqual({ message: 'Forbidden' });
  });

  it('returns the owner their settings, avatar descriptor included', async () => {
    const { user, client } = await session();
    const res = await client.get('/api/v1/me/profile');
    expect(res.status).toBe(200);

    expect(Object.keys(res.json as object)).toEqual(['handle', 'displayName', 'bio', 'noindex', 'avatar', 'visibility']);
    const body = res.json as { handle: string; avatar: Record<string, unknown> };
    expect(body.handle).toBe(user.handle);
    expect(body.avatar).toEqual({ kind: 'identicon', seed: identiconSeed(user.id) });
  });

  it('refuses a session whose user row is gone with the same 403 as an anonymous caller', async () => {
    const { user, client } = await session();
    // The API's own erasure path ends the account's sessions, but a cookie
    // captured BEFORE deletion still rides along on a raw request. Peek
    // FIRST: this asserts what such a dead (not-yet-cleared client-side)
    // cookie sees: every /api/v1/me route refuses such a caller exactly as it
    // refuses an anonymous one — 403 Forbidden, never a lookup result or
    // status that leaks the id behind the token.
    const staleToken = client.peekCookie('session');
    expect(staleToken).toBeTruthy();
    expect((await client.del('/api/v1/me/account', { confirmHandle: user.handle })).status).toBe(204);

    const res = await createClient(url).get('/api/v1/me/profile', { headers: { cookie: `session=${staleToken}` } });
    expect(res.status).toBe(403);
    expect(res.json).toEqual({ message: 'Forbidden' });
  });
});

describe('PATCH /api/v1/me/profile', () => {
  it('refuses unauthorized callers BEFORE validating the body', async () => {
    // PATCH /me/profile authorizes first: a caller who may not update any
    // profile gets the policy refusal for every body, malformed included —
    // validation never answers across the policy wall.
    const anon = createClient(url);
    const bad = await anon.patch('/api/v1/me/profile', { bio: 42 });
    expect(bad.status).toBe(403);
    expect(bad.json).toEqual({ message: 'Forbidden' });

    // A valid body gets the same refusal.
    const forbidden = await anon.patch('/api/v1/me/profile', { bio: 'hello' });
    expect(forbidden.status).toBe(403);
    expect(forbidden.json).toEqual({ message: 'Forbidden' });
  });

  it('refuses every malformed setting with its exact message', async () => {
    const { client } = await session();
    const cases: [unknown, string][] = [
      [{ bio: 'x'.repeat(2001) }, 'bio must be at most 2000 characters.'], // MAX_BIO_LENGTH, not 500
      [{ noindex: 'yes' }, 'noindex must be a boolean.'],
      [{ visibility: 'public' }, 'visibility must be an object of section → visibility.'],
      [{ visibility: { about: 'public' } }, 'Unknown profile section: "about".'],
      [{ visibility: { badges: 'everyone' } }, 'Unknown visibility for badges: "everyone".'],
    ];
    for (const [body, message] of cases) {
      const res = await client.patch('/api/v1/me/profile', body);
      expect(res.status).toBe(400);
      expect(res.json).toEqual({ message });
    }
  });

  it('trims the bio, treats blank as absent, and persists noindex to its column', async () => {
    const { user, client } = await session();

    const saved = await client.patch('/api/v1/me/profile', { bio: '  hello world  ', noindex: true });
    expect(saved.status).toBe(200);
    expect((saved.json as { bio: string | null; noindex: boolean }).bio).toBe('hello world');

    const { rows } = await db.query<{ profile_noindex: boolean }>(`select profile_noindex from users where id = $1`, [
      user.id,
    ]);
    expect(rows[0]!.profile_noindex).toBe(true); // persisted to its own column…
    const publicView = (await createClient(url).get(`/api/v1/profiles/${user.handle}`)).json as ProfileBody;
    expect(publicView.bio).toBe('hello world'); // …while the bio is public by default (§11)
    expect(publicView.noindex).toBe(true);

    const blanked = await client.patch('/api/v1/me/profile', { bio: '   ' });
    expect((blanked.json as { bio: string | null }).bio).toBeNull(); // an empty bio is ABSENT, not ""
  });

  it('writes visibility rows to profile_section_visibility, one per section', async () => {
    const { user, client } = await session();
    await client.patch('/api/v1/me/profile', { visibility: { courses: 'public', activity_heatmap: 'public' } });

    const { rows } = await db.query<{ section: string; visibility: string }>(
      `select section, visibility from profile_section_visibility where user_id = $1 order by section`,
      [user.id],
    );
    expect(rows).toEqual([
      { section: 'activity_heatmap', visibility: 'public' },
      { section: 'courses', visibility: 'public' },
    ]);

    // A second PATCH of the same pair updates in place — no duplicate rows.
    await client.patch('/api/v1/me/profile', { visibility: { courses: 'private' } });
    const after = await db.query(`select section, visibility from profile_section_visibility where user_id = $1 order by section`, [user.id]);
    expect(after.rows).toEqual([
      { section: 'activity_heatmap', visibility: 'public' },
      { section: 'courses', visibility: 'private' },
    ]);
  });
});

describe('profile rate limit (shared bucket)', () => {
  it('counts profile AND avatar GETs against one IP bucket and answers 429 with Retry-After', async () => {
    // A private instance whose budget is three requests. Fresh process, so
    // the 127.0.0.1 bucket starts empty; nothing here touches other servers.
    const tight = await startApiServer({ databaseUrl: dbUrl(), env: { API_PROFILE_RATE_LIMIT: '3' } });
    try {
      const { user } = await session(); // against the roomy instance — logins are not counted
      const anon = createClient(tight.baseUrl);

      expect((await anon.get(`/api/v1/profiles/${user.handle}`)).status).toBe(200); // 1
      // The avatar route shares the bucket; this one still 404s (no upload),
      // but it spends budget like any other hit.
      expect((await anon.get(`/api/v1/profiles/${user.handle}/avatar`)).status).toBe(404); // 2
      expect((await anon.get('/api/v1/profiles/no-such-handle')).status).toBe(404); // 3 — refusals count too

      const blocked = await anon.get(`/api/v1/profiles/${user.handle}`);
      expect(blocked.status).toBe(429);
      expect(blocked.json).toEqual({ message: 'Too many profile requests. Try again later.' });
      expect(blocked.headers.get('retry-after')).toBe('60');

      // The avatar route is blocked by the same exhausted bucket, not its own.
      const avatarBlocked = await anon.get(`/api/v1/profiles/${user.handle}/avatar`);
      expect(avatarBlocked.status).toBe(429);
    } finally {
      await tight.stop();
    }
  });
});
