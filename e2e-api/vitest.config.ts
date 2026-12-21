import { fileURLToPath } from 'node:url';

import { defineConfig } from 'vitest/config';

// The black-box contract suite (see e2e-api/README-free rationale in the plan):
// HTTP against a real spawned API, never imports from the Go API or the retired Node sources.
// `root` is pinned to the repository root so the include pattern below means
// exactly what it says regardless of how vitest resolves config-file location.
export default defineConfig({
  test: {
    root: fileURLToPath(new URL('..', import.meta.url)),
    include: ['e2e-api/**/*.test.ts'],
    // Files share one API process and one contract database.
    fileParallelism: false,
    globalSetup: [fileURLToPath(new URL('./global-setup.ts', import.meta.url))],
    testTimeout: 30_000,
    hookTimeout: 120_000,
  },
});
