import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import { createUser } from './lib/fixtures.ts';

// /api/v1/me — the actor's own record. Two contracts matter most for a port:
// an anonymous caller gets the POLICY 403, never a 401 or a leaked lookup
// result; and that refusal runs BEFORE any body validation, so no caller who
// may not act here ever learns what a valid body would have looked like.

const url = () => inject('CONTRACT_API_URL');

interface MeResponse {
  id: string;
  displayName: string | null;
  handle: string | null;
  hasProfile: boolean;
  canChangePassword: boolean;
  timezone: string;
  timezoneSource: string;
  inviteBudget: number;
}

let db: Pool;
beforeAll(() => {
  db = createDb(inject('CONTRACT_DB_URL'));
});
afterAll(async () => {
  await db.end();
});

async function studentClient() {
  const user = await createUser(db, { displayName: 'Me Test' });
  const client = createClient(url());
  const login = await client.post('/api/v1/auth/login', { email: user.email, password: user.password });
  expect(login.status).toBe(200);
  return { user, client };
}

describe('GET /api/v1/me', () => {
  it('is refused for anonymous callers with the policy 403 — not a 401', async () => {
    const res = await createClient(url()).get('/api/v1/me');
    expect(res.status).toBe(403);
    expect(res.json).toEqual({ message: 'Forbidden' });
  });

  it('reports the student as the design shapes it', async () => {
    const { user, client } = await studentClient();

    const res = await client.get('/api/v1/me');
    expect(res.status).toBe(200);

    // Exact key set AND order: web reads this object field-by-field.
    const body = res.json as MeResponse;
    expect(Object.keys(body)).toEqual([
      'id',
      'displayName',
      'handle',
      'hasProfile',
      'timezone',
      'timezoneSource',
      'inviteBudget',
      'canChangePassword',
    ]);
    expect(body).toEqual({
      id: user.id,
      displayName: 'Me Test',
      handle: user.handle,
      hasProfile: true, // a student with a handle has a public profile page
      timezone: 'UTC', // design §15 fallback until one is set
      timezoneSource: 'default',
      inviteBudget: 0, // granted by nobody automatically (§12)
      canChangePassword: true, // signed in with it
    });
  });

  it('reports an operator account as having no public profile', async () => {
    const user = await createUser(db, { roles: ['admin'] });
    const client = createClient(url());
    expect((await client.post('/api/v1/auth/login', { email: user.email, password: user.password })).status).toBe(200);

    const res = await client.get('/api/v1/me');
    expect(res.status).toBe(200);
    // A handle exists — but §5.1 gives operators no public profile, so the
    // shell must not link it. This is what hasProfile is for.
    expect((res.json as MeResponse).handle).toBe(user.handle);
    expect((res.json as MeResponse).hasProfile).toBe(false);
  });
});

describe('PATCH /api/v1/me', () => {
  it('refuses callers who may not patch BEFORE validating the body', async () => {
    const anonymous = createClient(url());

    // An invalid zone on an UNAUTHENTICATED request: the caller learns only
    // that they are refused — the policy answers before the body is read.
    const invalid = await anonymous.patch('/api/v1/me', { timezone: 'Mars/Olympus' });
    expect(invalid.status).toBe(403);
    expect(invalid.json).toEqual({ message: 'Forbidden' });

    // A missing zone gets the same refusal — no validation oracle for
    // callers who could never have performed this update.
    const missing = await anonymous.patch('/api/v1/me', {});
    expect(missing.status).toBe(403);
    expect(missing.json).toEqual({ message: 'Forbidden' });

    // A VALID zone too — every body from an unauthorized caller is 403.
    const forbidden = await anonymous.patch('/api/v1/me', { timezone: 'America/Denver' });
    expect(forbidden.status).toBe(403);
    expect(forbidden.json).toEqual({ message: 'Forbidden' });
  });

  it('stores a real zone and flips the source to "set"', async () => {
    const { user, client } = await studentClient();

    const res = await client.patch('/api/v1/me', { timezone: 'America/Denver' });
    expect(res.status).toBe(200);
    expect(res.json).toEqual({
      id: user.id,
      displayName: 'Me Test',
      handle: user.handle,
      hasProfile: true,
      timezone: 'America/Denver',
      timezoneSource: 'set',
      inviteBudget: 0,
      canChangePassword: true,
    });

    // It persisted — GET now reads it back the same.
    const after = await client.get('/api/v1/me');
    expect((after.json as MeResponse).timezone).toBe('America/Denver');
    expect((after.json as MeResponse).timezoneSource).toBe('set');
  });

  it('refuses bare UTC offsets, which are not IANA zones', async () => {
    const { client } = await studentClient();
    const res = await client.patch('/api/v1/me', { timezone: '+05:00' });
    expect(res.status).toBe(400);
    expect(res.json).toEqual({
      message: 'Invalid timezone: "+05:00". Must be a real IANA time zone name (e.g. "America/Denver").',
    });
  });
});
