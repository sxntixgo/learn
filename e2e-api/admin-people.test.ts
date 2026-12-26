import { randomUUID } from 'node:crypto';
import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import { createUser, login } from './lib/fixtures.ts';
import { startApiServer, uniqueSuffix, type ApiHandle } from './lib/server.ts';

// Who has an account (gokit's accounts screen over learn's users table), who can
// register, and the audit log. All of it is for admins. The rules themselves are
// tested in gokit and in api-go/internal/auth; this pins the HTTP contract.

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
  await db.query('delete from sessions where user_id = $1', [id]);
  await db.query('delete from users where id = $1', [id]);
}

type Body = Record<string, unknown>;

// ---------------------------------------------------------------------------
describe('the admin routes for accounts', () => {
  it('are closed to everybody but admins', async () => {
    const user = await createUser(db);
    const client = createClient(url);
    expect((await login(client, user.email, user.password)).status).toBe(200);
    for (const c of [createClient(url), client]) {
      for (const res of [
        await c.get('/api/v1/admin/accounts'),
        await c.put('/api/v1/admin/accounts/registration', { open: false }),
        await c.patch(`/api/v1/admin/accounts/${user.id}`, { role: 'admin' }),
        await c.del(`/api/v1/admin/accounts/${user.id}`),
        await c.get('/api/v1/admin/audit'),
      ]) {
        expect(res).toMatchObject({ status: 403, json: { message: 'Forbidden' } });
      }
    }
    await deleteUser(user.id);
  });

  it('accept somebody who registered, change a role, turn an account off, and delete it', async () => {
    const admin = await createUser(db, { role: 'admin' });
    const client = createClient(url);
    expect((await login(client, admin.email, admin.password)).status).toBe(200);
    const user = await createUser(db, { status: 'waiting', displayName: 'Wai Ting' });
    const account = `/api/v1/admin/accounts/${user.id}`;
    const signIn = async () => (await login(createClient(url), user.email, user.password)).status;
    const find = (res: { json: unknown }) =>
      ((res.json as Body).accounts as Body[]).find((a) => a.id === user.id);

    const overview = await client.get('/api/v1/admin/accounts');
    expect(overview.status).toBe(200);
    expect(overview.json).toMatchObject({ me: admin.id, open: true, sso: false });
    expect(find(overview)).toMatchObject({ login: user.email, name: `Wai Ting (@${user.handle})`, role: 'user', status: 'waiting', sso: false });
    expect(await signIn()).toBe(403);

    expect((await client.patch(account, { status: 'active' })).json).toMatchObject({ status: 'active' });
    expect(await signIn()).toBe(200);
    expect((await client.patch(account, { role: 'admin' })).json).toMatchObject({ role: 'admin' });
    expect((await client.patch(account, { status: 'off' })).json).toMatchObject({ status: 'off' });
    expect(await signIn()).toBe(403);
    expect(await client.patch(account, { role: 'teacher' })).toMatchObject({ status: 400, json: { error: expect.any(String) } });
    // Their own account is somebody else's to change.
    expect((await client.patch(`/api/v1/admin/accounts/${admin.id}`, { role: 'user' })).status).toBe(409);

    expect((await client.del(account)).status).toBe(204);
    expect((await client.del(account)).status).toBe(404);
    expect(await signIn()).toBe(401);
    await deleteUser(admin.id);
  });
});

// ---------------------------------------------------------------------------
describe('GET /api/v1/admin/audit', () => {
  it('shows the newest entry first, by action and up to a limit', async () => {
    const admin = await createUser(db, { role: 'admin' });
    const client = createClient(url);
    expect((await login(client, admin.email, admin.password)).status).toBe(200);
    const target = await createUser(db);
    for (const role of ['admin', 'user']) {
      expect((await client.patch(`/api/v1/admin/accounts/${target.id}`, { role })).status).toBe(200);
    }

    const all = ((await client.get('/api/v1/admin/audit?limit=200')).json as Body[]).filter((e) => e.actorId === admin.id && e.action !== 'auth.login');
    expect(Object.keys(all[0]!)).toEqual(['id', 'action', 'actorId', 'actorHandle', 'target', 'meta', 'occurredAt']);
    expect(all).toHaveLength(2);
    expect(String(all[0]!.occurredAt) >= String(all[1]!.occurredAt)).toBe(true);
    const action = String(all[0]!.action);
    const filtered = (await client.get(`/api/v1/admin/audit?action=${action}&limit=200`)).json as Body[];
    expect(filtered.length).toBeGreaterThan(0);
    expect(filtered.every((e) => e.action === action)).toBe(true);
    expect((await client.get('/api/v1/admin/audit?action=some.future.action')).json).toEqual([]);
    expect((await client.get('/api/v1/admin/audit?limit=1')).json).toHaveLength(1);
    expect(((await client.get('/api/v1/admin/audit?limit=nope')).json as Body[]).length).toBeLessThanOrEqual(50);

    // The name is the actor's name now, not the one they had.
    const handle = `renamed-${uniqueSuffix()}`;
    await db.query('update users set handle = $2 where id = $1', [admin.id, handle]);
    const renamed = (await client.get('/api/v1/admin/audit?limit=200')).json as Body[];
    expect(renamed.find((e) => e.id === all[0]!.id)!.actorHandle).toBe(handle);
    await deleteUser(target.id);
    await deleteUser(admin.id);
  });

  it('still serves entries of actions that no longer exist — history is never rewritten', async () => {
    const admin = await createUser(db, { role: 'admin' });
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
});
