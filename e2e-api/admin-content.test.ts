import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient, type ApiClient } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import {
  awardBadge,
  awardDegree,
  createBadge,
  createCourse,
  createDegree,
  createUser,
  login,
  removeBadges,
  removeDegrees,
} from './lib/fixtures.ts';
import { startApiServer, uniqueSuffix, type ApiHandle } from './lib/server.ts';

// The /admin content routes: badge CRUD + YAML export, the degree screen, and
// the import-run history/stream. Two policy families live here — badges and
// degrees are ADMIN-ONLY in can(), but the two repo actions ('repo:import',
// 'import:history:read') also allow teachers, and POST /admin/imports is the
// one admin route that validates its body BEFORE asking can(). Pinning both
// families, plus the exact serialization of every list here (the web tables
// render these key orders) and what a refused clone leaves in import_runs.

const dbUrl = () => inject('CONTRACT_DB_URL');

let api: ApiHandle;
let url: string;
let db: Pool;

// Instance-global rows (badge/degree definitions, repos, runs) are tracked for
// the afterAll net even though most tests clean up inline.
const badgeSlugs: string[] = [];
const degreeSlugs: string[] = [];
const repoUrls: string[] = [];
const importRunIds: string[] = [];

beforeAll(async () => {
  api = await startApiServer({ databaseUrl: dbUrl() });
  url = api.baseUrl;
  db = createDb(dbUrl());
});

afterAll(async () => {
  if (importRunIds.length > 0) {
    await db.query('delete from import_runs where id = any($1::uuid[])', [importRunIds]);
  }
  await removeBadges(db, badgeSlugs);
  await removeDegrees(db, degreeSlugs);
  if (repoUrls.length > 0) {
    await db.query('delete from content_repos where url = any($1::text[])', [repoUrls]);
  }
  await db.end();
  await api.stop();
});

async function adminClient(): Promise<ApiClient> {
  const user = await createUser(db, { roles: ['admin'], displayName: 'Content Admin' });
  const client = createClient(url);
  const res = await login(client, user.email, user.password);
  if (res.status !== 200)
    throw new Error(`admin login failed: ${res.status} ${JSON.stringify(res.json)}`);
  return client;
}

async function deleteUser(id: string): Promise<void> {
  await db.query('delete from user_badges where user_id = $1', [id]);
  await db.query('delete from user_degrees where user_id = $1', [id]);
  await db.query('delete from refresh_tokens where user_id = $1', [id]);
  await db.query('delete from users where id = $1', [id]);
}

async function insertRepo(urlValue: string): Promise<string> {
  repoUrls.push(urlValue);
  const { rows } = await db.query<{ id: string }>(
    'insert into content_repos (url) values ($1) returning id',
    [urlValue]
  );
  return rows[0]!.id;
}

/** A criteria object from the closed eight-type vocabulary (schemas/badge.schema.json). */
const CRITERIA = { type: 'lessons_completed', count: 5 };

type Body = Record<string, unknown>;

// ---------------------------------------------------------------------------
describe('policy on every /admin content route', () => {
  it('refuses anonymous/student/teacher with 403 BEFORE any lookup or validation', async () => {
    // Nonexistent slugs everywhere: a 404 would mean the row lookup ran first.
    const missing = `no-such-badge-${uniqueSuffix()}`;
    for (const roles of [undefined, ['student'], ['teacher']] as const) {
      const client = createClient(url);
      if (roles) {
        const user = await createUser(db, { roles });
        expect((await login(client, user.email, user.password)).status).toBe(200);
      }
      const calls = [
        await client.get('/api/v1/admin/badges'),
        // A VALID body — a 400 would hand non-admins the validation oracle.
        await client.post('/api/v1/admin/badges', {
          slug: `ghost-${uniqueSuffix()}`,
          title: 'Ghost',
          criteria: CRITERIA,
        }),
        await client.patch(`/api/v1/admin/badges/${missing}`, { title: 'x' }),
        await client.del(`/api/v1/admin/badges/${missing}`),
        await client.get(`/api/v1/admin/badges/${missing}/export`),
        await client.get('/api/v1/admin/degrees'),
      ];
      for (const res of calls) {
        expect(res.status).toBe(403); // badges and degrees are admin-only (§5)
        expect(res.json).toEqual({ message: 'Forbidden' });
      }
    }

    // And the refused POST really wrote nothing.
    const { rows } = await db.query<{ n: number }>(
      'select count(*)::int as n from badges where slug like $1',
      ['ghost-%']
    );
    expect(rows[0]!.n).toBe(0);
  });

  it('lets a TEACHER through the two repo actions the badge routes refuse', async () => {
    // 'repo:import' and 'import:history:read' allow teachers (can.ts) — so
    // GET /admin/import-runs answers an admin's list to a teacher too, while
    // GET /admin/badges above refused the same caller. Pinning the split.
    const teacher = await createUser(db, { roles: ['teacher'] });
    const client = createClient(url);
    expect((await login(client, teacher.email, teacher.password)).status).toBe(200);

    const runs = await client.get('/api/v1/admin/import-runs');
    expect(runs.status).toBe(200);
    expect(Array.isArray(runs.json)).toBe(true);

    const badges = await client.get('/api/v1/admin/badges');
    expect(badges.status).toBe(403);

    await deleteUser(teacher.id);
  });
});

