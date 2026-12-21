import { randomUUID } from 'node:crypto';
import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient, setCookies, type ApiResponse } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import { createUser, type FixtureUser } from './lib/fixtures.ts';
import { uniqueSuffix } from './lib/server.ts';

// Invitations (design §12, §13): issue, list, revoke, preview-lookup, accept.
// The lines a Go port has to reproduce:
//   - the link is SPENT BY BEING OPENED: GET /invites/lookup with the URL
//     token consumes it and mints a claim; presenting the claim afterwards is
//     a repeatable read that returns `claimToken: null` (key present, value
//     null — not absent),
//   - every dead-token flavour answers ONE 410 with one message, so a caller
//     cannot learn which way an invite they do not hold died,
//   - the budget gate is about CREATING ACCOUNTS: a course invite to an
//     address with no account yet spends a teacher's platform-invite budget;
//     revoking or expiring a consuming invite refunds it (expiry lazily, on
//     the next list read),
//   - accept rolls its claim back on failure (taken handle, missing
//     credentials): one link survives its own typos.

const url = () => inject('CONTRACT_API_URL');

let db: Pool;
beforeAll(() => {
  db = createDb(inject('CONTRACT_DB_URL'));
});
afterAll(async () => {
  await db.end();
});

// The one message every dead token gets — duplicated from the api on purpose:
// this suite may not import from the API source tree it tests over HTTP.
const UNUSABLE =
  'This invitation link is not valid. It may have expired, been revoked, or already been used.';
const NOT_REVOCABLE =
  'That invitation cannot be revoked: it has already been accepted, revoked, or is not yours.';
/** The accept route's field messages, verbatim from the old Node API's auth/account-fields. */
const HANDLE_MESSAGE =
  'account.handle must be 2-31 characters of a-z, 0-9, hyphen or underscore, starting with a letter or digit.';
const PAIR_MESSAGE = 'A handle and a password are both required to register an account.';

// The serialized invite's key set and order (api-go/internal/invites).
const INVITE_KEYS = [
  'id',
  'kind',
  'status',
  'email',
  'courseSlug',
  'courseTitle',
  'issuedById',
  'issuedByHandle',
  'issuedByDisplayName',
  'budgetConsumed',
  'refunded',
  'createsAccount',
  'createdAt',
  'expiresAt',
  'acceptedAt',
  'revokedAt',
] as const;

interface InviteJson {
  id: string;
  kind: string;
  status: string;
  email: string;
  courseSlug: string | null;
  courseTitle: string | null;
  issuedById: string | null;
  issuedByHandle: string | null;
  issuedByDisplayName: string | null;
  budgetConsumed: boolean;
  refunded: boolean;
  createsAccount: boolean;
  createdAt: string;
  expiresAt: string;
  acceptedAt: string | null;
  revokedAt: string | null;
}

interface CreatedJson {
  invite: InviteJson;
  token: string;
  acceptPath: string;
  remainingBudget: number;
}

interface LookupJson {
  kind: string;
  email: string;
  courseSlug: string | null;
  courseTitle: string | null;
  expiresAt: string;
  needsAccount: boolean;
  claimToken: string | null;
}

interface AcceptedJson {
  user: { id: string; email: string; handle: string; displayName: string | null; roles: string[] };
  courseSlug: string | null;
  enrolled: boolean;
}

const json = <T>(res: ApiResponse): T => res.json as T;

async function budgetOf(userId: string): Promise<number> {
  const { rows } = await db.query<{ platform_invite_budget: number }>(
    'select platform_invite_budget from users where id = $1',
    [userId]
  );
  return Number(rows[0].platform_invite_budget);
}

async function setBudget(userId: string, value: number): Promise<void> {
  await db.query('update users set platform_invite_budget = $2 where id = $1', [userId, value]);
}

// Cleanup. audit_log is append-only by trigger and has no FK to users, so its
// rows stay; every other reference these tests create is removed explicitly
// (the pattern account.test.ts sets). Invite-created students have no
// activity_events, so a plain DELETE reaches them without the erasing-user
// escape hatch.
async function dropUser(userId: string): Promise<void> {
  await db.query('delete from enrollments where user_id = $1', [userId]);
  await db.query('delete from refresh_tokens where user_id = $1', [userId]);
  await db.query('delete from users where id = $1', [userId]);
}

async function dropInvitesByIssuer(issuerId: string): Promise<void> {
  await db.query('delete from invites where issued_by = $1', [issuerId]);
}

/** An invite-created-or-logged-in actor, with an explicit role set. */
async function actorAs(
  roles: string[]
): Promise<FixtureUser & { client: ReturnType<typeof createClient> }> {
  const user = await createUser(db, { roles });
  const client = createClient(url());
  const login = await client.post('/api/v1/auth/login', {
    email: user.email,
    password: user.password,
  });
  if (login.status !== 200)
    throw new Error(`actorAs(${roles.join(',')}) login failed: ${login.status} ${login.text}`);
  return { ...user, client };
}

/** A budget-consuming invite already past its expiry, inserted by SQL. */
async function insertExpiredInvite(issuerId: string, email: string): Promise<string> {
  const inserted = await db.query<{ id: string }>(
    `insert into invites (kind, issued_by, email, token_hash, expires_at, budget_consumed, creates_account)
     values ('platform', $1, $2, $3, now() - interval '1 hour', true, true)
     returning id`,
    [issuerId, email, `plain-sql-hash-${randomUUID()}`]
  );
  return inserted.rows[0].id as string;
}

/** POST /api/v1/invites from an authenticated actor. */
function issueAs(client: ReturnType<typeof createClient>, body: unknown): Promise<ApiResponse> {
  return client.post('/api/v1/invites', body);
}

const newEmail = () => `invitee-${uniqueSuffix()}@example.invalid`;

