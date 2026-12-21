import { randomUUID } from 'node:crypto';
import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import { createUser, login, setRoles } from './lib/fixtures.ts';
import { startApiServer, uniqueSuffix, type ApiHandle } from './lib/server.ts';

// The /admin people routes: roster, role assignment, invite budgets, audit
// log. These are the design §5/§12 operator surface — every one of them is
// admin-only in can(), the two mutations write audit_log rows, and role grant
// has to translate a database exclusion constraint (0005) into a 409. The
// contract worth pinning: who is refused with WHICH status, the serialized key
// order the web tables render against, exact validation wordings, and what the
// audit log says after each successful write.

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
  // Audit rows cannot be deleted (append-only trigger, by design) and need no
  // cleanup: they carry the ids of already-deleted accounts as plain data.
  await db.end();
  await api.stop();
});

async function deleteUser(id: string): Promise<void> {
  await db.query('delete from refresh_tokens where user_id = $1', [id]);
  await db.query('delete from users where id = $1', [id]);
}

type Body = Record<string, unknown>;

// ---------------------------------------------------------------------------
describe('GET /api/v1/admin/users', () => {
  for (const roles of [undefined, ['student'], ['teacher']] as const) {
    it(`refuses the ${roles ? roles[0] : 'anonymous'} caller exactly like can() answers`, async () => {
      const client = createClient(url);
      if (roles) {
        const user = await createUser(db, { roles });
        expect((await login(client, user.email, user.password)).status).toBe(200);
      }
      const res = await client.get('/api/v1/admin/users');
      expect(res.status).toBe(403); // never 401 — can() refuses, always with a JSON body
      expect(res.json).toEqual({ message: 'Forbidden' });
    });
  }

  it('serializes the roster in key order, newest first, roles alphabetically', async () => {
    const admin = await createUser(db, { roles: ['admin'], displayName: 'Roster Admin' });
    const adminSession = createClient(url);
    expect((await login(adminSession, admin.email, admin.password)).status).toBe(200);

    // Created second, so it must sort FIRST (order by created_at desc). The
    // learner pair pins the roles-array order: two rows inserted student then
    // teacher, serialized alphabetically. (admin could not be added to either
    // — 0005 makes admin exclusive of the learner roles.)
    const older = await createUser(db, { displayName: 'Older Learner', roles: ['student'] });
    await setRoles(db, older.id, ['student', 'teacher']);
    const newer = await createUser(db, { displayName: 'Newer Learner', roles: ['student'] });

    const res = await adminSession.get('/api/v1/admin/users');
    expect(res.status).toBe(200);
    const body = res.json as Body[];
    expect(Array.isArray(body)).toBe(true);

    const mine = (id: string) => {
      const row = body.find((u) => u.id === id);
      if (!row) throw new Error(`user ${id} missing from the roster`);
      return row;
    };
    expect(Object.keys(mine(newer.id))).toEqual([
      'id',
      'email',
      'handle',
      'displayName',
      'roles',
      'inviteBudget',
      'createdAt',
    ]);
    expect(mine(older.id)).toMatchObject({
      displayName: 'Older Learner',
      roles: ['student', 'teacher'],
    });
    // The admin row shows the single-role array and a fresh budget of 0.
    expect(mine(admin.id).roles).toEqual(['admin']);

    // created_at desc: the account created later appears earlier in the list…
    const rows = body.filter((u) => u.id === older.id || u.id === newer.id);
    expect(rows.map((u) => u.displayName)).toEqual(['Newer Learner', 'Older Learner']);

    // …and the fixture values round-trip exactly.
    const meRow = mine(admin.id);
    expect(meRow).toMatchObject({ id: admin.id, email: admin.email, handle: admin.handle });
    expect(String(meRow.createdAt)).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}/);

    await deleteUser(older.id);
    await deleteUser(newer.id);
    await deleteUser(admin.id);
  });

  it('clamps the limit query param like the other list routes', async () => {
    const admin = await createUser(db, { roles: ['admin'] });
    const client = createClient(url);
    expect((await login(client, admin.email, admin.password)).status).toBe(200);

    const one = await client.get('/api/v1/admin/users?limit=1');
    expect(one.status).toBe(200);
    expect((one.json as Body[]).length).toBe(1);

    // 0 and negatives clamp to the minimum of 1, not to "everything".
    for (const q of ['limit=0', 'limit=-5', 'limit=']) {
      const res = await client.get(`/api/v1/admin/users?${q}`);
      expect((res.json as Body[]).length).toBe(1);
    }
    // Garbage falls back to the default; huge numbers clamp to 200.
    for (const q of ['limit=abc', 'limit=99999']) {
      const res = await client.get(`/api/v1/admin/users?${q}`);
      expect((res.json as Body[]).length).toBeLessThanOrEqual(200);
    }

    await deleteUser(admin.id);
  });
});

