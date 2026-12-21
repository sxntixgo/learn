import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient, type ApiClient } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import { createCourse, createUser, enrolUser, setLessonProgress } from './lib/fixtures.ts';
import { startApiServer, type ApiHandle } from './lib/server.ts';

// GET /api/v1/me/export and DELETE /api/v1/me/account. The export is the GDPR
// data dump — its top-level shape is what a user hands to another service —
// and the delete is the only endpoint that destroys the caller, so its guards
// (policy BEFORE body validation) and its blast radius (what dies, what
// survives) are the contract worth pinning.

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

type Body = Record<string, unknown>;

// ---------------------------------------------------------------------------
describe('GET /api/v1/me/export', () => {
  it('refuses the anonymous caller at the policy layer', async () => {
    const res = await createClient(url).get('/api/v1/me/export');
    expect(res.status).toBe(403); // not 401 — can() refuses, always with a JSON body
    expect(res.json).toEqual({ message: 'Forbidden' });
  });

  it('returns the full personal-data dump as an attachment', async () => {
    const user = await createUser(db);
    const client = await login(user.email, user.password);
    const course = await createCourse(db, { title: `Zz Account Export ${Date.now()}`, lessons: [{ slug: 'e1' }] });
    await enrolUser(db, user.id, course.id);
    await setLessonProgress(db, user.id, course.lessons[0]!.id);

    const res = await client.get('/api/v1/me/export');
    expect(res.status).toBe(200);
    // Downloaded as a file, not rendered — the browser must offer to save it.
    expect(res.headers.get('content-disposition')).toBe('attachment; filename="learn-app-export.json"');

    const body = res.json as Body;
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

    expect(Number.isNaN(Date.parse(String(body.exportedAt)))).toBe(false);

    const profile = body.profile as Body;
    expect(Object.keys(profile)).toEqual([
      'id',
      'handle',
      'displayName',
      'email',
      'bio',
      'timezone',
      'createdAt',
      'roles',
    ]);
    // The dump is keyed by the internal id — it must match the caller exactly.
    expect(profile).toMatchObject({ id: user.id, handle: user.handle, email: user.email });
    expect(Array.isArray(profile.roles)).toBe(true);

    // Every collection half of the export is an array; this seeded user has
    // exactly one enrolment and at least one progress row.
    for (const key of ['enrolments', 'progress', 'quizAttempts', 'submissions', 'badges', 'degrees', 'activity']) {
      expect(Array.isArray(body[key])).toBe(true);
    }
    expect((body.enrolments as Body[]).length).toBe(1);

    await db.query('delete from courses where id = $1', [course.id]);
    // activity_events is append-only by trigger; users' ON DELETE CASCADE owns it.
    await db.query('delete from lesson_progress where user_id = $1', [user.id]);
    await db.query('delete from enrollments where user_id = $1', [user.id]);
    await db.query('delete from refresh_tokens where user_id = $1', [user.id]);
    await db.query('delete from users where id = $1', [user.id]);
  });
});

