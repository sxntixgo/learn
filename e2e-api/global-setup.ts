import { ensureDatabase, migrate, resetSchema, withDatabase } from './lib/database.ts';
import { startApiServer, type ApiHandle } from './lib/server.ts';

// Boots ONE API instance for the whole suite (the rate limiters are per-process
// in-memory state; tests that would poison them boot private instances via
// lib/server.ts instead). The database is reset from scratch every run.

const CONTRACT_DB = 'learn_contract';

function contractDatabaseUrl(): string {
  const explicit = process.env.CONTRACT_DATABASE_URL?.trim();
  if (explicit) return explicit;
  const base = process.env.TEST_DATABASE_URL?.trim() || process.env.DATABASE_URL?.trim();
  if (!base) {
    throw new Error(
      'No database configured: set CONTRACT_DATABASE_URL, or TEST_DATABASE_URL / DATABASE_URL to derive the learn_contract database.',
    );
  }
  return withDatabase(base, CONTRACT_DB);
}

interface ProvideContext {
  provide(key: string, value: unknown): void;
}

export async function setup({ provide }: ProvideContext): Promise<() => Promise<void>> {
  const databaseUrl = contractDatabaseUrl();

  await ensureDatabase(databaseUrl);
  await resetSchema(databaseUrl);
  migrate(databaseUrl);

  const api: ApiHandle = await startApiServer({ databaseUrl });
  if (api.setupToken === null) {
    throw new Error(`the freshly migrated instance should print a setup token:\n${api.output()}`);
  }

  // Workers share this process's environment; lib/server.ts reads it back for
  // scratch databases.
  process.env.CONTRACT_DB_URL_FOR_TESTS = databaseUrl;

  provide('CONTRACT_API_URL', api.baseUrl);
  provide('CONTRACT_DB_URL', databaseUrl);
  provide('CONTRACT_SETUP_TOKEN', api.setupToken);

  return async () => {
    await api.stop();
  };
}
