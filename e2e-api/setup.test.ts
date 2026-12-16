import { afterAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient, setCookies } from './lib/client.ts';
import { dropDatabase } from './lib/database.ts';
import { startScratchInstance, uniqueSuffix, type ApiHandle } from './lib/server.ts';

// POST /api/v1/setup — the one unauthenticated door to an admin account.
// Everything that refuses without touching state (validation 400s, wrong-token
// 401) runs against the shared instance; the claim-it-for-real lifecycle runs
// on a private instance with a private database, because claiming is exactly
// the thing no other test may do to the shared one.

const url = () => inject('CONTRACT_API_URL');

function validInput(setupToken: string) {
  const suffix = uniqueSuffix();
  return {
    setupToken,
    admin: { email: `admin-${suffix}@example.invalid`, handle: `adm-${suffix}`, password: 'setup-admin-password-1' },
    student: {
      email: `student-${suffix}@example.invalid`,
      handle: `stu-${suffix}`,
      password: 'setup-student-password-1',
    },
  };
}

interface SetupResponse {
  admin: { id: string; email: string; handle: string | null; displayName: string | null; roles: string[] };
  student: { id: string; email: string; handle: string | null; displayName: string | null; roles: string[] };
}

describe('POST /api/v1/setup — refusals that change nothing', () => {
  it('requires a JSON object body', async () => {
    // A JSON scalar is well-formed but not an object. (A non-JSON body would
    // be refused by Fastify's own parser first; this pins ours.)
    const res = await createClient(url()).post('/api/v1/setup', 'not-an-object');
    expect(res.status).toBe(400);
    expect(res.json).toEqual({ message: 'A JSON object body is required.' });
  });

  it('requires the setup token first', async () => {
    const res = await createClient(url()).post('/api/v1/setup', {});
    expect(res.status).toBe(400);
    expect(res.json).toEqual({ message: 'setupToken is required.' });
  });

  it('requires both accounts, as objects with email, handle and password', async () => {
    const token = inject('CONTRACT_SETUP_TOKEN');
    // admin is checked first...
    const noAdmin = await createClient(url()).post('/api/v1/setup', { setupToken: token });
    expect(noAdmin.status).toBe(400);
    expect(noAdmin.json).toEqual({
      message: 'admin is required and must be an object with email, handle and password.',
    });

    // ...and only then student.
    const noStudent = await createClient(url()).post('/api/v1/setup', {
      setupToken: token,
      admin: { email: 'a@example.invalid', handle: 'fine-handle', password: 'long-enough-123' },
    });
    expect(noStudent.status).toBe(400);
    expect(noStudent.json).toEqual({
      message: 'student is required and must be an object with email, handle and password.',
    });
  });

  it('validates each account field under its label', async () => {
    const token = inject('CONTRACT_SETUP_TOKEN');
    const cases: Array<[Record<string, unknown>, string]> = [
      [{ email: 'nope', handle: 'fine-handle', password: 'long-enough-123' }, 'admin.email is not a valid email address.'],
      [
        { email: 'a@example.invalid', handle: 'x', password: 'long-enough-123' },
        'admin.handle must be 2-31 characters of a-z, 0-9, hyphen or underscore, starting with a letter or digit.',
      ],
      [{ email: 'a@example.invalid', handle: 'me', password: 'long-enough-123' }, 'admin.handle "me" is reserved.'],
      [
        { email: 'a@example.invalid', handle: 'fine-handle', password: 'short' },
        'admin.password must be at least 12 characters.',
      ],
      [
        { email: 'a@example.invalid', handle: 'fine-handle', password: 'long-enough-123', displayName: 7 },
        'admin.displayName must be a string when provided.',
      ],
    ];

    for (const [account, message] of cases) {
      const res = await createClient(url()).post('/api/v1/setup', { setupToken: token, admin: account });
      expect(res.status).toBe(400);
      expect(res.json).toEqual({ message });
    }
  });

  it('answers the generic 401 for a wrong token and keeps the instance unclaimed', async () => {
    const res = await createClient(url()).post('/api/v1/setup', validInput('f'.repeat(64)));
    expect(res.status).toBe(401);
    expect(res.json).toEqual({ message: 'Invalid setup token.' });

    const status = await createClient(url()).get('/api/v1/setup');
    expect(status.json).toEqual({ bootstrapped: false });
  });
});

describe('POST /api/v1/setup — the lifecycle (private instance)', () => {
  let scratch: ApiHandle;

  afterAll(async () => {
    if (scratch) {
      await scratch.stop();
      await dropDatabase(scratch.databaseUrl);
    }
  });

  it('claims the token, creates admin and student, then is gone', async () => {
    scratch = await startScratchInstance(`learn_contract_setup_${uniqueSuffix()}`);
    const setupToken = scratch.setupToken;
    // 32 random bytes printed as unpadded base64url.
    expect(setupToken).toMatch(/^[A-Za-z0-9_-]{43}$/);

    const input = validInput(setupToken as string);
    const client = createClient(scratch.baseUrl);
    const res = await client.post('/api/v1/setup', input);

    expect(res.status).toBe(201);
    const body = res.json as SetupResponse;
    expect(Object.keys(body)).toEqual(['admin', 'student']);
    expect(body.admin).toMatchObject({ email: input.admin.email, handle: input.admin.handle, roles: ['admin'] });
    expect(body.admin.displayName).toBeNull();
    expect(body.student).toMatchObject({
      email: input.student.email,
      handle: input.student.handle,
      roles: ['student'],
    });

    // Bootstrap does NOT sign anyone in — the route comment is explicit ("no
    // session and no actor"); the new admin must use /auth/login like anyone
    // else. No Set-Cookie at all on the 201.
    expect(setCookies(res)).toEqual([]);

    // The instance now says it is claimed...
    const status = await client.get('/api/v1/setup');
    expect(status.json).toEqual({ bootstrapped: true });

    // ...and a second attempt — even with the same, previously valid payload
    // — is gone. (410 is checked before the token, so this message does not
    // depend on the rotated token the claim consumed.)
    const again = await client.post('/api/v1/setup', input);
    expect(again.status).toBe(410);
    expect(again.json).toEqual({ message: 'This instance has already been set up.' });

    // The created credentials work on the real login route.
    const login = await createClient(scratch.baseUrl).post('/api/v1/auth/login', {
      email: input.admin.email,
      password: input.admin.password,
    });
    expect(login.status).toBe(200);
  }, 60_000);
});
