import { hash } from '@node-rs/argon2';
import type { Pool } from 'pg';

import type { ApiClient, ApiResponse } from './client.ts';
import { uniqueSuffix } from './server.ts';

// Test data is inserted with plain SQL and hashed with the SAME argon2 module
// the Node API uses — nothing imported from api/, and a Go-written API has to
// pass these same fixtures on its own terms.

export interface FixtureUser {
  id: string;
  email: string;
  handle: string;
  password: string;
}

const PASSWORD = 'contract-suite-pw-1';

/**
 * Create an account directly in the database (the API has no registration
 * endpoint — invites and bootstrap are the only doors, neither useful for
 * per-test data). Every test gets unique email/handle values.
 */
export async function createUser(
  db: Pool,
  options: { roles?: string[]; password?: string; displayName?: string | null } = {},
): Promise<FixtureUser> {
  const suffix = uniqueSuffix();
  const email = `contract-${suffix}@example.invalid`;
  const handle = `c-${suffix}`.slice(0, 31);
  const password = options.password ?? PASSWORD;

  // Argon2id, default parameters: the API verifies with argon2's own verify,
  // which reads the cost from the hash string itself.
  const passwordHash = await hash(password);
  const inserted = await db.query(
    `insert into users (email, handle, password_hash, display_name)
     values ($1, $2, $3, $4)
     returning id`,
    [email, handle, passwordHash, options.displayName ?? null],
  );
  const id = inserted.rows[0].id as string;

  for (const role of options.roles ?? ['student']) {
    await db.query('insert into user_roles (user_id, role) values ($1, $2)', [id, role]);
  }
  return { id, email, handle, password };
}

/** POST /api/v1/auth/login with a fresh anonymous client unless one is given. */
export async function login(client: ApiClient, email: string, password: string): Promise<ApiResponse> {
  return client.post('/api/v1/auth/login', { email, password });
}