// ---------------------------------------------------------------------------
describe('POST /api/v1/admin/badges', () => {
  it('creates a badge with source=admin and the serialized key order', async () => {
    const client = await adminClient();
    const slug = `contract-badge-${uniqueSuffix()}`;
    badgeSlugs.push(slug);

    const res = await client.post('/api/v1/admin/badges', {
      slug,
      title: 'Contract Badge',
      criteria: CRITERIA,
    });
    expect(res.status).toBe(201);
    const body = res.json as Body;
    expect(Object.keys(body)).toEqual([
      'slug',
      'title',
      'description',
      'source',
      'courseSlug',
      'criteria',
      'awardCount',
      'createdAt',
      'updatedAt',
    ]);
    expect(body).toMatchObject({
      slug,
      title: 'Contract Badge',
      description: null,
      source: 'admin',
      courseSlug: null,
    });
    // Criteria round-trips VERBATIM — the route stores the request's object.
    expect(body.criteria).toEqual(CRITERIA);
    expect(body.awardCount).toBe(0);

    const { rows } = await db.query<{ s: string; c: Body }>(
      'select source as s, criteria as c from badges where slug = $1',
      [slug]
    );
    expect(rows[0]!.s).toBe('admin');
    expect(rows[0]!.c).toEqual(CRITERIA);

    // Duplicate slug — across sources too (§9.3 global uniqueness) — is a 409.
    const dup = await client.post('/api/v1/admin/badges', {
      slug,
      title: 'Again',
      criteria: CRITERIA,
    });
    expect(dup.status).toBe(409);
    expect(dup.json).toEqual({ message: `A badge with slug "${slug}" already exists.` });

    await deleteUser((await db.query('select id from users limit 1')).rows[0].id); // placeholder, replaced below
  });

  it('rejects schema violations with the ajv wording and unknown courses by hand', async () => {
    const client = await adminClient();

    let res = await client.post('/api/v1/admin/badges', {
      slug: 'Bad_Slug',
      title: 'X',
      criteria: CRITERIA,
    });
    expect(res.status).toBe(400);
    // badRequest() words ajv errors as "prefix: <instancePath> <message>; …".
    const message = (res.json as Body).message as string;
    expect(message.startsWith('Invalid badge: ')).toBe(true);
    expect(message).toContain('/slug must match pattern');

    res = await client.post('/api/v1/admin/badges', {});
    expect(res.status).toBe(400);
    expect((res.json as Body).message).toContain("must have required property 'slug'");

    // An unknown criteria type fails the oneOf over the eight branches.
    res = await client.post('/api/v1/admin/badges', {
      slug: `weird-${uniqueSuffix()}`,
      title: 'X',
      criteria: { type: 'quiz_passed' },
    });
    expect(res.status).toBe(400);
    expect((res.json as Body).message).toContain('Invalid badge');

    // The course scope is checked by the ROUTE (not the schema), after ajv:
    res = await client.post('/api/v1/admin/badges', {
      slug: `scoped-${uniqueSuffix()}`,
      title: 'X',
      criteria: CRITERIA,
      course: 'no-such-course-here',
    });
    expect(res.status).toBe(400);
    expect(res.json).toEqual({
      message: 'No course with slug "no-such-course-here" on this instance.',
    });

    // A real course scopes it; the serialized row carries courseSlug.
    const course = await createCourse(db);
    res = await client.post('/api/v1/admin/badges', {
      slug: `scoped-ok-${uniqueSuffix()}`,
      title: 'Scoped',
      criteria: CRITERIA,
      course: course.slug,
    });
    expect(res.status).toBe(201);
    const created = res.json as Body;
    badgeSlugs.push(String(created.slug));
    expect(created.courseSlug).toBe(course.slug);

    await db.query('delete from badges where slug = $1', [created.slug]);
    await db.query('delete from courses where id = $1', [course.id]);
  });
});

