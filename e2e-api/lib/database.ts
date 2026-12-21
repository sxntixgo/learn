import { spawnSync } from 'node:child_process';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { Pool } from 'pg';

// Database administration for the contract harness. Deliberately NOT reusing
// the migrate runner as a module: migrations run as a CLI (`learn-api
// migrate`), so this suite only ever needs `pg` and plain SQL, whatever the
// server is built from.

// This file lives at <repo>/e2e-api/lib/, so the repo root is two up from here.
const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');

/** The URL used to create/drop databases: same credentials, maintenance db. */
function adminUrl(url: string): string {
  const parsed = new URL(url);
  parsed.pathname = '/postgres';
  return parsed.toString();
}

/** Same credentials/host, a different database name. */
export function withDatabase(url: string, database: string): string {
  const parsed = new URL(url);
  parsed.pathname = `/${database}`;
  return parsed.toString();
}

/** Create the target database unless it already exists (concurrent-safe). */
export async function ensureDatabase(url: string): Promise<void> {
  const name = new URL(url).pathname.slice(1);
  const pool = new Pool({ connectionString: adminUrl(url), max: 1 });
  try {
    const existing = await pool.query('select 1 from pg_database where datname = $1', [name]);
    if (existing.rowCount === 0) {
      // CREATE DATABASE has no parameter form; the name comes from our own
      // constants, and quote_ident documents the escape for the record.
      const quoted = await pool.query('select quote_ident($1) as q', [name]);
      await pool.query(`create database ${quoted.rows[0].q as string}`);
    }
  } finally {
    await pool.end();
  }
}

/** Drop everything and hand back an empty `public` schema. */
export async function resetSchema(url: string): Promise<void> {
  const pool = new Pool({ connectionString: url, max: 1 });
  try {
    await pool.query('drop schema if exists public cascade');
    await pool.query('create schema public');
  } finally {
    await pool.end();
  }
}

/** Detach every session, then run `drop database if exists …`. */
async function drop(url: string): Promise<void> {
  const name = new URL(url).pathname.slice(1);
  const pool = new Pool({ connectionString: adminUrl(url), max: 1 });
  try {
    // Kick anything still attached: the private API server is stopped before
    // we get here, but a crashed earlier run may not have been.
    await pool.query('select pg_terminate_backend(pid) from pg_stat_activity where datname = $1 and pid <> pg_backend_pid()', [
      name,
    ]);
    const quoted = await pool.query('select quote_ident($1) as q', [name]);
    await pool.query(`drop database if exists ${quoted.rows[0].q as string}`);
  } finally {
    await pool.end();
  }
}

/** Drop and recreate the database outright (scratch instances). */
export async function recreateDatabase(url: string): Promise<void> {
  await drop(url);
  const name = new URL(url).pathname.slice(1);
  const pool = new Pool({ connectionString: adminUrl(url), max: 1 });
  try {
    const quoted = await pool.query('select quote_ident($1) as q', [name]);
    await pool.query(`create database ${quoted.rows[0].q as string}`);
  } finally {
    await pool.end();
  }
}

/** Drop a scratch database for good. Missing is not an error. */
export async function dropDatabase(url: string): Promise<void> {
  const name = new URL(url).pathname.slice(1);
  const existing = await new Pool({ connectionString: adminUrl(url), max: 1 }).query(
    'select 1 from pg_database where datname = $1',
    [name],
  );
  if (existing.rowCount === 0) return;
  await drop(url);
}

/**
 * Apply the migrations by running a migrate CLI (never imported). Default:
 * `api-go/bin/learn-api migrate`, built first with `npm run build:api`.
 * LEARN_MIGRATE_CMD (whitespace-split argv, run from the repo root) swaps it.
 */
export function migrate(url: string): void {
  const custom = process.env.LEARN_MIGRATE_CMD?.trim();
  const [cmd, ...args] = custom ? custom.split(/\s+/) : ['api-go/bin/learn-api', 'migrate'];
  const result = spawnSync(cmd as string, args, {
    cwd: REPO_ROOT,
    env: { ...process.env, DATABASE_URL: url },
    encoding: 'utf8',
  });
  if (result.status !== 0) {
    throw new Error(
      `migrations failed (exit ${String(result.status)}):\n${result.stdout ?? ''}${result.stderr ?? ''}`,
    );
  }
}