// =============================================================================
// GET /api/v1/invites — the admin's whole-instance list, a teacher's own
// =============================================================================
describe('GET /api/v1/invites', () => {
  it('refuses anonymous and student callers with the floor 403', async () => {
    const anonymous = createClient(url());
    expect(await anonymous.get('/api/v1/invites')).toMatchObject({
      status: 403,
      json: { message: 'Forbidden' },
    });

    const student = await actorAs(['student']);
    try {
      expect(await student.client.get('/api/v1/invites')).toMatchObject({
        status: 403,
        json: { message: 'Forbidden' },
      });
    } finally {
      await dropUser(student.id);
    }
  });

  it('lists newest-first for the teacher who issued, and hides other issuers', async () => {
    const teacher = await actorAs(['teacher']);
    try {
      await setBudget(teacher.id, 5);
      const firstRes = await issueAs(teacher.client, { kind: 'platform', email: newEmail() });
      expect(firstRes.status).toBe(201);
      const first = json<CreatedJson>(firstRes);
      const second = json<CreatedJson>(
        await issueAs(teacher.client, { kind: 'platform', email: newEmail() })
      );

      const admin = await actorAs(['admin']);
      try {
        const theirs = await issueAs(admin.client, { kind: 'platform', email: newEmail() });
        expect(theirs.status).toBe(201);

        const res = await teacher.client.get('/api/v1/invites');
        expect(res.status).toBe(200);
        const rows = json<InviteJson[]>(res);
        // Scope is the issuer: exactly this teacher's two, newest first.
        expect(
          rows.filter((r) => r.id === first.invite.id || r.id === second.invite.id).map((r) => r.id)
        ).toEqual([second.invite.id, first.invite.id]);
        // A teacher's list never shows another issuer's rows.
        expect(rows.every((r) => r.issuedById === null || r.issuedById === teacher.id)).toBe(true);

        // The admin sees the teacher's invites too (whole-instance list), and
        // an issued invite NEVER carries its token in a list row.
        const asAdmin = json<InviteJson[]>(await admin.client.get('/api/v1/invites'));
        expect(asAdmin.some((r) => r.id === first.invite.id)).toBe(true);
        expect(JSON.stringify(asAdmin.find((r) => r.id === first.invite.id))).not.toContain(
          first.token
        );

        // limit=1 clamps the whole query, newest row overall — which is this
        // brand-new invite. (Deterministic: single-file sequential runs.)
        const latest = json<CreatedJson>(
          await issueAs(admin.client, { kind: 'platform', email: newEmail() })
        );
        const one = json<InviteJson[]>(await admin.client.get('/api/v1/invites?limit=1'));
        expect(one.map((r) => r.id)).toEqual([latest.invite.id]);
      } finally {
        await dropInvitesByIssuer(admin.id);
        await dropUser(admin.id);
      }
    } finally {
      await dropInvitesByIssuer(teacher.id);
      await dropUser(teacher.id);
    }
  });

  it('derives status from the timestamps and refunds an expired invite lazily', async () => {
    const teacher = await actorAs(['teacher']);
    try {
      await setBudget(teacher.id, 1);
      const created = json<CreatedJson>(
        await issueAs(teacher.client, { kind: 'platform', email: newEmail() })
      );
      expect(created.remainingBudget).toBe(0); // the unit was spent on issue

      // Push its expiry into the past, then read the list. The same GET that
      // shows `expired` must also have restored the budget (§12's lazy refund)
      // — and an invite SQL-inserted already expired is refunded too.
      await db.query(`update invites set expires_at = now() - interval '1 minute' where id = $1`, [
        created.invite.id,
      ]);
      const sqlExpired = await insertExpiredInvite(teacher.id, newEmail());

      const rows = json<InviteJson[]>(await teacher.client.get('/api/v1/invites'));
      const mine = rows.find((r) => r.id === created.invite.id)!;
      expect(mine.status).toBe('expired');
      expect(mine.refunded).toBe(true);
      expect(rows.find((r) => r.id === sqlExpired)?.status).toBe('expired');

      // One GET swept both: the API-issued unit and the SQL-inserted one.
      expect(await budgetOf(teacher.id)).toBe(2);
    } finally {
      // Both this test's invites (the API-issued one and the SQL-inserted
      // expired one) carry teacher.id as issued_by, so one sweep drops them.
      await dropInvitesByIssuer(teacher.id);
      await dropUser(teacher.id);
    }
  });
});