// ---------------------------------------------------------------------------
describe('PATCH /api/v1/admin/badges/:slug', () => {
  it('404s before touching the body, and coalesces only named fields', async () => {
    const client = await adminClient();
    const slug = `patched-${uniqueSuffix()}`;
    badgeSlugs.push(slug);
    expect(
      (
        await client.post('/api/v1/admin/badges', {
          slug,
          title: 'Original',
          description: 'kept',
          criteria: CRITERIA,
        })
      ).status
    ).toBe(201);

    const missingSlug = `no-such-badge-${uniqueSuffix()}`;
    const missing = await client.patch(`/api/v1/admin/badges/${missingSlug}`, { title: '' });
    expect(missing.status).toBe(404); // not 400 — the lookup precedes validation
    expect(missing.json).toEqual({ message: `Badge not found: ${missingSlug}` });

    const res = await client.patch(`/api/v1/admin/badges/${slug}`, { title: 'Renamed' });
    expect(res.status).toBe(200);
    const body = res.json as Body;
    expect(body.title).toBe('Renamed');
    expect(body.description).toBe('kept'); // omitted ≠ cleared (coalesce)
    expect(body.criteria).toEqual(CRITERIA);

    // Explicit null DOES clear.
    const cleared = await client.patch(`/api/v1/admin/badges/${slug}`, { description: null });
    expect((cleared.json as Body).description).toBeNull();
  });

  it('refuses git-sourced badges with the read-only wording', async () => {
    const client = await adminClient();
    const slug = `git-badge-${uniqueSuffix()}`;
    badgeSlugs.push(slug);
    await createBadge(db, { slug, title: 'From Git', criteria: CRITERIA, source: 'git' });

    const res = await client.patch(`/api/v1/admin/badges/${slug}`, { title: 'Hijacked' });
    expect(res.status).toBe(409);
    expect(res.json).toEqual({
      message:
        `Badge "${slug}" is git-sourced and read-only here: the next sync of its repo would silently ` +
        `undo any edit. Change it in the curriculum repo, or export this badge to YAML and promote the ` +
        `change there.`,
    });

    const del = await client.del(`/api/v1/admin/badges/${slug}`);
    expect(del.status).toBe(409);
    expect(del.json).toEqual({
      message: `Badge "${slug}" is git-sourced: remove it from the curriculum repo and re-sync instead.`,
    });

    await removeBadges(db, [slug]);
  });

  it('names exactly what is wrong with an invalid criteria/title/description/course', async () => {
    const client = await adminClient();
    const slug = `validated-${uniqueSuffix()}`;
    badgeSlugs.push(slug);
    expect(
      (await client.post('/api/v1/admin/badges', { slug, title: 'V', criteria: CRITERIA })).status
    ).toBe(201);

    // The single-object rule is hand-written (the schema cannot say "not an array").
    let res = await client.patch(`/api/v1/admin/badges/${slug}`, { criteria: [CRITERIA] });
    expect(res.status).toBe(400);
    expect(res.json).toEqual({ message: 'Invalid criteria: / must be a criteria object' });

    // An unknown type names the whole closed vocabulary.
    res = await client.patch(`/api/v1/admin/badges/${slug}`, { criteria: { type: 'quiz_passed' } });
    expect(res.status).toBe(400);
    const message = (res.json as Body).message as string;
    expect(
      message.startsWith(
        'Invalid criteria: /type "quiz_passed" is not one of the eight badge criteria types: '
      )
    ).toBe(true);

    res = await client.patch(`/api/v1/admin/badges/${slug}`, { title: '   ' });
    expect(res.status).toBe(400);
    expect(res.json).toEqual({ message: 'title must be a non-empty string.' });

    res = await client.patch(`/api/v1/admin/badges/${slug}`, { description: 7 });
    expect(res.status).toBe(400);
    expect(res.json).toEqual({ message: 'description must be a string or null.' });

    res = await client.patch(`/api/v1/admin/badges/${slug}`, { course: 3 });
    expect(res.status).toBe(400);
    expect(res.json).toEqual({ message: 'course must be a course slug or null.' });

    res = await client.patch(`/api/v1/admin/badges/${slug}`, { course: 'no-such-course-here' });
    expect(res.status).toBe(400);
    expect(res.json).toEqual({
      message: 'No course with slug "no-such-course-here" on this instance.',
    });

    // Every refusal above left the row untouched.
    const { rows } = await db.query<{ t: string; d: string | null }>(
      'select title as t, description as d from badges where slug = $1',
      [slug]
    );
    expect(rows[0]).toEqual({ t: 'V', d: null });
  });

  it('course:null unscopes while an omitted course keeps the scope', async () => {
    const client = await adminClient();
    const course = await createCourse(db);
    const slug = `scoped-patch-${uniqueSuffix()}`;
    badgeSlugs.push(slug);
    expect(
      (
        await client.post('/api/v1/admin/badges', {
          slug,
          title: 'Scoped',
          criteria: CRITERIA,
          course: course.slug,
        })
      ).status
    ).toBe(201);

    const keep = await client.patch(`/api/v1/admin/badges/${slug}`, { title: 'Still Scoped' });
    expect((keep.json as Body).courseSlug).toBe(course.slug);

    const unscoped = await client.patch(`/api/v1/admin/badges/${slug}`, { course: null });
    expect((unscoped.json as Body).courseSlug).toBeNull();

    await db.query('delete from badges where slug = $1', [slug]);
    badgeSlugs.pop();
    await db.query('delete from courses where id = $1', [course.id]);
  });
});

