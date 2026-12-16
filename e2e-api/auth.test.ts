import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient, setCookies, type ApiResponse } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import { createUser, login } from './lib/fixtures.ts';
import { startScratchInstance, uniqueSuffix, type ApiHandle } from './lib/server.ts';

// /api/v1/auth/* as the wire answers it today: exact codes, exact bodies, and
// every attribute of the session cookies. The shared harness instance serves
// everything except the rate-limit lockout, which would freeze logins from
// this IP for a minute; that runs against a private process (see the last
// block).

const url = () => inject('CONTRACT_API_URL');

let db: Pool;
beforeAll(() => {
  db = createDb(inject('CONTRACT_DB_URL'));
});
afterAll(async () => {
  await db.end();
});

/** The refresh cookie lives under Path=/api/v1/auth — read it from there. */
const refreshTokenOf = (client: ReturnType<typeof createClient>) =>
  client.peekCookie('learn_rt', '/api/v1/auth');

function cookieNamed(res: ApiResponse, name: string) {
  const found = setCookies(res).find((c) => c.name === name);
  expect(found, `Set-Cookie for ${name}`).toBeDefined();
  return found as NonNullable<typeof found>;
}

const SESSION_FLAGS = { httpOnly: true, secure: true, sameSite: 'Lax' } as const;

function expectCleared(cookie: ReturnType<typeof cookieNamed>): void {
  expect(cookie.value).toBe('');
  expect(cookie.maxAge).toBe(0);
  expect(new Date(cookie.expires as string).getTime()).toBeLessThan(Date.now());
}

describe('POST /api/v1/auth/login', () => {
  it('refuses a missing email or password before anything else', async () => {
    const client = createClient(url());
    for (const body of [{}, { email: 'x@example.invalid' }, { password: 'whatever' }]) {
      const res = await client.post('/api/v1/auth/login', body);
      expect(res.status).toBe(400);
      expect(res.json).toEqual({ message: 'email and password are required.' });
    }
  });

  it('refuses an over-long password without hashing it', async () => {
    const res = await createClient(url()).post('/api/v1/auth/login', {
      email: 'x@example.invalid',
      password: 'p'.repeat(201),
    });
    expect(res.status).toBe(400);
    expect(res.json).toEqual({ message: 'password must be at most 200 characters.' });
  });

  it('answers one identical 401 for an unknown email', async () => {
    const res = await login(createClient(url()), `ghost-${uniqueSuffix()}@example.invalid`, 'some-password-1');
    expect(res.status).toBe(401);
    expect(res.json).toEqual({ message: 'Invalid email or password.' });
  });

  it('answers the identical 401 for a wrong password on a real account', async () => {
    const user = await createUser(db);
    const res = await login(createClient(url()), user.email, 'definitely-not-the-password');
    expect(res.status).toBe(401);
    expect(res.json).toEqual({ message: 'Invalid email or password.' });
  });

  it('starts a session and sets both cookies with their exact attributes', async () => {
    const user = await createUser(db, { displayName: 'Contract Student' });

    // Uppercase in, lowercase back out: the identity is normalized.
    const res = await login(createClient(url()), user.email.toUpperCase(), user.password);

    expect(res.status).toBe(200);
    expect(res.json).toEqual({
      user: { id: user.id, email: user.email, handle: user.handle, displayName: 'Contract Student', roles: ['student'] },
    });

    const at = cookieNamed(res, 'learn_at');
    expect(at.value).not.toBe('');
    expect(at.path).toBe('/');
    expect(at.maxAge).toBe(900); // ACCESS_TOKEN_TTL_SECONDS
    expect({ httpOnly: at.httpOnly, secure: at.secure, sameSite: at.sameSite }).toEqual(SESSION_FLAGS);

    const rt = cookieNamed(res, 'learn_rt');
    expect(rt.value).not.toBe('');
    expect(rt.path).toBe('/api/v1/auth'); // scoped to the auth routes only
    expect(rt.maxAge).toBeGreaterThan(30 * 86_400 - 60); // ~REFRESH_TOKEN_TTL_DAYS, derived from the row
    expect(rt.maxAge).toBeLessThanOrEqual(30 * 86_400);
    expect({ httpOnly: rt.httpOnly, secure: rt.secure, sameSite: rt.sameSite }).toEqual(SESSION_FLAGS);
  });
});