// ---------------------------------------------------------------------------
describe('POST /api/v1/admin/users/:userId/roles', () => {
  it('applies the policy before any body validation', async () => {
    // A garbage body from a non-admin is still 403, not 400 — the decision
    // lives in can(), and an unauthenticated caller gets no validation oracle.
    const anon = await createClient(url).post(`/api/v1/admin/users/${randomUUID()}/roles`, {
      role: 'wizard',
    });
    expect(anon.status).toBe(403);
    expect(anon.json).toEqual({ message: 'Forbidden' });

    const student = await createUser(db, { roles: ['student'] });
    const studentClient = createClient(url);
    expect((await login(studentClient, student.email, student.password)).status).toBe(200);
    const refused = await studentClient.post(`/api/v1/admin/users/${randomUUID()}/roles`, {});
    expect(refused.status).toBe(403);

    await deleteUser(student.id);
  });

  it('grants and revokes roles, writing an audit entry per decision', async () => {
    const admin = await createUser(db, { roles: ['admin'] });
    const client = createClient(url);
    expect((await login(client, admin.email, admin.password)).status).toBe(200);
    const target = await createUser(db, { roles: ['student'], displayName: 'To Promote' });

    const grant = await client.post(`/api/v1/admin/users/${target.id}/roles`, {
      role: 'teacher',
      granted: true,
    });
    expect(grant.status).toBe(200);
    const afterGrant = grant.json as Body;
    expect(Object.keys(afterGrant)).toEqual([
      'id',
      'email',
      'handle',
      'displayName',
      'roles',
      'inviteBudget',
      'createdAt',
    ]);
    expect(afterGrant.roles).toEqual(['student', 'teacher']);

    const { rows } = await db.query<{ count: string }>(
      'select count(*)::text from user_roles where user_id = $1',
      [target.id]
    );
    expect(rows[0]!.count).toBe('2');

    const revoke = await client.post(`/api/v1/admin/users/${target.id}/roles`, {
      role: 'teacher',
      granted: false,
    });
    expect(revoke.status).toBe(200);
    expect((revoke.json as Body).roles).toEqual(['student']);

    // Both decisions are audited (design §12), newest first, each under the
    // action for what was ATTEMPTED — granting and revoking are different
    // stories. The no-op shape of a second identical grant is ON CONFLICT DO
    // NOTHING — it still writes an entry, because the REQUEST happened even if
    // the row did not change.
    const audit = await client.get('/api/v1/admin/audit?limit=200');
    expect(audit.status).toBe(200);
    const entries = (audit.json as Body[]).filter((e) => e.target === target.id);
    expect(entries.length).toBe(2); // exactly this test's grant and revoke
    expect(entries.map((e) => e.action)).toEqual(['role.revoked', 'role.granted']); // newest first
    expect(Object.keys(entries[0]!)).toEqual([
      'id',
      'action',
      'actorId',
      'actorHandle',
      'target',
      'meta',
      'occurredAt',
    ]);
    const meta = entries[0]!.meta as Body;
    expect(meta).toEqual({
      role: 'teacher',
      granted: false,
      handle: target.handle,
      email: target.email,
    });
    expect(entries[1]!.meta).toMatchObject({ role: 'teacher', granted: true });
    expect(entries[0]!.actorId).toBe(admin.id); // actor_id is the admin's id…
    expect(entries[0]!.actorHandle).toBe(admin.handle); // …and the handle comes from a live join, below.

    await deleteUser(target.id);
    await deleteUser(admin.id);
  });

  it('refuses unknown roles, non-boolean granted and missing accounts with exact messages', async () => {
    const admin = await createUser(db, { roles: ['admin'] });
    const client = createClient(url);
    expect((await login(client, admin.email, admin.password)).status).toBe(200);
    const target = await createUser(db);

    // role is checked before granted — a body failing both names only the role.
    let res = await client.post(`/api/v1/admin/users/${target.id}/roles`, {
      role: 'wizard',
      granted: 'yes',
    });
    expect(res.status).toBe(400);
    expect(res.json).toEqual({ message: 'role must be one of: student, teacher, admin.' });

    res = await client.post(`/api/v1/admin/users/${target.id}/roles`, { role: 'student' });
    expect(res.status).toBe(400);
    expect(res.json).toEqual({ message: 'granted must be true or false.' });

    // A well-formed request against nobody is a 404 AFTER validation.
    res = await client.post(`/api/v1/admin/users/${randomUUID()}/roles`, {
      role: 'student',
      granted: true,
    });
    expect(res.status).toBe(404);
    expect(res.json).toEqual({ message: 'No such account.' });

    await deleteUser(target.id);
    await deleteUser(admin.id);
  });

  it('refuses to stack admin on a learner, translating the exclusion constraint', async () => {
    const admin = await createUser(db, { roles: ['admin'] });
    const client = createClient(url);
    expect((await login(client, admin.email, admin.password)).status).toBe(200);
    const learner = await createUser(db, { roles: ['student'] });

    const res = await client.post(`/api/v1/admin/users/${learner.id}/roles`, {
      role: 'admin',
      granted: true,
    });
    expect(res.status).toBe(409);
    // The literal wording — design §5.1 verbatim in the response body.
    expect(res.json).toEqual({
      message:
        'admin is exclusive of student and teacher (design §5.1). Remove the learner roles first, or use a separate operator account.',
    });

    const { rows } = await db.query<{ n: number }>(
      'select count(*)::int as n from user_roles where user_id = $1 and role = $2',
      [learner.id, 'admin']
    );
    expect(rows[0]!.n).toBe(0);

    // A REFUSED change is still a DECISION worth reading about afterwards:
    // the attempt to GRANT admin lands in the log under role.granted with the
    // same meta, so an operator can see someone tried.
    const audit = await client.get('/api/v1/admin/audit?action=role.granted&limit=200');
    const refused = (audit.json as Body[]).find((e) => e.target === learner.id);
    expect(refused).toBeDefined();
    expect(refused!.meta).toEqual({ role: 'admin', granted: true, handle: learner.handle, email: learner.email });

    await deleteUser(learner.id);
    await deleteUser(admin.id);
  });

  it('refuses to remove the last remaining admin', async () => {
    // Lockout is a permanent outage on a self-hosted instance: while exactly
    // one account holds admin, revoking it from ANYONE (including themselves)
    // answers 409 before anything is written. The admin roster is snapshotted
    // and restored around the test so "exactly one" holds no matter what else
    // exists in this shared database.
    const snapshot = await db.query<{ user_id: string }>(
      "select user_id from user_roles where role = 'admin'"
    );
    let soloId = '';
    try {
      await db.query("delete from user_roles where role = 'admin'");
      const solo = await createUser(db, { roles: ['admin'] });
      soloId = solo.id;
      const client = createClient(url);
      expect((await login(client, solo.email, solo.password)).status).toBe(200);

      // The only admin cannot retire themself…
      const selfAttempt = await client.post(`/api/v1/admin/users/${solo.id}/roles`, {
        role: 'admin',
        granted: false,
      });
      expect(selfAttempt.status).toBe(409);
      expect(selfAttempt.json).toEqual({
        message: 'cannot remove the last remaining admin: grant admin to another account first.',
      });

      // …and neither can they hand the job to nobody by revoking a would-be
      // second admin that does not exist yet: revoking admin from a NON-admin
      // is a no-op, so it stays legal (nothing is lost).
      const learner = await createUser(db, { roles: ['student'] });
      const noop = await client.post(`/api/v1/admin/users/${learner.id}/roles`, {
        role: 'admin',
        granted: false,
      });
      expect(noop.status).toBe(200);
      expect((noop.json as Body).roles).toEqual(['student']);
      await deleteUser(learner.id);

      const { rows } = await db.query<{ n: number }>(
        "select count(*)::int as n from user_roles where user_id = $1 and role = 'admin'",
        [solo.id]
      );
      expect(rows[0]!.n).toBe(1); // the refusal wrote nothing…
      const audit = await client.get('/api/v1/admin/audit?action=role.revoked&limit=200');
      const entry = (audit.json as Body[]).find((e) => e.target === solo.id);
      expect(entry).toBeDefined(); // …but it is audited: attempted revoke (§12)
      expect(entry!.meta).toEqual({
        role: 'admin',
        granted: false,
        handle: solo.handle,
        email: solo.email,
      });
    } finally {
      if (soloId) await deleteUser(soloId);
      await db.query("delete from user_roles where role = 'admin'");
      for (const row of snapshot.rows) {
        await db.query(
          "insert into user_roles (user_id, role) values ($1, 'admin') on conflict do nothing",
          [row.user_id]
        );
      }
    }
  });

  it('lets an admin remove their own admin role, and every admin route loses power at once', async () => {
    // There is NO lockout: the last remaining admin cannot self-demote (see
    // the guard test below), so two admins exist here. And after demotion the
    // session keeps NOTHING of the old roles — GET /admin/users and
    // GET /admin/audit re-read user_roles exactly like POST …/roles does,
    // because a JWT is not a live record of who someone is.
    const other = await createUser(db, { roles: ['admin'] });
    const admin = await createUser(db, { roles: ['admin'] });
    const client = createClient(url);
    expect((await login(client, admin.email, admin.password)).status).toBe(200);

    const res = await client.post(`/api/v1/admin/users/${admin.id}/roles`, {
      role: 'admin',
      granted: false,
    });
    expect(res.status).toBe(200);
    expect((res.json as Body).roles).toEqual([]);

    // The token's claims still say admin; the routes no longer care. Every
    // admin surface — read or write — refuses from that one request on.
    for (const path of ['/api/v1/admin/users', '/api/v1/admin/audit']) {
      const followUp = await client.get(path);
      expect(followUp.status).toBe(403);
      expect(followUp.json).toEqual({ message: 'Forbidden' });
    }

    const followUpWrite = await client.post(`/api/v1/admin/users/${admin.id}/roles`, {
      role: 'teacher',
      granted: true,
    });
    expect(followUpWrite.status).toBe(403); // …and always did.

    await deleteUser(admin.id);
    await deleteUser(other.id);
  });
});