// ---------------------------------------------------------------------------
describe('DELETE /api/v1/admin/badges/:slug', () => {
  it('refuses to delete an awarded badge, and the count is in the message', async () => {
    const client = await adminClient();
    const slug = `awarded-${uniqueSuffix()}`;
    badgeSlugs.push(slug);
    const badge = await createBadge(db, { slug, criteria: CRITERIA });
    const learner = await createUser(db, { roles: ['student'] });
    await awardBadge(db, learner.id, badge.id);

    const res = await client.del(`/api/v1/admin/badges/${slug}`);
    expect(res.status).toBe(409); // user_badges is on delete restrict (§9.3 never-revoked)
    expect(res.json).toEqual({
      message:
        `Badge "${slug}" has been earned by 1 person and cannot be deleted — deleting a definition would ` +
        `revoke every award of it, and badges are never revoked (design §9.3).`,
    });

    // The list counts the award while the row survives.
    const list = await client.get('/api/v1/admin/badges');
    const mine = ((list.json as Body[]) ?? []).find((b) => b.slug === slug);
    expect(mine!.awardCount).toBe(1);

    // Remove the award OUT OF BAND and the delete answers 204 with no body.
    await db.query('delete from user_badges where badge_id = $1', [badge.id]);
    const gone = await client.del(`/api/v1/admin/badges/${slug}`);
    expect(gone.status).toBe(204);
    expect(gone.text).toBe('');

    const after = await db.query('select 1 from badges where slug = $1', [slug]);
    expect(after.rowCount).toBe(0);
    badgeSlugs.pop();

    const missing = await client.del(`/api/v1/admin/badges/${slug}`);
    expect(missing.status).toBe(404);
    expect(missing.json).toEqual({ message: `Badge not found: ${slug}` }); // 404 wording, exact slug echo

    await deleteUser(learner.id);
  });
});

