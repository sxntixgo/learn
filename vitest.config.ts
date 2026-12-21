import { defineConfig } from 'vitest/config';

export default defineConfig({
  test: {
    globals: true,
    environment: 'node',
    include: ['tools/**/*.test.ts', 'spa/**/*.test.ts'],
    setupFiles: ['./vitest.setup.ts'],
    // DB-integration tests share one physical TEST_DATABASE_URL and some
    // DROP/CREATE the same tables. Running test files in parallel races those
    // against each other, so files run one at a time; tests within a file are
    // unaffected.
    fileParallelism: false,
    // Some tools checks spawn real binaries as subprocesses — deliberately, so
    // they exercise the shipped thing rather than a reimplementation of it.
    // Each spawn pays process start-up, and as the codebase grew the 5s
    // default started failing them for timing rather than for behaviour.
    //
    // Raised deliberately rather than making those tests do less. A genuinely
    // hung test still fails, just later.
    testTimeout: 30_000,
    hookTimeout: 30_000,
  },
});
