import { Pool } from 'pg';

/** A pool against the contract database for direct SQL (fixtures, probes). */
export function createDb(databaseUrl: string): Pool {
  return new Pool({ connectionString: databaseUrl, max: 5 });
}