// ---------------------------------------------------------------------------
describe('GET /api/v1/admin/badges/:slug/export', () => {
  it('emits a two-space-indented YAML fragment that pastes under `badges:`', async () => {
    const client = await adminClient();
    const slug = `exported-${uniqueSuffix()}`;
    badgeSlugs.push(slug);
    expect(
      (
        await client.post('/api/v1/admin/badges', {
          slug,
          title: 'Exported',
          description: 'd',
          criteria: CRITERIA,
        })
      ).status
    ).toBe(201);

    const res = await client.get(`/api/v1/admin/badges/${slug}/export`);
    expect(res.status).toBe(200);
    expect(res.headers.get('content-type')).toContain('application/yaml');
    // A list of ONE, every line indented two spaces (route's own comment).
    const lines = res.text.split('\n');
    expect(lines[0]).toBe(`  - slug: ${slug}`);
    expect(lines[1]).toBe('    title: Exported');
    expect(lines[2]).toBe('    description: d');
    expect(res.text).toContain('    criteria:\n      type: lessons_completed\n      count: 5');

    const missingSlug = `nope-${uniqueSuffix()}`;
    const missing = await client.get(`/api/v1/admin/badges/${missingSlug}/export`);
    expect(missing.status).toBe(404);
    expect(missing.json).toEqual({ message: `Badge not found: ${missingSlug}` });

    // A definition that no longer validates cannot be exported — 422, and the
    // operator is told WHY (it would fail on re-import of what they pasted).
    await db.query(`update badges set criteria = '{"type":"bogus"}'::jsonb where slug = $1`, [
      slug,
    ]);
    const bad = await client.get(`/api/v1/admin/badges/${slug}/export`);
    expect(bad.status).toBe(422);
    const message = (bad.json as Body).message as string;
    expect(
      message.startsWith(
        `Badge "${slug}" does not validate against schemas/badge.schema.json and cannot be exported: `
      )
    ).toBe(true);
  });
});

// ---------------------------------------------------------------------------
describe('GET /api/v1/admin/degrees', () => {
  it('lists degrees by title with the satisfiability verdict per row', async () => {
    const client = await adminClient();
    const suffix = uniqueSuffix();
    const aaa = `aaa-degree-${suffix}`;
    const zzz = `zzz-degree-${suffix}`;
    degreeSlugs.push(aaa, zzz);

    // Neither required slug exists on this instance → both rows unsatisfiable.
    await createDegree(db, {
      slug: aaa,
      title: `AAA Degree ${suffix}`,
      requiredSlugs: [`ghost-course-${suffix}`],
    });
    const repoUrl = `https://example.invalid/${suffix}.git`;
    const zzzRow = await createDegree(db, {
      slug: zzz,
      title: `ZZZ Degree ${suffix}`,
      description: 'with electives',
      requiredSlugs: [`required-${suffix}`],
      electivesChoose: 1,
      electivesFrom: [`elective-a-${suffix}`, `elective-b-${suffix}`],
    });
    const repoId = await insertRepo(repoUrl);
    await db.query('update degrees set repo_id = $2 where id = $1', [zzzRow.id, repoId]);

    const learner = await createUser(db, { roles: ['student'] });
    await awardDegree(db, learner.id, zzzRow.id); // user_degrees is what awardCount counts

    const res = await client.get('/api/v1/admin/degrees');
    expect(res.status).toBe(200);
    const mine = (res.json as Body[]).filter((d) => d.slug === aaa || d.slug === zzz);
    // Ordered by title over the WHOLE table — filter to mine, keep the relative order.
    expect(mine.map((d) => d.slug)).toEqual([aaa, zzz]);

    const [a, z] = mine as [Body, Body];
    expect(Object.keys(a)).toEqual([
      'slug',
      'title',
      'description',
      'repoUrl',
      'required',
      'electives',
      'satisfiable',
      'missingCourses',
      'awardCount',
    ]);
    expect(a).toMatchObject({
      slug: aaa,
      description: null,
      repoUrl: null, // no content_repos row behind this degree
      required: [`ghost-course-${suffix}`],
      electives: null, // choose 0 + empty from serialize as null, not {choose:0,from:[]}
      satisfiable: false,
      awardCount: 0,
    });
    expect(a.missingCourses).toContain(`ghost-course-${suffix}`);

    expect(z.repoUrl).toBe(repoUrl); // left join content_repos.url
    expect(z.electives).toEqual({
      choose: 1,
      from: [`elective-a-${suffix}`, `elective-b-${suffix}`],
    });
    expect(z.satisfiable).toBe(false);
    expect((z.missingCourses as string[]).sort()).toEqual(
      [`elective-a-${suffix}`, `elective-b-${suffix}`, `required-${suffix}`].sort()
    );
    expect(z.awardCount).toBe(1);

    await deleteUser(learner.id);
    await removeDegrees(db, [aaa, zzz]);
    degreeSlugs.length = 0;
  });
});