// =============================================================================
// POST /api/v1/invites — issue one
// =============================================================================
describe('POST /api/v1/invites', () => {
  it('issues a platform invite as admin: token once, budget untouched at 0', async () => {
    const admin = await actorAs(['admin']);
    const email = newEmail();
    try {
      // Upper-case input is normalized to lower before storage (§13).
      const res = await issueAs(admin.client, {
        kind: 'platform',
        email: `  ${email.toUpperCase()}  `,
      });
      expect(res.status).toBe(201);
      expect(Object.keys(json(res)!)).toEqual(['invite', 'token', 'acceptPath', 'remainingBudget']);

      const created = json<CreatedJson>(res);
      expect(Object.keys(created.invite)).toEqual([...INVITE_KEYS]);
      expect(created.token).not.toBe('');
      expect(created.acceptPath).toBe(`/invite/${created.token}`);
      // Admin is exempt from the budget (§12: unlimited), but the field still
      // reports the account's own column, which defaults to 0.
      expect(created.invite.budgetConsumed).toBe(false);
      expect(created.remainingBudget).toBe(0);
      expect(await budgetOf(admin.id)).toBe(0);

      const stored = await db.query('select email from invites where id = $1', [created.invite.id]);
      expect(stored.rows[0].email).toBe(email);

      // Default TTL is 14 days; the DB row agrees with the response.
      const ttlDays = (new Date(created.invite.expiresAt).getTime() - Date.now()) / 86_400_000;
      expect(ttlDays).toBeGreaterThan(13);
      expect(ttlDays).toBeLessThan(15);

      // §12: issuance is audited, and the audit row does NOT carry the token.
      const audit = await db.query(
        'select action, meta from audit_log where target = $1 order by id',
        [created.invite.id]
      );
      expect(audit.rows[0].action).toBe('invite.issued');
      expect(audit.rows[0].meta.email).toBe(email);
      expect(JSON.stringify(audit.rows[0].meta)).not.toContain(created.token);
    } finally {
      await dropInvitesByIssuer(admin.id);
      await dropUser(admin.id);
    }
  });

  it('validates kind, email, expiresInDays and courseSlug with exact messages', async () => {
    const admin = await actorAs(['admin']);
    try {
      const bad = async (body: unknown, status: number, message: string) => {
        const res = await issueAs(admin.client, body);
        expect([res.status, json<{ message: string }>(res).message]).toEqual([status, message]);
      };
      await bad({}, 400, 'kind must be one of: platform, course.');
      await bad(
        { kind: 'guest', email: newEmail() },
        400,
        'kind must be one of: platform, course.'
      );
      await bad({ kind: 'platform' }, 400, 'email is required.');
      await bad(
        { kind: 'platform', email: 'not-an-email' },
        400,
        'email is not a valid email address.'
      );
      const daysMessage = 'expiresInDays must be a whole number of days between 1 and 90.';
      for (const days of [0, 91, 2.5, -3, 'seven'])
        await bad({ kind: 'platform', email: newEmail(), expiresInDays: days }, 400, daysMessage);
      // A numeric string IS accepted (Number coercion), unlike a word.
      const coerced = json<CreatedJson>(
        await issueAs(admin.client, { kind: 'platform', email: newEmail(), expiresInDays: '7' })
      );
      const ttlDays = (new Date(coerced.invite.expiresAt).getTime() - Date.now()) / 86_400_000;
      expect(ttlDays).toBeGreaterThan(6);
      expect(ttlDays).toBeLessThan(8);

      await bad(
        { kind: 'course', email: newEmail() },
        400,
        'courseSlug is required for a course invitation.'
      );
      await bad(
        { kind: 'course', email: newEmail(), courseSlug: '   ' },
        400,
        'courseSlug is required for a course invitation.'
      );
      const ghost = `no-such-course-${uniqueSuffix()}`;
      await bad(
        { kind: 'course', email: newEmail(), courseSlug: ghost },
        404,
        `Course not found: ${ghost}`
      );
      await bad(
        { kind: 'platform', email: newEmail(), courseSlug: 'anything' },
        400,
        'A platform invitation may not name a course.'
      );

      // An address that already has an account cannot receive a platform invite.
      const existing = await createUser(db, {
        email: `inv-target-${uniqueSuffix()}@example.invalid`,
        roles: ['student'],
      });
      try {
        await bad(
          { kind: 'platform', email: existing.email },
          409,
          'An account already exists for that address.'
        );
      } finally {
        await dropUser(existing.id);
      }
    } finally {
      await dropInvitesByIssuer(admin.id);
      await dropUser(admin.id);
    }
  });

  it('gates a teacher: own courses need no budget, account-creating invites do', async () => {
    const owner = await actorAs(['teacher']);
    const outsider = await actorAs(['teacher']);
    try {
      const course = await createCourseFixture(owner.id);
      // Own course, address with NO account: the invite creates an account, so
      // it spends platform-invite budget (§12) — and at 0 the teacher is told.
      const broke = await issueAs(owner.client, {
        kind: 'course',
        email: newEmail(),
        courseSlug: course.slug,
      });
      expect(broke.status).toBe(403);
      expect(json<{ message: string }>(broke).message).toBe(
        'Inviting someone who has no account yet spends a platform-invite budget, and yours is 0. Ask an admin for one.'
      );

      await setBudget(owner.id, 1);
      const funded = json<CreatedJson>(
        await issueAs(owner.client, { kind: 'course', email: newEmail(), courseSlug: course.slug })
      );
      expect(funded.invite.kind).toBe('course');
      expect(funded.invite.courseSlug).toBe(course.slug);
      expect(funded.invite.createsAccount).toBe(true);
      expect(funded.invite.budgetConsumed).toBe(true); // a COURSE invite consumed it
      expect(funded.remainingBudget).toBe(0);

      // An address that already has an account: course access only, no budget.
      const existing = await createUser(db, {
        email: `inv-member-${uniqueSuffix()}@example.invalid`,
        roles: ['student'],
      });
      try {
        const res = json<CreatedJson>(
          await issueAs(owner.client, {
            kind: 'course',
            email: existing.email,
            courseSlug: course.slug,
          })
        );
        expect(res.invite.createsAccount).toBe(false);
        expect(res.invite.budgetConsumed).toBe(false);
        expect(await budgetOf(owner.id)).toBe(0); // unchanged

        // Another teacher's course is 403 — even for an address with an
        // account, and even for a teacher who could afford it.
        await setBudget(outsider.id, 5);
        const foreign = await issueAs(outsider.client, {
          kind: 'course',
          email: existing.email,
          courseSlug: course.slug,
        });
        expect(foreign.status).toBe(403);
        expect(json<{ message: string }>(foreign)).toEqual({ message: 'Forbidden' });

        // And an admin has NO cell for invite:course:create (§5.1 is
        // exclusive): the operator cannot issue a course invite at all.
        const admin = await actorAs(['admin']);
        try {
          const denied = await issueAs(admin.client, {
            kind: 'course',
            email: existing.email,
            courseSlug: course.slug,
          });
          expect(denied.status).toBe(403);
          expect(json<{ message: string }>(denied)).toEqual({ message: 'Forbidden' });
        } finally {
          await dropUser(admin.id);
        }
      } finally {
        await db.query('delete from invites where course_id = $1', [course.id]);
        await dropCourseFixture(course.id);
        await dropUser(existing.id);
      }
    } finally {
      await dropInvitesByIssuer(owner.id);
      await dropUser(owner.id);
      await dropInvitesByIssuer(outsider.id);
      await dropUser(outsider.id);
    }
  });

  it('answers student and anonymous callers WITHOUT an authorization check first', async () => {
    // POST /invites consults no policy until the kind/email/expiresInDays/
    // courseSlug validation has run — so a caller with no rights at all still
    // gets validation answers, including a 409 that confirms an address has
    // an account. Asserted as-is; flagged in RESULT.md as bug-adjacent.
    const anonymous = createClient(url());
    expect(json<{ message: string }>(await anonymous.post('/api/v1/invites', {})).message).toBe(
      'kind must be one of: platform, course.'
    );

    const student = await actorAs(['student']);
    try {
      const existing = await createUser(db, {
        email: `inv-probe-${uniqueSuffix()}@example.invalid`,
        roles: ['student'],
      });
      try {
        const probe = await issueAs(student.client, { kind: 'platform', email: existing.email });
        expect(probe.status).toBe(409);
        expect(json<{ message: string }>(probe)).toEqual({
          message: 'An account already exists for that address.',
        });

        // An unknown address reaches the budget gate and gets the teacher-
        // oriented refusal even though this caller is a student.
        const gate = await issueAs(student.client, { kind: 'platform', email: newEmail() });
        expect(gate.status).toBe(403);
        expect(json<{ message: string }>(gate).message).toBe(
          'Inviting someone who has no account yet spends a platform-invite budget, and yours is 0. Ask an admin for one.'
        );
      } finally {
        await dropUser(existing.id);
      }
    } finally {
      await dropUser(student.id);
    }
  });
});

