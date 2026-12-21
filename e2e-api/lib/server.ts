import { spawn, type ChildProcess } from 'node:child_process';
import { randomBytes, generateKeyPairSync } from 'node:crypto';
import net from 'node:net';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

// Booting the API under test. This talks to it the way an operator does —
// the `learn-api` binary with environment variables — never by importing its
// modules, which is what lets this suite stay independent of the server's
// implementation language.

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');

export interface ApiHandle {
  /** Origin of the running server, no trailing slash. */
  baseUrl: string;
  /** Database the instance was started against. */
  databaseUrl: string;
  /**
   * The setup token from the boot banner, or null if this instance's
   * bootstrap had already been claimed (the token is rotated and printed on
   * every boot only while unclaimed).
   */
  setupToken: string | null;
  /** Everything the process wrote to stdout/stderr so far. */
  output(): string;
  stop(): Promise<void>;
}

export interface StartOptions {
  databaseUrl: string;
  env?: Record<string, string>;
}

async function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const probe = net.createServer();
    probe.once('error', reject);
    probe.listen(0, '127.0.0.1', () => {
      const address = probe.address();
      if (address === null || typeof address === 'string') {
        probe.close();
        reject(new Error('could not bind an ephemeral port'));
        return;
      }
      const { port } = address;
      probe.close(() => resolve(port));
    });
  });
}

/** Fresh Ed25519 PEMs, so sessions never leak between instances. */
function signingKeyEnv(): Record<string, string> {
  const { privateKey, publicKey } = generateKeyPairSync('ed25519');
  return {
    AUTH_JWT_PRIVATE_KEY: privateKey.export({ type: 'pkcs8', format: 'pem' }).toString(),
    AUTH_JWT_PUBLIC_KEY: publicKey.export({ type: 'spki', format: 'pem' }).toString(),
  };
}

const BOOT_TIMEOUT_MS = 30_000;

/** The command line the harness spawns. LEARN_API_CMD overrides it. */
function apiArgv(): string[] {
  const raw = process.env.LEARN_API_CMD?.trim();
  if (!raw) return ['api-go/bin/learn-api'];
  // Shell-ish split on whitespace; quoted forms are deliberately unsupported
  // — paths with spaces do not belong in this variable.
  return raw.split(/\s+/);
}

export async function startApiServer(options: StartOptions): Promise<ApiHandle> {
  const port = await freePort();
  const [command, ...args] = apiArgv();
  const child = spawn(command as string, args, {
    cwd: REPO_ROOT,
    env: {
      ...process.env,
      DATABASE_URL: options.databaseUrl,
      API_PORT: String(port),
      // Signing keys generated per instance; an unconfigured OIDC is the
      // default posture every test that does not care expects.
      ...signingKeyEnv(),
      OIDC_ISSUER: '',
      OIDC_CLIENT_ID: '',
      OIDC_CLIENT_SECRET: '',
      OIDC_REDIRECT_URI: '',
      OIDC_NAME: '',
      ...options.env,
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });

  let output = '';
  child.stdout?.setEncoding('utf8');
  child.stderr?.setEncoding('utf8');
  child.stdout?.on('data', (chunk: string) => {
    output += chunk;
  });
  child.stderr?.on('data', (chunk: string) => {
    output += chunk;
  });

  let exitCode: number | string | null = null;
  const exited = new Promise<void>((resolve) => {
    child.once('exit', (code) => {
      exitCode = code;
      resolve();
    });
  });

  const baseUrl = `http://127.0.0.1:${port}`;
  const deadline = Date.now() + BOOT_TIMEOUT_MS;
  let healthy = false;
  while (Date.now() < deadline) {
    if (exitCode !== null) break; // fail fast: a dead process never becomes healthy
    try {
      const res = await fetch(`${baseUrl}/api/v1/health`);
      if (res.status === 200) {
        healthy = true;
        break;
      }
    } catch {
      /* not listening yet */
    }
    await new Promise((resolve) => setTimeout(resolve, 150));
  }

  const tail = () => output.split('\n').slice(-40).join('\n');
  if (exitCode !== null) {
    throw new Error(`API process exited with ${String(exitCode)} before becoming healthy.\n${tail()}`);
  }
  if (!healthy) {
    await kill(child, exited);
    throw new Error(`API did not answer /api/v1/health within ${String(BOOT_TIMEOUT_MS)}ms.\n${tail()}`);
  }

  // The banner is the only place the setup token exists (its SHA-256 is what
  // the database stores), and it must be read from OUR process: every boot
  // rotates an unclaimed token, so any other instance's printout is stale.
  const banner = /SETUP TOKEN:\s*(\S+)/.exec(output);

  return {
    baseUrl,
    databaseUrl: options.databaseUrl,
    setupToken: banner?.[1] ?? null,
    output: () => output,
    stop: async () => {
      if (exitCode !== null) return;
      await kill(child, exited);
    },
  };
}

async function kill(child: ChildProcess, exited: Promise<void>): Promise<void> {
  child.kill('SIGTERM');
  const fiveSeconds = new Promise<'timeout'>((resolve) => setTimeout(() => resolve('timeout'), 5_000));
  if ((await Promise.race([exited.then(() => 'exited' as const), fiveSeconds])) === 'timeout') {
    child.kill('SIGKILL');
    await exited;
  }
}

/**
 * A private API instance on its own freshly-migrated database. Tests that
 * mutate instance-global state (bootstrap) or per-process state (the login
 * rate limiter, which is in-memory and keyed by client IP) use these instead
 * of the shared harness instance, so they cannot poison anyone else — and no
 * file-ordering assumption hides in them.
 */
export async function startScratchInstance(databaseName: string): Promise<ApiHandle> {
  const { withDatabase, recreateDatabase, migrate } = await import('./database.ts');
  // The scratch db hangs off the contract database's server (same URL, new name).
  const contractUrl = requireContractDbUrl();
  const url = withDatabase(contractUrl, databaseName);
  await recreateDatabase(url);
  migrate(url);
  return startApiServer({ databaseUrl: url });
}

function requireContractDbUrl(): string {
  const url = process.env.CONTRACT_DB_URL_FOR_TESTS;
  if (!url) throw new Error('CONTRACT_DB_URL_FOR_TESTS is not set — run through the harness (npm run test:contract)');
  return url;
}

/** Entropy for unique emails/handles, cheap and collision-free per test. */
export function uniqueSuffix(): string {
  return randomBytes(6).toString('hex');
}