// ---------------------------------------------------------------------------
describe('GET /api/v1/admin/import-runs', () => {
  it('serializes the history newest-first, splitting stored problems like the stream did', async () => {
    const client = await adminClient();
    const suffix = uniqueSuffix();
    const repoUrl = `https://example.invalid/${suffix}-history.git`;
    const repoId = await insertRepo(repoUrl);

    const older = await db.query<{ id: string }>(
      `insert into import_runs (repo_id, course_slug, commit_sha, status, started_at, finished_at, log)
       values ($1, 'some-course', $2, 'success', now() - interval '2 hours', now() - interval '119 minutes', $3::jsonb)
       returning id`,
      [repoId, 'a'.repeat(40), JSON.stringify({ counts: { courses: 1, lessons: 7 } })]
    );
    // A pre-clone failure row (the shape recordPreImportFailure writes): no
    // repo at all — and finished_at NULL here on purpose to pin the null.
    const newer = await db.query<{ id: string }>(
      `insert into import_runs (repo_id, course_slug, commit_sha, status, started_at, finished_at, log)
       values (null, null, null, 'failed', now() - interval '1 hour', null, $1::jsonb)
       returning id`,
      [JSON.stringify({ error: { message: 'line one\nline two' } })]
    );
    const olderId = older.rows[0]!.id;
    const newerId = newer.rows[0]!.id;
    importRunIds.push(olderId, newerId);

    const res = await client.get('/api/v1/admin/import-runs?limit=100');
    expect(res.status).toBe(200);
    const mine = (res.json as Body[]).filter((r) => r.id === olderId || r.id === newerId);
    expect(mine.map((r) => r.id)).toEqual([newerId, olderId]); // started_at desc

    const [fail, success] = mine as [Body, Body];
    expect(Object.keys(fail)).toEqual([
      'id',
      'status',
      'repoUrl',
      'courseSlug',
      'commitSha',
      'startedAt',
      'finishedAt',
      'counts',
      'error',
      'problems',
    ]);
    expect(fail).toMatchObject({
      status: 'failed',
      repoUrl: null,
      courseSlug: null,
      commitSha: null,
      finishedAt: null,
    });
    // log.error.message is passed through raw…
    expect(fail.error).toBe('line one\nline two');
    // …while problems splits it the way run-import.ts's stream would.
    expect(fail.problems).toEqual(['line one', 'line two']);
    expect(String(fail.startedAt)).toMatch(/^\d{4}-\d{2}-\d{2}T/);

    expect(success).toMatchObject({
      status: 'success',
      repoUrl,
      courseSlug: 'some-course',
      commitSha: 'a'.repeat(40),
    });
    expect(success.counts).toEqual({ courses: 1, lessons: 7 });
    expect(success.error).toBeNull();
    expect(success.problems).toEqual([]); // no log.problems and no error → []

    // limit clamps to [1,100]; garbage falls back to the default of 20.
    const one = await client.get('/api/v1/admin/import-runs?limit=0');
    expect((one.json as Body[]).length).toBe(1);
    for (const q of ['limit=abc', 'limit=-3', 'limit=9999']) {
      const resQ = await client.get(`/api/v1/admin/import-runs?${q}`);
      expect(resQ.status).toBe(200);
      if (q === 'limit=-3') expect((resQ.json as Body[]).length).toBe(1);
      else if (q === 'limit=9999') expect((resQ.json as Body[]).length).toBeLessThanOrEqual(100);
      else expect((resQ.json as Body[]).length).toBeLessThanOrEqual(20);
    }

    await db.query('delete from import_runs where id = any($1::uuid[])', [[olderId, newerId]]);
    await db.query('delete from content_repos where id = $1', [repoId]);
  });
});