describe('POST /api/v1/auth/refresh', () => {
  it('without a refresh cookie answers 401 "Not signed in." and clears both cookies', async () => {
    const res = await createClient(url()).post('/api/v1/auth/refresh');
    expect(res.status).toBe(401);
    expect(res.json).toEqual({ message: 'Not signed in.' });
    expectCleared(cookieNamed(res, 'learn_at'));
    expectCleared(cookieNamed(res, 'learn_rt'));
  });

  it('rotates the refresh token; replaying a spent one kills the family', async () => {
    const user = await createUser(db);
    const client = createClient(url());
    await login(client, user.email, user.password);
    const presented = refreshTokenOf(client) as string;
    expect(presented).toBeTruthy();

    const rotated = await client.post('/api/v1/auth/refresh');
    expect(rotated.status).toBe(200);
    expect(rotated.json).toEqual({
      user: { id: user.id, email: user.email, handle: user.handle, displayName: null, roles: ['student'] },
    });
    const renewed = refreshTokenOf(client);
    expect(renewed).toBeTruthy();
    expect(renewed).not.toBe(presented);

    // The spent token replays from a different client: same 401 as every
    // other dead token, both cookies cleared.
    const replay = createClient(url());
    replay.seedCookie('learn_rt', presented, '/api/v1/auth');
    const reused = await replay.post('/api/v1/auth/refresh');
    expect(reused.status).toBe(401);
    expect(reused.json).toEqual({ message: 'Your session has expired. Please sign in again.' });
    expectCleared(cookieNamed(reused, 'learn_at'));
    expectCleared(cookieNamed(reused, 'learn_rt'));

    // And the reuse revoked the WHOLE family — the rotated token is dead too.
    const rotatedToo = await client.post('/api/v1/auth/refresh');
    expect(rotatedToo.status).toBe(401);
    expect(rotatedToo.json).toEqual({ message: 'Your session has expired. Please sign in again.' });
  });

  it('answers the same 401 for a token that never existed', async () => {
    const client = createClient(url());
    client.seedCookie('learn_rt', `not-a-real-token-${uniqueSuffix()}`, '/api/v1/auth');
    const res = await client.post('/api/v1/auth/refresh');
    expect(res.status).toBe(401);
    expect(res.json).toEqual({ message: 'Your session has expired. Please sign in again.' });
  });
});

describe('POST /api/v1/auth/logout', () => {
  it('is 204 even for an anonymous caller, and clears both cookies', async () => {
    const res = await createClient(url()).post('/api/v1/auth/logout');
    expect(res.status).toBe(204);
    expect(res.text).toBe('');
    expectCleared(cookieNamed(res, 'learn_at'));
    expectCleared(cookieNamed(res, 'learn_rt'));
  });

  it('revokes the session: after logout the refresh token is dead', async () => {
    const user = await createUser(db);
    const client = createClient(url());
    await login(client, user.email, user.password);
    const presented = refreshTokenOf(client) as string;

    const res = await client.post('/api/v1/auth/logout');
    expect(res.status).toBe(204);
    expect(refreshTokenOf(client)).toBeUndefined(); // jar absorbed the clears

    const replay = createClient(url());
    replay.seedCookie('learn_rt', presented, '/api/v1/auth');
    const refreshAfterLogout = await replay.post('/api/v1/auth/refresh');
    expect(refreshAfterLogout.status).toBe(401);
    expect(refreshAfterLogout.json).toEqual({ message: 'Your session has expired. Please sign in again.' });
  });
});

describe('POST /api/v1/auth/logout-all', () => {
  it('is refused for anonymous callers with the policy 403 — and changes no cookies', async () => {
    const res = await createClient(url()).post('/api/v1/auth/logout-all');
    expect(res.status).toBe(403);
    expect(res.json).toEqual({ message: 'Forbidden' });
    expect(setCookies(res)).toEqual([]); // refused by can() before any cookie work
  });

  it('revokes every device and clears the caller\'s cookies', async () => {
    const user = await createUser(db);
    const laptop = createClient(url());
    // Distinct device labels: same-label logins supersede each other by design.
    await laptop.post('/api/v1/auth/login', { email: user.email, password: user.password, deviceLabel: 'laptop' });

    const res = await laptop.post('/api/v1/auth/logout-all');
    expect(res.status).toBe(204);
    expect(res.text).toBe('');
    expectCleared(cookieNamed(res, 'learn_at'));
    expectCleared(cookieNamed(res, 'learn_rt'));
  });

  it('revokes every family, so no device can refresh afterwards', async () => {
    const user = await createUser(db);
    const first = createClient(url());
    const second = createClient(url());
    await first.post('/api/v1/auth/login', { email: user.email, password: user.password, deviceLabel: 'one' });
    await second.post('/api/v1/auth/login', { email: user.email, password: user.password, deviceLabel: 'two' });
    const firstToken = refreshTokenOf(first) as string;
    const secondToken = refreshTokenOf(second) as string;

    expect((await first.post('/api/v1/auth/logout-all')).status).toBe(204);

    for (const token of [firstToken, secondToken]) {
      const replay = createClient(url());
      replay.seedCookie('learn_rt', token, '/api/v1/auth');
      const res = await replay.post('/api/v1/auth/refresh');
      expect(res.status).toBe(401);
      expect(res.json).toEqual({ message: 'Your session has expired. Please sign in again.' });
    }
  });
});