// ---------------------------------------------------------------------------
describe('DELETE /api/v1/me/account', () => {
  it('applies the policy before the confirmHandle check', async () => {
    // Anonymous: not even a body is required to be refused — can() answers
    // first. A local `if (!body.confirmHandle) 400` shortcut would turn this
    // into an unauthenticated validation oracle, which is why the ORDER is
    // part of the contract.
    const res = await createClient(url).del('/api/v1/me/account');
    expect(res.status).toBe(403);
    expect(res.json).toEqual({ message: 'Forbidden' });
  });

  it('refuses a missing or wrong confirmHandle and changes nothing', async () => {
    const user = await createUser(db);
    const client = await login(user.email, user.password);

    for (const body of [undefined, {}, { confirmHandle: 'someone-else' }]) {
      const res = await client.del('/api/v1/me/account', body);
      expect(res.status).toBe(400);
      // The literal wording — the settings screen shows it verbatim.
      expect(res.json).toEqual({ message: 'confirmHandle must match your own handle' });
    }

    // Refused means UNTOUCHED: still logged in, row still there.
    const me = await client.get('/api/v1/me');
    expect(me.status).toBe(200);
    const exists = await db.query('select 1 from users where id = $1', [user.id]);
    expect(exists.rowCount).toBe(1);

    await db.query('delete from refresh_tokens where user_id = $1', [user.id]);
    await db.query('delete from users where id = $1', [user.id]);
  });

  it('deletes the account: cookies cleared, rows gone, audit trail kept', async () => {
    const user = await createUser(db);
    const client = await login(user.email, user.password); // two logins →
    await login(user.email, user.password); // an audit trail to outlive it

    const course = await createCourse(db, { title: `Zz Account Doom ${Date.now()}`, lessons: [{ slug: 'x1' }] });
    await enrolUser(db, user.id, course.id);
    await setLessonProgress(db, user.id, course.lessons[0]!.id);

    const auditBefore = (
      await db.query('select count(*)::int as n from audit_log where actor_id = $1', [user.id])
    ).rows[0].n as number;
    expect(auditBefore).toBeGreaterThanOrEqual(1); // logins are audited

    const staleToken = client.peekCookie('learn_at'); // captured BEFORE deletion
    expect(staleToken).toBeTruthy();

    const res = await client.del('/api/v1/me/account', { confirmHandle: user.handle });
    expect(res.status).toBe(204);
    expect(res.text).toBe(''); // a 204 carries no payload

    // Both session cookies are explicitly expired on the way out, so browsers
    // and proxies drop them instead of holding dead tokens.
    for (const cookie of ['learn_at=', 'learn_rt=']) {
      const line = res.headers.getSetCookie().find((c) => c.startsWith(cookie));
      expect(line, `no clearing Set-Cookie for ${cookie}`).toBeDefined();
      expect(line).toMatch(/Max-Age=0/);
    }

    // The account and everything hanging off it is gone…
    const counts = await db.query(
      `select
         (select count(*) from users where id = $1) as u,
         (select count(*) from enrollments where user_id = $1) as e,
         (select count(*) from lesson_progress where user_id = $1) as p,
         (select count(*) from refresh_tokens where user_id = $1) as t`,
      [user.id],
    );
    expect(counts.rows[0]).toEqual({ u: '0', e: '0', p: '0', t: '0' });

    // …but the audit trail SURVIVES — accountability outlives the account.
    const auditAfter = (
      await db.query('select count(*)::int as n from audit_log where actor_id = $1', [user.id])
    ).rows[0].n as number;
    expect(auditAfter).toBe(auditBefore);

    // A still-held access token is dead, and every /api/v1/me route answers it
    // the same way an anonymous caller is answered — 403 Forbidden — no matter
    // which lookup would have been the one to notice the missing row.
    const deadExport = await fetch(`${url}/api/v1/me/export`, { headers: { cookie: `learn_at=${staleToken}` } });
    expect(deadExport.status).toBe(403);
    const deadMe = await fetch(`${url}/api/v1/me`, { headers: { cookie: `learn_at=${staleToken}` } });
    expect(deadMe.status).toBe(403);

    await db.query('delete from courses where id = $1', [course.id]);
  });
});

// ---------------------------------------------------------------------------
describe('a stale access token on every /api/v1/me route', () => {
  it('is refused with the same 403 Forbidden an anonymous caller gets', async () => {
    // The stateless access cookie outlives DELETE /me/account by design (the
    // response clears cookies, not tokens). Every /me route must refuse such a
    // caller identically: one status, one body, no per-route lookup leaking a
    // 404/200/400 depending on which query notices the missing row first — and
    // no validation oracle, whatever the body.
    const user = await createUser(db);
    const client = await login(user.email, user.password);
    const staleToken = client.peekCookie('learn_at'); // captured BEFORE deletion
    expect(staleToken).toBeTruthy();
    expect((await client.del('/api/v1/me/account', { confirmHandle: user.handle })).status).toBe(204);

    const calls: [method: string, path: string, body?: unknown, contentType?: string][] = [
      ['GET', '/api/v1/me'],
      ['PATCH', '/api/v1/me', {}], // missing timezone: still no 400 for a refused caller
      ['PATCH', '/api/v1/me', { timezone: '+05:00' }], // invalid zone: same refusal
      ['GET', '/api/v1/me/profile'],
      ['PATCH', '/api/v1/me/profile', { bio: 42 }], // malformed body: same refusal
      ['PATCH', '/api/v1/me/profile', { visibility: { badges: 'private' } }], // valid body that would write: refused before touching a table
      ['GET', '/api/v1/me/courses'],
      ['GET', '/api/v1/me/activity'],
      ['GET', '/api/v1/me/heatmap'],
      ['GET', '/api/v1/me/badges'],
      ['GET', '/api/v1/me/degrees'],
      ['GET', '/api/v1/me/export'],
      // A content-type the avatar route accepts: refused before the bytes are decoded at all.
      ['PUT', '/api/v1/me/avatar', 'not-an-image', 'image/png'],
      ['DELETE', '/api/v1/me/avatar'], // nothing to remove — refused, not a silent 204
      ['DELETE', '/api/v1/me/account', { confirmHandle: user.handle }], // the old handle: refused, not a 400 mismatch
    ];
    for (const [method, path, body, contentType] of calls) {
      const res = await fetch(`${url}${path}`, {
        method,
        // No content-type without a body: an empty "application/json" body is
        // refused by the JSON parser before any handler runs.
        headers:
          body === undefined
            ? { cookie: `learn_at=${staleToken}` }
            : { cookie: `learn_at=${staleToken}`, 'content-type': contentType ?? 'application/json' },
        body: body === undefined ? undefined : typeof body === 'string' ? body : JSON.stringify(body),
      });
      expect(res.status, `${method} ${path}`).toBe(403);
      expect(await res.json(), `${method} ${path} body`).toEqual({ message: 'Forbidden' });
    }
  });
});