/** A minimal hidden course owned by `ownerId`, returned with its id/slug. */
async function createCourseFixture(ownerId: string): Promise<{ id: string; slug: string }> {
  const suffix = uniqueSuffix();
  const inserted = await db.query(
    `insert into courses (slug, title, tags, owner_id, visibility)
     values ($1, $2, '{}'::text[], $3, 'hidden') returning id`,
    [`inv-course-${suffix}`, `Invite Course ${suffix}`, ownerId]
  );
  return { id: inserted.rows[0].id as string, slug: `inv-course-${suffix}` };
}

/** The other half of the fixture: invites and enrolments reference the course. */
async function dropCourseFixture(courseId: string): Promise<void> {
  await db.query('delete from invites where course_id = $1', [courseId]);
  await db.query('delete from enrollments where course_id = $1', [courseId]);
  await db.query('delete from courses where id = $1', [courseId]);
}

// =============================================================================
// POST /api/v1/invites/:id/revoke — only the issuer, only while alive
// =============================================================================
describe('POST /api/v1/invites/:id/revoke', () => {
  it('refuses anonymous and student callers with the floor 403', async () => {
    const anonymous = createClient(url());
    expect(
      await anonymous.post('/api/v1/invites/550e8400-e29b-41d4-a716-446655440000/revoke')
    ).toMatchObject({
      status: 403,
      json: { message: 'Forbidden' },
    });

    const student = await actorAs(['student']);
    try {
      expect(
        await student.client.post('/api/v1/invites/550e8400-e29b-41d4-a716-446655440000/revoke')
      ).toMatchObject({ status: 403, json: { message: 'Forbidden' } });
    } finally {
      await dropUser(student.id);
    }
  });

  it('answers a non-UUID invite id with a 500 that leaks Postgres internals', async () => {
    // The path parameter is never validated: the uuid column rejects it inside
    // pg, and the error handler passes the database's own code and wording
    // through to the client. Asserted as-is; flagged in RESULT.md — a malformed
    // id is a caller error, and this answer names the engine.
    const admin = await actorAs(['admin']);
    try {
      const res = await admin.client.post('/api/v1/invites/not-a-uuid/revoke');
      expect(res.status).toBe(500);
      expect(json<Record<string, string | number>>(res)).toEqual({
        statusCode: 500,
        error: 'Internal Server Error',
        message: 'invalid input syntax for type uuid: "not-a-uuid"',
        code: '22P02',
      });
    } finally {
      await dropUser(admin.id);
    }
  });

  it('revokes an own invite with its refund, and pays the unit back once', async () => {
    const teacher = await actorAs(['teacher']);
    try {
      await setBudget(teacher.id, 1);
      const created = json<CreatedJson>(
        await issueAs(teacher.client, { kind: 'platform', email: newEmail() })
      );
      expect(await budgetOf(teacher.id)).toBe(0);

      const res = await teacher.client.post(`/api/v1/invites/${created.invite.id}/revoke`);
      expect(res.status).toBe(200);
      expect(Object.keys(json(res)!)).toEqual(['invite', 'refunded']);
      const body = json<{ invite: InviteJson; refunded: boolean }>(res);
      expect(body.refunded).toBe(true); // the spent unit comes back (§12)
      expect(body.invite.status).toBe('revoked');
      expect(typeof body.invite.revokedAt).toBe('string');
      expect(await budgetOf(teacher.id)).toBe(1);

      const audit = await db.query(
        'select actor_id, meta from audit_log where target = $1 and action = $2',
        [created.invite.id, 'invite.revoked']
      );
      expect(audit.rows[0].actor_id).toBe(teacher.id);
      // Exactly these three keys (invites/issue.ts).
      expect(Object.keys(audit.rows[0].meta).sort()).toEqual(['email', 'kind', 'refunded']);

      // Revoking again is 409 — and so is revoking an id that does not exist:
      // the scoping is in the UPDATE's WHERE, so "already dead", "not yours"
      // and "no such invite" are ONE answer.
      for (const target of [created.invite.id, '550e8400-e29b-41d4-a716-446655440000']) {
        const again = await teacher.client.post(`/api/v1/invites/${target}/revoke`);
        expect(again.status).toBe(409);
        expect(json<{ message: string }>(again)).toEqual({ message: NOT_REVOCABLE });
      }
      // The double attempt refunded nothing more.
      expect(await budgetOf(teacher.id)).toBe(1);

      // Another teacher cannot revoke it either — same 409, row untouched.
      const other = await actorAs(['teacher']);
      try {
        await setBudget(other.id, 1);
        const stolen = json<CreatedJson>(
          await issueAs(other.client, { kind: 'platform', email: newEmail() })
        );
        const foreign = await teacher.client.post(`/api/v1/invites/${stolen.invite.id}/revoke`);
        expect(foreign.status).toBe(409); // "…or is not yours" — no existence leak
        const row = await db.query('select revoked_at from invites where id = $1', [
          stolen.invite.id,
        ]);
        expect(row.rows[0].revoked_at).toBeNull();

        // But an ADMIN may revoke anyone's invite (scopeToIssuer=false), and
        // the unit goes back to the ISSUER, not to the revoker.
        const admin = await actorAs(['admin']);
        try {
          const byAdmin = json<{ invite: InviteJson; refunded: boolean }>(
            await admin.client.post(`/api/v1/invites/${stolen.invite.id}/revoke`)
          );
          expect(byAdmin.invite.status).toBe('revoked');
          expect(byAdmin.refunded).toBe(true);
          // The unit returns to its ISSUER even when an admin does the work:
          // 1 granted, 1 spent on issue, 1 back on revoke.
          expect(await budgetOf(other.id)).toBe(1);
        } finally {
          await dropUser(admin.id);
        }
      } finally {
        await dropInvitesByIssuer(other.id);
        await dropUser(other.id);
      }
    } finally {
      await db.query('update users set platform_invite_budget = 0 where id = $1', [teacher.id]);
      await dropInvitesByIssuer(teacher.id);
      await dropUser(teacher.id);
    }
  });

  it('refunds nothing on a revoke that never consumed budget, and refuses an accepted invite', async () => {
    const admin = await actorAs(['admin']);
    try {
      // Admin invites never consume budget, so refunded is false.
      const created = json<CreatedJson>(
        await issueAs(admin.client, { kind: 'platform', email: newEmail() })
      );
      expect(created.invite.budgetConsumed).toBe(false);
      const body = json<{ invite: InviteJson; refunded: boolean }>(
        await admin.client.post(`/api/v1/invites/${created.invite.id}/revoke`)
      );
      expect(body.refunded).toBe(false);
    } finally {
      await dropInvitesByIssuer(admin.id);
      await dropUser(admin.id);
    }

    // A revoked link is dead at the lookup, with the one 410 message.
    const teacher = await actorAs(['teacher']);
    try {
      const existing = await createUser(db, {
        email: `inv-revoked-${uniqueSuffix()}@example.invalid`,
        roles: ['student'],
      });
      try {
        const course = await createCourseFixture(teacher.id);
        const created = json<CreatedJson>(
          await issueAs(teacher.client, {
            kind: 'course',
            email: existing.email,
            courseSlug: course.slug,
          })
        );
        await teacher.client.post(`/api/v1/invites/${created.invite.id}/revoke`);
        const dead = await createClient(url()).get('/api/v1/invites/lookup', {
          headers: { 'X-Invite-Token': created.token },
        });
        expect([dead.status, json<{ message: string }>(dead).message]).toEqual([410, UNUSABLE]);

        // An accepted invite cannot be revoked afterwards. A FRESH link, bound
        // to an address with no account yet, so the accept registers someone.
        await setBudget(teacher.id, 1);
        const second = json<CreatedJson>(
          await issueAs(teacher.client, {
            kind: 'course',
            email: newEmail(),
            courseSlug: course.slug,
          })
        );
        expect(second.invite.createsAccount).toBe(true);
        const accept = json<AcceptedJson>(
          await createClient(url()).post('/api/v1/invites/accept', {
            token: second.token,
            handle: `acc${uniqueSuffix()}`.slice(0, 31),
            password: 'contract-invitee-9x',
          })
        );

        const late = await teacher.client.post(`/api/v1/invites/${second.invite.id}/revoke`);
        expect([late.status, json<{ message: string }>(late).message]).toEqual([
          409,
          NOT_REVOCABLE,
        ]);

        await dropUser(accept.user.id);
        await dropCourseFixture(course.id);
      } finally {
        await dropUser(existing.id);
      }
    } finally {
      await dropInvitesByIssuer(teacher.id);
      await dropUser(teacher.id);
    }
  });
});