// ---------------------------------------------------------------------------
describe('POST /api/v1/admin/imports', () => {
  it('validates the body BEFORE can() — unlike every other admin route', async () => {
    // An anonymous caller with a bad body gets 400, not 403: the url/ref
    // checks run before the actor is even resolved. (admin-people routes are
    // the opposite order; this asymmetry between sibling routes is real.)
    const anon = createClient(url);
    let res = await anon.post('/api/v1/admin/imports', {});
    expect(res.status).toBe(400);
    expect(res.json).toEqual({ message: 'url is required and must be a non-empty string.' });

    res = await anon.post('/api/v1/admin/imports', { url: '   ', ref: 5 });
    expect(res.status).toBe(400); // url checked first, so still the url wording
    expect(res.json).toEqual({ message: 'url is required and must be a non-empty string.' });

    res = await anon.post('/api/v1/admin/imports', {
      url: 'https://example.invalid/x.git',
      ref: 5,
    });
    expect(res.status).toBe(400);
    expect(res.json).toEqual({ message: 'ref must be a string when provided.' });

    // Valid body, anonymous → NOW the policy answers.
    res = await anon.post('/api/v1/admin/imports', { url: 'https://example.invalid/x.git' });
    expect(res.status).toBe(403);
    expect(res.json).toEqual({ message: 'Forbidden' });

    // And a student with a valid body is refused before any clone starts.
    const student = await createUser(db, { roles: ['student'] });
    const studentClient = createClient(url);
    expect((await login(studentClient, student.email, student.password)).status).toBe(200);
    const refused = await studentClient.post('/api/v1/admin/imports', {
      url: `file:///nonexistent-${uniqueSuffix()}.git`,
    });
    expect(refused.status).toBe(403);
    await deleteUser(student.id);
  });

  it('streams cloning → failed over ndjson for a file:// URL and records the run row', async () => {
    // allowFileUrl is NEVER passed by this route, so file:// dies inside
    // assertAllowedRepoUrl — no git process, no network, deterministic.
    const client = await adminClient();
    const urlValue = `file:///nonexistent-${uniqueSuffix()}.git`;

    const res = await client.post('/api/v1/admin/imports', { url: urlValue });
    expect(res.status).toBe(200); // the stream opened BEFORE the failure was known
    expect(res.headers.get('content-type')).toContain('application/x-ndjson');

    const events = res.text
      .split('\n')
      .filter((line) => line !== '')
      .map((line) => JSON.parse(line) as Body);
    expect(events[0]).toEqual({ stage: 'cloning', message: `Cloning ${urlValue}...` });
    const failed = events[events.length - 1]!;
    expect(failed.stage).toBe('failed');
    const refusedMessage = (failed.problems as string[])[0];
    expect(refusedMessage).toBe(
      `Refusing to clone ${urlValue}: only https:// and ssh:// remotes are allowed ` +
        `(git@host:path is accepted as ssh). file://, git://, http:// and git's ext:: transport are refused.`
    );

    // The failed attempt still writes an import_runs row (every attempt does)
    // — with nothing knowable before the clone left NULL.
    const importRunId = failed.importRunId as string;
    expect(importRunId).toMatch(/^[0-9a-f-]{36}$/);
    importRunIds.push(importRunId);

    const { rows } = await db.query<{
      repo_id: string | null;
      course_slug: string | null;
      commit_sha: string | null;
      status: string;
      finished_at: Date | null;
      log: Body;
    }>(
      'select repo_id, course_slug, commit_sha, status, finished_at, log from import_runs where id = $1',
      [importRunId]
    );
    expect(rows[0]).toMatchObject({
      repo_id: null,
      course_slug: null,
      commit_sha: null,
      status: 'failed',
    });
    expect(rows[0]!.finished_at).toBeInstanceOf(Date); // pre-import failures finish immediately
    expect((rows[0]!.log.error as Body).message).toBe(refusedMessage);
    expect(rows[0]!.log.problems).toEqual([refusedMessage]);

    // And the history route shows it, repoUrl null because no repo row exists.
    const runs = (await client.get('/api/v1/admin/import-runs?limit=1')) as { json: Body[] };
    expect(runs.json[0]).toMatchObject({ id: importRunId, status: 'failed', repoUrl: null });

    await db.query('delete from import_runs where id = $1', [importRunId]);
    importRunIds.pop();
  });
});