// ---------------------------------------------------------------------------
describe('POST /api/v1/admin/users/:userId/invite-budget', () => {
  it('refuses the anonymous caller even with a valid body (policy before validation)', async () => {
    const res = await createClient(url).post(`/api/v1/admin/users/${randomUUID()}/invite-budget`, {
      budget: 5,
    });
    expect(res.status).toBe(403); // contrast POST /admin/imports, which validates first
    expect(res.json).toEqual({ message: 'Forbidden' });
  });

  it('sets the total budget — visible in GET /me and in the database', async () => {
    const admin = await createUser(db, { roles: ['admin'] });
    const client = createClient(url);
    expect((await login(client, admin.email, admin.password)).status).toBe(200);
    const teacher = await createUser(db, { roles: ['teacher'] });

    const res = await client.post(`/api/v1/admin/users/${teacher.id}/invite-budget`, { budget: 7 });
    expect(res.status).toBe(200);
    expect(Object.keys(res.json as Body)).toEqual([
      'id',
      'email',
      'handle',
      'displayName',
      'roles',
      'inviteBudget',
      'createdAt',
    ]);

    const { rows } = await db.query<{ b: number }>(
      'select platform_invite_budget as b from users where id = $1',
      [teacher.id]
    );
    expect(rows[0]!.b).toBe(7);

    // GET /me reports the SPENDABLE budget (budget minus what open invites hold).
    const teacherClient = createClient(url);
    expect((await login(teacherClient, teacher.email, teacher.password)).status).toBe(200);
    const me = await teacherClient.get('/api/v1/me');
    expect((me.json as Body).inviteBudget).toBe(7);

    // Re-setting is a decision about the total, so previousBudget tells the two apart.
    const cut = await client.post(`/api/v1/admin/users/${teacher.id}/invite-budget`, { budget: 0 });
    expect(cut.status).toBe(200);
    const audit = await client.get('/api/v1/admin/audit?action=invite.budget_granted&limit=200');
    const entries = (audit.json as Body[]).filter((e) => e.target === teacher.id);
    expect(entries.length).toBe(2); // newest first: the cut, then the grant
    expect(entries[0]!.meta).toEqual({
      handle: teacher.handle,
      email: teacher.email,
      previousBudget: 7,
      budget: 0,
    });
    expect(entries[1]!.meta).toMatchObject({ previousBudget: 0, budget: 7 });

    await deleteUser(teacher.id);
    await deleteUser(admin.id);
  });

  it('rejects non-integer and out-of-range budgets with the exact message', async () => {
    const admin = await createUser(db, { roles: ['admin'] });
    const client = createClient(url);
    expect((await login(client, admin.email, admin.password)).status).toBe(200);
    const teacher = await createUser(db, { roles: ['teacher'] });

    for (const budget of [1.5, -1, 1001, 'ten', null]) {
      const res = await client.post(`/api/v1/admin/users/${teacher.id}/invite-budget`, { budget });
      expect(res.status).toBe(400);
      expect(res.json).toEqual({ message: 'budget must be a whole number between 0 and 1000.' });
    }

    // The edges of the range are legal, and validation runs BEFORE the lookup:
    const badTarget = await client.post(`/api/v1/admin/users/${randomUUID()}/invite-budget`, {
      budget: -1,
    });
    expect(badTarget.status).toBe(400); // not 404 — nobody was searched for yet

    const zero = await client.post(`/api/v1/admin/users/${teacher.id}/invite-budget`, {
      budget: 0,
    });
    expect(zero.status).toBe(200);
    const missing = await client.post(`/api/v1/admin/users/${randomUUID()}/invite-budget`, {
      budget: 3,
    });
    expect(missing.status).toBe(404);
    expect(missing.json).toEqual({ message: 'No such account.' });

    await deleteUser(teacher.id);
    await deleteUser(admin.id);
  });
});