describe('POST /api/v1/auth/password', () => {
  it('is refused for anonymous callers with the policy 403', async () => {
    const res = await createClient(url()).post('/api/v1/auth/password', {
      currentPassword: 'whatever-123456789',
      newPassword: 'another-password-1',
    });
    expect(res.status).toBe(403);
    expect(res.json).toEqual({ message: 'Forbidden' });
  });

  it('checks the new password shape before consulting anything else', async () => {
    const user = await createUser(db, { password: 'current-password-1' });
    const client = createClient(url());
    await login(client, user.email, 'current-password-1');

    const tooShort = await client.post('/api/v1/auth/password', {
      currentPassword: 'current-password-1',
      newPassword: 'short',
    });
    expect(tooShort.status).toBe(400);
    expect(tooShort.json).toEqual({ message: 'newPassword must be at least 12 characters.' });

    const tooLong = await client.post('/api/v1/auth/password', {
      currentPassword: 'current-password-1',
      newPassword: 'n'.repeat(201),
    });
    expect(tooLong.status).toBe(400);
    expect(tooLong.json).toEqual({ message: 'newPassword must be at most 200 characters.' });

    const same = await client.post('/api/v1/auth/password', {
      currentPassword: 'current-password-1',
      newPassword: 'current-password-1',
    });
    expect(same.status).toBe(400);
    expect(same.json).toEqual({ message: 'The new password must be different from the current one.' });
  });

  it('rejects a wrong currentPassword, then rotates the password and every session', async () => {
    const user = await createUser(db, { password: 'first-password-ok' });
    const attackerWatch = createClient(url()); // a second device we expect to die
    await login(attackerWatch, user.email, 'first-password-ok');

    const client = createClient(url());
    await login(client, user.email, 'first-password-ok');

    const wrong = await client.post('/api/v1/auth/password', {
      currentPassword: 'wrong-but-long-enough',
      newPassword: 'second-password-ok',
    });
    expect(wrong.status).toBe(401);
    expect(wrong.json).toEqual({ message: 'Incorrect password.' });

    const changed = await client.post('/api/v1/auth/password', {
      currentPassword: 'first-password-ok',
      newPassword: 'second-password-ok',
    });
    expect(changed.status).toBe(204);
    expect(changed.text).toBe('');
    // The person who changed it is NOT signed out by their own action.
    const at = cookieNamed(changed, 'learn_at');
    expect(at.value).not.toBe('');
    expect(cookieNamed(changed, 'learn_rt').value).not.toBe('');

    // Every OTHER session went.
    const staleDevice = await attackerWatch.post('/api/v1/auth/refresh');
    expect(staleDevice.status).toBe(401);
    expect(staleDevice.json).toEqual({ message: 'Your session has expired. Please sign in again.' });

    // The old credential is dead and the new one works (this success also
    // resets the shared IP's failure counters — see the lockout block).
    const staleCredential = await login(createClient(url()), user.email, 'first-password-ok');
    expect(staleCredential.status).toBe(401);
    expect(staleCredential.json).toEqual({ message: 'Invalid email or password.' });

    const freshLogin = await login(createClient(url()), user.email, 'second-password-ok');
    expect(freshLogin.status).toBe(200);
  });
});

describe('POST /api/v1/auth/login — lockout (private instance)', () => {
  // The limiter is per-process in-memory keyed by client IP. Against the
  // shared harness server a lockout here would freeze EVERY later login from
  // this machine for at least a minute; on its own process that damage stays
  // home, and we still pin the wire contract: five failures, then 429 with a
  // Retry-After — even for the right password.
  let scratch: ApiHandle;
  let dbUrl: string;

  beforeAll(async () => {
    scratch = await startScratchInstance(`learn_contract_rl_${uniqueSuffix()}`);
    dbUrl = scratch.databaseUrl;
  }, 120_000);
  afterAll(async () => {
    await scratch.stop();
    const { dropDatabase } = await import('./lib/database.ts');
    await dropDatabase(dbUrl);
  });

  it('locks an IP after five failed attempts and answers 429 with Retry-After', async () => {
    const db = createDb(dbUrl);
    try {
      const user = await createUser(db);
      const client = createClient(scratch.baseUrl);

      for (let attempt = 0; attempt < 5; attempt += 1) {
        const res = await login(client, user.email, 'wrong-password-attempt');
        expect(res.status).toBe(401);
        expect(res.json).toEqual({ message: 'Invalid email or password.' });
      }

      // Sixth attempt — CORRECT credentials — is refused before any lookup.
      const locked = await login(client, user.email, user.password);
      expect(locked.status).toBe(429);
      expect(locked.json).toEqual({ message: 'Too many login attempts. Try again later.' });

      const retryAfter = Number(locked.headers.get('retry-after'));
      expect(Number.isInteger(retryAfter)).toBe(true);
      expect(retryAfter).toBeGreaterThan(0);
      expect(retryAfter).toBeLessThanOrEqual(60); // base lockout is 60s, steps=0
    } finally {
      await db.end();
    }
  });
});
