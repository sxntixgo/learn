import { existsSync } from 'node:fs';
import { defineConfig, devices } from '@playwright/test';

// Phase 15 task 1: the Playwright harness — the foundation later tasks
// (core journeys, viewport specs, accessibility) build on. See CLAUDE.md and
// docs/plans/2026-08-15-learning-platform-plan.md's "Phase 15" section for
// what this is and isn't responsible for.
//
// Root-level `e2e/`, not an npm workspace (CLAUDE.md: the workspace list —
// spa/, tools/ — is fixed). Specs are named `*.spec.ts`, never `*.test.ts`, so
// vitest.config.ts's explicit `include` list never collects them and this
// suite never collects vitest's.
//
// Same env-loading idiom as vitest.setup.ts: no dotenv dependency, guarded
// because CI sets these directly (job-level env in .github/workflows/ci.yml)
// and has no .env file to load.
if (existsSync('.env')) {
  process.loadEnvFile('.env');
}

const TEST_DATABASE_URL = process.env.TEST_DATABASE_URL;
if (!TEST_DATABASE_URL) {
  throw new Error(
    'TEST_DATABASE_URL is not set. The Playwright harness runs the API against a seeded ' +
      'TEST database, never against DATABASE_URL/dev data — set TEST_DATABASE_URL in .env (local) or ' +
      'the job env (CI).',
  );
}

// Dedicated, non-default port so this never collides with an `npm run dev`
// instance a developer already has running on 3001. The SPA and the API share
// this one origin: api-go/bin/learn-api serves spa/dist itself.
const WEB_PORT = Number(process.env.E2E_WEB_PORT ?? 3100);
const WEB_BASE_URL = `http://127.0.0.1:${WEB_PORT}`;

const webServer = {
  command:
    // The SPA is rebuilt for every run (spa/dist is what the binary serves),
    // then migrations and the fixture seed run against TEST_DATABASE_URL, then
    // learn-api listens. E2E_API_CMD swaps the server binary if needed.
    'npm run build --workspace spa && npm run migrate && api-go/bin/learn-api e2e-seed && ' +
    `${process.env.E2E_API_CMD ?? 'api-go/bin/learn-api'}`,
  url: `${WEB_BASE_URL}/api/v1/health`,
  env: {
    DATABASE_URL: TEST_DATABASE_URL,
    API_PORT: String(WEB_PORT),
    // RELAXED FOR THE HARNESS, WHICH IS NOT THE SAME AS RELAXED IN
    // PRODUCTION. GET /api/v1/profiles/:handle is limited per address (see
    // .env.example on API_PROFILE_RATE_LIMIT for why "off" is not a value),
    // and this suite is one address: every worker arrives from 127.0.0.1, and
    // viewport.spec alone opens a profile page seven times. Unraised, the
    // suite drains the bucket mid-run and eats a lockout that cascades into
    // unrelated specs. Nothing here changes the shipped default; this value is
    // scoped to the throwaway server Playwright starts against
    // TEST_DATABASE_URL.
    API_PROFILE_RATE_LIMIT: '5000',
    // The built SPA the binary serves, resolved from the repo root this
    // command runs in.
    LEARN_WEB_DIR: 'spa/dist',
  },
  // FALSE EVERYWHERE, not just in CI. Reuse looks like a local convenience,
  // but this server's command is `migrate && e2e-seed && learn-api` — so
  // reusing a server someone left running SKIPS THE SEED. The fixtures on disk
  // then describe a database that has moved on: the single-use invite is
  // already consumed and the fixture account already registered, so
  // core-journeys fails at registration and every later step of that journey
  // fails with it. That is a false failure in a suite whose whole value is
  // that a red run means something. Paying for a rebuild each run is the
  // cheaper side of that trade.
  reuseExistingServer: false,
  timeout: 180_000,
  stdout: 'pipe' as const,
  stderr: 'pipe' as const,
};

export default defineConfig({
  testDir: './e2e',
  testMatch: '**/*.spec.ts',
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  // "No flake across three runs" (Phase 15's acceptance criterion) is a
  // property this harness has to earn by being deterministic, not a retry
  // budget that papers over the lack of one. One CI retry stays on as the
  // same kind of insurance any browser suite carries against a scheduler
  // hiccup that has nothing to do with the app; the three-runs check this
  // task was verified with counted a run as green only with retries off.
  retries: process.env.CI ? 1 : 0,
  reporter: process.env.CI ? [['line'], ['html', { open: 'never' }]] : 'list',
  use: {
    baseURL: WEB_BASE_URL,
    trace: 'retain-on-failure',
    // E2E_SCREENSHOTS=0: no failure PNGs (text-only agents read them and fail).
    screenshot: process.env.E2E_SCREENSHOTS === '0' ? 'off' : 'only-on-failure',
  },
  projects: [
    // Chromium only — task 1's explicit decision. Firefox/WebKit are not
    // installed; installing three browser engines is out of scope here.
    { name: 'chromium', use: { ...devices['Desktop Chrome'] } },
  ],
  webServer: [webServer],
});