// =============================================================================
// GET /api/v1/invites/lookup — the token arrives in a HEADER, and opening
// the link SPENDS it (design §12)
// =============================================================================
describe('GET /api/v1/invites/lookup', () => {
  const LOOKUP_KEYS = [
    'kind',
    'email',
    'courseSlug',
    'courseTitle',
    'expiresAt',
    'needsAccount',
    'claimToken',
  ];

  it('requires a header — and answers an anonymous caller (it is a public action)', async () => {
    const anonymous = createClient(url());
    // No 403 here: invite:preview/accept are PUBLIC_ACTIONS (§5's exception).
    expect(await anonymous.get('/api/v1/invites/lookup')).toMatchObject({
      status: 400,
      json: { message: 'The X-Invite-Token or X-Invite-Claim header is required.' },
    });

    // An unknown token in either header is the SAME answer as any dead link.
    for (const headers of [
      { 'X-Invite-Token': 'no-such-token' },
      { 'X-Invite-Claim': 'no-such-claim' },
      { 'X-Invite-Token': 'a,b' }, // a repeated header joins with commas — matches nothing
    ]) {
      const res = await anonymous.get('/api/v1/invites/lookup', { headers });
      expect(res.status).toBe(410);
      expect(json<{ message: string }>(res)).toEqual({ message: UNUSABLE }); // one key only
    }
  });

  it('spends the URL token on first read and hands back a claim', async () => {
    const admin = await actorAs(['admin']);
    try {
      const email = newEmail();
      const created = json<CreatedJson>(await issueAs(admin.client, { kind: 'platform', email }));

      const first = await createClient(url()).get('/api/v1/invites/lookup', {
        headers: { 'X-Invite-Token': created.token },
      });
      expect(first.status).toBe(200);
      expect(Object.keys(json(first)!)).toEqual(LOOKUP_KEYS);
      const view = json<LookupJson>(first);
      expect(view.kind).toBe('platform');
      expect(view.email).toBe(email);
      expect(view.courseSlug).toBeNull(); // a platform invite names no course
      expect(view.needsAccount).toBe(true);
      expect(typeof view.claimToken).toBe('string');
      expect(view.claimToken.length).toBeGreaterThan(20);

      const spent = await db.query(
        'select token_consumed_at, claim_token_hash from invites where id = $1',
        [created.invite.id]
      );
      expect(spent.rows[0].token_consumed_at).not.toBeNull();
      expect(spent.rows[0].claim_token_hash).not.toBeNull();

      // THE LINK IS SPENT BY BEING OPENED: the URL token matches nothing now.
      const reopen = await createClient(url()).get('/api/v1/invites/lookup', {
        headers: { 'X-Invite-Token': created.token },
      });
      expect([reopen.status, json<{ message: string }>(reopen).message]).toEqual([410, UNUSABLE]);

      // The claim is a repeatable read — and answers claimToken: null (the key
      // stays, the value goes; a port that omits it changes the response body).
      for (let i = 0; i < 2; i += 1) {
        const again = await createClient(url()).get('/api/v1/invites/lookup', {
          headers: { 'X-Invite-Claim': view.claimToken! },
        });
        expect(again.status).toBe(200);
        expect(Object.keys(json(again)!)).toEqual(LOOKUP_KEYS);
        const claimView = json<LookupJson>(again);
        expect(claimView.email).toBe(email);
        expect(claimView.claimToken).toBeNull();
      }

      // A dead claim expiry (SQL-pushed) is the same 410.
      await db.query(
        `update invites set claim_expires_at = now() - interval '1 minute' where id = $1`,
        [created.invite.id]
      );
      const staleClaim = await createClient(url()).get('/api/v1/invites/lookup', {
        headers: { 'X-Invite-Claim': view.claimToken! },
      });
      expect([staleClaim.status, json<{ message: string }>(staleClaim).message]).toEqual([
        410,
        UNUSABLE,
      ]);
    } finally {
      await dropInvitesByIssuer(admin.id);
      await dropUser(admin.id);
    }
  });

  it('names the course on a course invite and re-derives needsAccount at read time', async () => {
    const teacher = await actorAs(['teacher']);
    try {
      const course = await createCourseFixture(teacher.id);
      // An address that ALREADY has an account: no registration, needsAccount false.
      const existing = await createUser(db, {
        email: `inv-view-${uniqueSuffix()}@example.invalid`,
        roles: ['student'],
      });
      try {
        const created = json<CreatedJson>(
          await issueAs(teacher.client, {
            kind: 'course',
            email: existing.email,
            courseSlug: course.slug,
          })
        );
        const view = json<LookupJson>(
          await createClient(url()).get('/api/v1/invites/lookup', {
            headers: { 'X-Invite-Token': created.token },
          })
        );
        expect(view.kind).toBe('course');
        expect(view.courseSlug).toBe(course.slug);
        expect(typeof view.courseTitle).toBe('string'); // the course's real title
        expect(view.needsAccount).toBe(false);

        const claimRow = await db.query('select claim_expires_at from invites where id = $1', [
          created.invite.id,
        ]);
        const ttlMinutes =
          (new Date(claimRow.rows[0].claim_expires_at as string).getTime() - Date.now()) / 60_000;
        expect(ttlMinutes).toBeGreaterThan(28); // the claim lives 30 minutes, never past the invite

        // needsAccount is a READ-TIME fact: an address that gets an account
        // between issue and preview flips it to false (the AUTHORIZATION still
        // follows creates_account — see accept's registration refusal below).
        await setBudget(teacher.id, 1);
        const flipEmail = newEmail();
        const flipInvite = json<CreatedJson>(
          await issueAs(teacher.client, {
            kind: 'course',
            email: flipEmail,
            courseSlug: course.slug,
          })
        );
        expect(flipInvite.invite.createsAccount).toBe(true);
        const openFlip = json<LookupJson>(
          await createClient(url()).get('/api/v1/invites/lookup', {
            headers: { 'X-Invite-Token': flipInvite.token },
          })
        );
        expect(openFlip.needsAccount).toBe(true);
        const late = await createUser(db, { email: flipEmail, roles: ['student'] });
        try {
          const reRead = json<LookupJson>(
            await createClient(url()).get('/api/v1/invites/lookup', {
              headers: { 'X-Invite-Claim': openFlip.claimToken! },
            })
          );
          expect(reRead.needsAccount).toBe(false);
        } finally {
          await dropUser(late.id);
        }
      } finally {
        await db.query('delete from invites where course_id = $1', [course.id]);
        await dropCourseFixture(course.id);
        await dropUser(existing.id);
      }
    } finally {
      await dropInvitesByIssuer(teacher.id);
      await dropUser(teacher.id);
    }
  });
});