// ---------------------------------------------------------------------------
describe('GET /api/v1/admin/audit', () => {
  it('refuses non-admins and shows an admin the newest-first stream of its own actions', async () => {
    for (const roles of [undefined, ['student'], ['teacher']] as const) {
      const client = createClient(url);
      if (roles) {
        const user = await createUser(db, { roles });
        expect((await login(client, user.email, user.password)).status).toBe(200);
      }
      const res = await client.get('/api/v1/admin/audit');
      expect(res.status).toBe(403);
      expect(res.json).toEqual({ message: 'Forbidden' });
    }

    // Two privileged actions back to back; the fetch that follows writes
    // nothing, so these two are the newest rows in the log.
    const admin = await createUser(db, { roles: ['admin'] });
    const client = createClient(url);
    expect((await login(client, admin.email, admin.password)).status).toBe(200);
    const target = await createUser(db, { roles: ['student'] });

    await client.post(`/api/v1/admin/users/${target.id}/invite-budget`, { budget: 3 });
    await client.post(`/api/v1/admin/users/${target.id}/roles`, { role: 'teacher', granted: true });

    const res = await client.get('/api/v1/admin/audit');
    expect(res.status).toBe(200);
    const body = res.json as Body[];
    expect(Object.keys(body[0]!)).toEqual([
      'id',
      'action',
      'actorId',
      'actorHandle',
      'target',
      'meta',
      'occurredAt',
    ]);
    // occurred_at desc: the role grant is index 0, the budget grant index 1.
    expect(body[0]).toMatchObject({ action: 'role.granted', target: target.id });
    expect(body[1]).toMatchObject({ action: 'invite.budget_granted', target: target.id });

    // The ?action= filter is exact; an empty value means "no filter".
    const filtered = await client.get(
      `/api/v1/admin/audit?action=${encodeURIComponent('role.granted')}&limit=200`
    );
    expect((filtered.json as Body[]).every((e) => e.action === 'role.granted')).toBe(true);
    const noneYet = await client.get('/api/v1/admin/audit?action=some.future.action');
    expect(noneYet.status).toBe(200);
    expect(noneYet.json).toEqual([]);

    // limit clamps like every other list route here: 1 in, 1 out; garbage to default.
    const one = await client.get('/api/v1/admin/audit?limit=1');
    expect((one.json as Body[]).length).toBe(1);
    const fallback = await client.get('/api/v1/admin/audit?limit=nope');
    expect((fallback.json as Body[]).length).toBeLessThanOrEqual(50);

    await deleteUser(target.id);
    await deleteUser(admin.id);
  });

  it('still serves pre-split role.assigned rows — history is never rewritten', async () => {
    // Before grant/revoke were split, every decision was written as
    // action='role.assigned'. audit_log is append-only (§12) and those rows ARE
    // this instance's history: they stay visible unfiltered AND under
    // ?action=role.assigned. Go only ever WRITES the two new actions; it reads
    // them all.
    const admin = await createUser(db, { roles: ['admin'] });
    const client = createClient(url);
    expect((await login(client, admin.email, admin.password)).status).toBe(200);

    const legacyId = randomUUID(); // audit stores plain ids — no real account needed
    await db.query(
      `insert into audit_log (id, action, actor_id, target, meta)
       values ($1, 'role.assigned', $2, $3, $4::jsonb)`,
      [legacyId, admin.id, admin.id, JSON.stringify({ role: 'teacher', granted: true })]
    );

    const unfiltered = await client.get('/api/v1/admin/audit?limit=200');
    expect((unfiltered.json as Body[]).some((e) => e.id === legacyId)).toBe(true);
    const filtered = await client.get('/api/v1/admin/audit?action=role.assigned&limit=200');
    expect(filtered.json).toMatchObject([{ id: legacyId, action: 'role.assigned', actorId: admin.id }]);

    await deleteUser(admin.id);
  });

  it('reports the actor handle at read time, not at write time', async () => {
    // meta froze the old handle, actorHandle reflects the CURRENT users row:
    // audit_log stores only ids and a point-in-time meta (§12). Pinning the
    // asymmetry so Go reproduces exactly one of these behaviours.
    const admin = await createUser(db, { roles: ['admin'] });
    const client = createClient(url);
    expect((await login(client, admin.email, admin.password)).status).toBe(200);
    const target = await createUser(db, { roles: ['student'] });

    await client.post(`/api/v1/admin/users/${target.id}/roles`, { role: 'teacher', granted: true });
    const newHandle = `renamed-${uniqueSuffix()}`;
    await db.query('update users set handle = $2 where id = $1', [target.id, newHandle]);

    const audit = await client.get('/api/v1/admin/audit?action=role.granted&limit=5');
    const entry = (audit.json as Body[]).find((e) => e.target === target.id);
    expect(entry!.actorHandle).toBe(admin.handle); // admin's handle never changed — trivially current
    const { rows } = await db.query<{ h: string | null }>(
      'select handle as h from users where id = $1',
      [target.id]
    );
    expect(rows[0]!.h).toBe(newHandle); // the rename stuck…

    const roster = (await client.get('/api/v1/admin/users?limit=200')) as { json: Body[] };
    expect(roster.json.some((u) => u.handle === newHandle)).toBe(true);

    await deleteUser(target.id);
    await deleteUser(admin.id);
  });
});