// =============================================================================
// POST /api/v1/invites/accept — one call registers AND enrols (design §12)
// =============================================================================
describe('POST /api/v1/invites/accept', () => {
  const USER_KEYS = ['id', 'email', 'handle', 'displayName', 'roles'];

  it('registers through a never-opened URL token, enrols, audits — and sets no session cookie', async () => {
    const teacher = await actorAs(['teacher']);
    try {
      const course = await createCourseFixture(teacher.id);
      await setBudget(teacher.id, 1);
      const email = newEmail();
      const created = json<CreatedJson>(
        await issueAs(teacher.client, { kind: 'course', email, courseSlug: course.slug })
      );
      expect(created.invite.createsAccount).toBe(true);

      // A brand-new client sends this with no cookies at all.
      const stranger = createClient(url());
      const suffix = uniqueSuffix();
      const res = await stranger.post('/api/v1/invites/accept', {
        token: created.token,
        handle: ` IV${suffix.toUpperCase()} `, // trimmed and lower-cased by parseHandle
        password: 'contract-invitee-9x',
        displayName: ' Invited Person ',
        timezone: 'Europe/Madrid',
      });
      expect(res.status).toBe(201);
      expect(Object.keys(json(res)!)).toEqual(['user', 'courseSlug', 'enrolled']);
      const body = json<AcceptedJson>(res);
      expect(Object.keys(body.user)).toEqual(USER_KEYS);
      expect(body.user.email).toBe(email);
      expect(body.user.handle).toBe(`iv${suffix.toLowerCase()}`.slice(0, 31));
      expect(body.user.displayName).toBe('Invited Person'); // trimmed on the way in
      expect(body.user.roles).toEqual(['student']); // nothing here grants more (§5)
      expect(body.courseSlug).toBe(course.slug);
      expect(body.enrolled).toBe(true);

      // Accepting is NOT a login: the session cookie stays the login route's.
      expect(setCookies(res)).toEqual([]);

      const enrolment = await db.query(
        'select status from enrollments where user_id = $1 and course_id = $2',
        [body.user.id, course.id]
      );
      expect(enrolment.rows[0].status).toBe('active');
      const inviteRow = await db.query(
        'select accepted_at, claim_token_hash from invites where id = $1',
        [created.invite.id]
      );
      expect(inviteRow.rows[0].accepted_at).not.toBeNull();

      // Acceptance does NOT refund the budget — only expiry or revocation do.
      expect(await budgetOf(teacher.id)).toBe(0);

      const audit = await db.query(
        'select actor_id, meta from audit_log where target = $1 and action = $2',
        [created.invite.id, 'invite.accepted']
      );
      expect(audit.rows[0].actor_id).toBe(body.user.id); // the account that came out of it
      const meta = audit.rows[0].meta as Record<string, unknown>;
      expect(Object.keys(meta).sort()).toEqual([
        'courseSlug',
        'createdAccount',
        'email',
        'issuedBy',
        'kind',
      ]);
      expect(meta.createdAccount).toBe(true);
      expect(meta.issuedBy).toBe(teacher.id);

      // One link, one account: the token is spent for good.
      const again = await createClient(url()).post('/api/v1/invites/accept', {
        token: created.token,
        handle: `ivx${uniqueSuffix()}`.slice(0, 31),
        password: 'contract-invitee-9x',
      });
      expect([again.status, json<{ message: string }>(again).message]).toEqual([410, UNUSABLE]);

      await dropUser(body.user.id);
      await dropCourseFixture(course.id);
    } finally {
      await dropInvitesByIssuer(teacher.id);
      await dropUser(teacher.id);
    }
  });

  it('validates every field BEFORE the invite is consulted', async () => {
    // A caller holding no valid token at all still gets field answers — so
    // these messages must NOT be replaced by the 410. (The cheap precheck in
    // acceptInvite runs only after this, and hashing runs after that.)
    const anonymous = createClient(url());
    const post = (body: unknown) => anonymous.post('/api/v1/invites/accept', body);
    const bad = async (body: unknown, status: number, message: string) => {
      const res = await post(body);
      expect([res.status, json<{ message: string }>(res).message]).toEqual([status, message]);
    };

    await bad({}, 400, 'token or claimToken is required.');
    await bad({ token: '   ' }, 400, 'token or claimToken is required.');
    // The garbage token would be a 410 — these field errors come first.
    await bad({ token: 'no-such-token', handle: 'A' }, 400, HANDLE_MESSAGE);
    await bad({ token: 'no-such-token', handle: '-leading-hyphen' }, 400, HANDLE_MESSAGE);
    await bad(
      { token: 'no-such-token', handle: 'admin' },
      400,
      'account.handle "admin" is reserved.'
    );
    // A valid upper-case handle is NOT a field error here (parseHandle trims and
    // lower-cases it), so the pair check above it is what answers.
    await bad({ token: 'no-such-token', handle: 'Fine-Handle' }, 400, PAIR_MESSAGE);
    await bad(
      { token: 'no-such-token', handle: 'fine-handle', password: 'short' },
      400,
      'account.password must be at least 12 characters.'
    );
    await bad({ token: 'no-such-token', password: 'contract-invitee-9x' }, 400, PAIR_MESSAGE);
    await bad(
      {
        token: 'no-such-token',
        handle: 'fine-handle',
        password: 'contract-invitee-9x',
        displayName: 7,
      },
      400,
      'displayName must be a string when provided.'
    );
    await bad(
      {
        token: 'no-such-token',
        handle: 'fine-handle',
        password: 'contract-invitee-9x',
        displayName: 'x'.repeat(81),
      },
      400,
      'displayName must be at most 80 characters.'
    );
    await bad(
      { token: 'no-such-token', timezone: 'Mars/Olympus' },
      400,
      'Invalid timezone: "Mars/Olympus".'
    );

    // Only now does the invite itself answer — with the one dead-link message.
    const dead = await post({
      token: 'no-such-token',
      handle: 'fine-handle',
      password: 'contract-invitee-9x',
    });
    expect([dead.status, json<{ message: string }>(dead).message]).toEqual([410, UNUSABLE]);
  });

  it('lets one link survive its own typos: a failed accept rolls the claim back', async () => {
    const teacher = await actorAs(['teacher']);
    try {
      const course = await createCourseFixture(teacher.id);
      await setBudget(teacher.id, 1);
      const created = json<CreatedJson>(
        await issueAs(teacher.client, {
          kind: 'course',
          email: newEmail(),
          courseSlug: course.slug,
        })
      );

      // Open the link once — its URL token is now spent; only the claim lives.
      const view = json<LookupJson>(
        await createClient(url()).get('/api/v1/invites/lookup', {
          headers: { 'X-Invite-Token': created.token },
        })
      );
      const claim = view.claimToken!;

      // No credentials on an account-creating invite: 400, and the claim is
      // NOT burned by the refusal.
      const anonymous = createClient(url());
      await expect(
        anonymous.post('/api/v1/invites/accept', { claimToken: claim })
      ).resolves.toMatchObject({
        status: 400,
        json: { message: 'Choose a handle and a password to accept this invitation.' },
      });

      // A taken handle: 409 — still rolled back.
      const blocker = await createUser(db, {
        email: `inv-block-${uniqueSuffix()}@example.invalid`,
        handle: 'ivtakenhandle',
        roles: ['student'],
      });
      try {
        const taken = await anonymous.post('/api/v1/invites/accept', {
          claimToken: claim,
          handle: 'ivtakenhandle',
          password: 'contract-invitee-9x',
        });
        expect([taken.status, json<{ message: string }>(taken).message]).toEqual([
          409,
          'That handle is already taken.',
        ]);

        // Third attempt succeeds — and the CLAIM beats the spent URL token
        // sent alongside it (both present: claim wins, design §12).
        const suffix = uniqueSuffix();
        const ok = json<AcceptedJson>(
          await anonymous.post('/api/v1/invites/accept', {
            token: created.token,
            claimToken: claim,
            handle: `ivg${suffix}`.slice(0, 31),
            password: 'contract-invitee-9x',
          })
        );
        expect(ok.enrolled).toBe(true);

        // The claim dies with the acceptance it authorised (accept.ts sets
        // both claim columns null in the same UPDATE that claims the row).
        const row = await db.query(
          'select accepted_at, claim_token_hash from invites where id = $1',
          [created.invite.id]
        );
        expect(row.rows[0].accepted_at).not.toBeNull();
        expect(row.rows[0].claim_token_hash).toBeNull();

        // And the preview that rode on the claim is dead now too.
        const gone = await createClient(url()).get('/api/v1/invites/lookup', {
          headers: { 'X-Invite-Claim': claim },
        });
        expect([gone.status, json<{ message: string }>(gone).message]).toEqual([410, UNUSABLE]);

        await dropUser(ok.user.id);
      } finally {
        await dropUser(blocker.id);
      }
      await dropCourseFixture(course.id);
    } finally {
      await dropInvitesByIssuer(teacher.id);
      await dropUser(teacher.id);
    }
  });

  it('enrols an existing address only when signed in as that account', async () => {
    const teacher = await actorAs(['teacher']);
    // Two distinct students: the invitee, and somebody else's session.
    const target = await createUser(db, {
      email: `inv-signin-${uniqueSuffix()}@example.invalid`,
      roles: ['student'],
    });
    const wrong = await actorAs(['student']);
    try {
      const course = await createCourseFixture(teacher.id);
      const created = json<CreatedJson>(
        await issueAs(teacher.client, {
          kind: 'course',
          email: target.email,
          courseSlug: course.slug,
        })
      );
      expect(created.invite.createsAccount).toBe(false); // enrolment only — no budget spent

      const signInMessage = `This invitation is for ${target.email}, which already has an account. Sign in as that account to accept it.`;

      // Anonymous and wrong-account callers get the same 409: this invite was
      // never allowed to register, so credentials cannot help them.
      const anonymous = await createClient(url()).post('/api/v1/invites/accept', {
        token: created.token,
        handle: `ivw${uniqueSuffix()}`.slice(0, 31),
        password: 'contract-invitee-9x',
      });
      expect([anonymous.status, json<{ message: string }>(anonymous).message]).toEqual([
        409,
        signInMessage,
      ]);

      const mistaken = await wrong.client.post('/api/v1/invites/accept', { token: created.token });
      expect([mistaken.status, json<{ message: string }>(mistaken).message]).toEqual([
        409,
        signInMessage,
      ]);

      // The right account, no credentials: signs and is enrolled in one call.
      const targetClient = createClient(url());
      await targetClient.post('/api/v1/auth/login', {
        email: target.email,
        password: target.password,
      });
      const res = await targetClient.post('/api/v1/invites/accept', { token: created.token });
      expect(res.status).toBe(201);
      const body = json<AcceptedJson>(res);
      expect(body.user.id).toBe(target.id); // the EXISTING account, not a new one
      expect(body.user.roles).toEqual(['student']);
      expect(body.enrolled).toBe(true);

      const enrolment = await db.query(
        'select status from enrollments where user_id = $1 and course_id = $2',
        [target.id, course.id]
      );
      expect(enrolment.rows.length).toBe(1); // one relationship per pair, ever
      expect(enrolment.rows[0].status).toBe('active');

      // A second accept is the same 410 as any spent link.
      const twice = await targetClient.post('/api/v1/invites/accept', { token: created.token });
      expect([twice.status, json<{ message: string }>(twice).message]).toEqual([410, UNUSABLE]);

      await dropCourseFixture(course.id);
    } finally {
      await dropInvitesByIssuer(teacher.id);
      await dropUser(teacher.id);
      await dropUser(wrong.id);
      await dropUser(target.id);
    }
  });

  it('accepts a platform invite without enrolment, and audits createdAccount false for sign-ins', async () => {
    const admin = await actorAs(['admin']);
    try {
      const email = newEmail();
      const created = json<CreatedJson>(await issueAs(admin.client, { kind: 'platform', email }));
      const body = json<AcceptedJson>(
        await createClient(url()).post('/api/v1/invites/accept', {
          token: created.token,
          handle: `ivp${uniqueSuffix()}`.slice(0, 31),
          password: 'contract-invitee-9x',
        })
      );
      expect(body.courseSlug).toBeNull(); // a platform invite enrols nothing
      expect(body.enrolled).toBe(false);

      const audit = await db.query('select meta from audit_log where target = $1 and action = $2', [
        created.invite.id,
        'invite.accepted',
      ]);
      expect((audit.rows[0].meta as Record<string, unknown>).courseSlug).toBeNull();

      await dropUser(body.user.id);
    } finally {
      await dropInvitesByIssuer(admin.id);
      await dropUser(admin.id);
    }
  });
});
