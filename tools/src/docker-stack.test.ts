import { execFileSync } from 'node:child_process';
import { readFileSync, statSync } from 'node:fs';
import * as path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, it, expect } from 'vitest';
import { parse as parseYaml } from 'yaml';

/**
 * THE DOCKER STACK, as far as it can be checked without Docker.
 *
 * Docker is not available in this dev container (CLAUDE.md), so `docker
 * compose up` has to be confirmed on the WSL host and this file cannot make
 * it. What it can do is check the things that are decidable from the files
 * themselves — and the reason it exists is that when those were finally
 * checked, back when the stack was two Node images plus a web container, the
 * stack turned out never to have been built by anybody (a Dockerfile that
 * forgot to copy the application itself; `npm ci --omit=dev` next to a build
 * that type-checks; a healthcheck shelling out to a curl that was not in the
 * base image).
 *
 * The stack is now one Go image serving its own embedded SPA, which retires
 * most of those failure modes — and this file follows it:
 *
 *  - every compose service must point at a Dockerfile that EXISTS (the two
 *    Node Dockerfiles are gone; a leftover reference fails right here);
 *  - the SPA build inside api-go.Dockerfile still has to see its sources,
 *    dev-installed dependencies, and the tree .dockerignore is allowed to
 *    trim — checked against `git ls-files`, not against a list written here;
 *  - everything the API binary reads at runtime must be EMBEDDED or installed
 *    in the image: migrations via go:embed, git via apk. A COPY that quietly
 *    drops back to "reads schemas/ off disk" is exactly the old bug class.
 *
 * A GREEN RUN HERE IS NOT A GREEN `docker compose up`. It means the stack no
 * longer contains the mistakes that can be found without one.
 */
const here = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(here, '../..');

const apiGoDockerfile = readFileSync(path.join(repoRoot, 'docker', 'api-go.Dockerfile'), 'utf8');
const composeRaw = readFileSync(path.join(repoRoot, 'docker', 'docker-compose.yml'), 'utf8');
const dockerignore = readFileSync(path.join(repoRoot, '.dockerignore'), 'utf8')
  .split('\n')
  .map((line) => line.trim())
  .filter((line) => line !== '' && !line.startsWith('#'));

interface ComposeService {
  build?: { context?: string; dockerfile?: string; args?: Record<string, string> };
  command?: unknown;
  environment?: Record<string, string>;
  healthcheck?: { test?: string[] | string };
  restart?: string;
  depends_on?: unknown;
}
const compose = parseYaml(composeRaw) as { version?: string; services: Record<string, ComposeService> };

/**
 * A Dockerfile with its comments removed.
 *
 * Every negative assertion in this file needs it: the comments deliberately
 * quote the broken thing they explain — `useradd -m -u 1000`,
 * `postgresql-client` — so matching raw text finds the explanation and calls
 * it the bug.
 */
function instructions(dockerfile: string): string {
  return dockerfile
    .split('\n')
    .filter((line) => !line.trimStart().startsWith('#'))
    .join('\n');
}

/**
 * A Dockerfile with `\`-continued lines joined into one.
 *
 * Matching a multi-line instruction without this needs a regex whose first
 * `[^\n]*` does not eat the trailing backslash — which it does, greedily,
 * leaving the continuation unmatched and the assertion looking at half an
 * instruction.
 */
function joinContinuations(dockerfile: string): string {
  return dockerfile.replace(/\\\n\s*/g, ' ');
}

/** Every path a Dockerfile COPYs from the build context. */
function copiedPaths(dockerfile: string): string[] {
  const paths: string[] = [];
  for (const match of dockerfile.matchAll(/^COPY\s+(?:--\S+\s+)*(.+)$/gm)) {
    const parts = match[1]!.trim().split(/\s+/);
    // The last token is the destination; everything before it is a source.
    paths.push(...parts.slice(0, -1));
  }
  return paths;
}

/** A path from copiedPaths that ships `dir` (a whole-tree COPY counts). */
function covers(copied: string[], dir: string): boolean {
  return copied.some((p) => {
    if (p === '.') return true;
    // The COPY takes an ancestor directory of `dir`: spa/ ships spa/src.
    return p === dir || dir.startsWith(p.endsWith('/') ? p : `${p}/`);
  });
}

/**
 * Top-level entries under spa/ that hold tracked content the build reads.
 *
 * From `git ls-files`, not from `readdir`. Reading the directory picks up
 * whatever happens to be lying in the working tree — a stray test-results/
 * from a Playwright run started in the wrong directory made this fail once,
 * demanding that the Dockerfile copy a folder of screenshots. Tracked files
 * are what a build context is built from and what a clean checkout contains.
 * The COPY today takes `spa/` whole; if it ever narrows to a list, this is
 * what catches the entry somebody forgot.
 */
function spaSourceEntries(): string[] {
  const tracked = execFileSync('git', ['ls-files', 'spa'], { cwd: repoRoot, encoding: 'utf8' });
  const entries = new Set<string>();
  for (const file of tracked.split('\n')) {
    const segments = file.split('/');
    // spa/<entry>/<something> — a nested path; bare files at spa/ root are
    // covered by the explicit package.json assertions instead.
    if (segments.length > 2 && segments[0] === 'spa') entries.add(segments[1]!);
  }
  return [...entries];
}

describe('api-go.Dockerfile builds the SPA it claims to serve', () => {
  /**
   * DERIVED FROM THE TREE, not from a list written here. A new top-level
   * directory under spa/ fails this without anyone remembering to update it —
   * the failure that started this file was exactly one forgotten directory.
   */
  it('ships every source entry under spa/', () => {
    const copied = copiedPaths(apiGoDockerfile);
    for (const dir of spaSourceEntries()) {
      expect(covers(copied, `spa/${dir}`), `api-go.Dockerfile never copies spa/${dir}`).toBe(true);
    }
  });

  it('copies the root manifests before installing, and the sources before building', () => {
    const copied = copiedPaths(apiGoDockerfile);
    // npm ci needs both lockfiles' parents; without package-lock.json the
    // image installs a different tree than CI and the tests ever ran.
    for (const file of ['package.json', 'package-lock.json']) {
      expect(copied, `api-go.Dockerfile never copies ${file}`).toContain(file);
    }
    const install = apiGoDockerfile.indexOf('RUN npm ci');
    const build = apiGoDockerfile.indexOf('RUN npm run build --workspace=spa');
    const spaCopy = apiGoDockerfile.lastIndexOf('COPY spa/');
    expect(install).toBeGreaterThan(-1);
    expect(build).toBeGreaterThan(-1);
    // vite and the tsc that guards it are devDependencies of the SPA.
    expect(apiGoDockerfile.slice(install, build), 'npm ci --omit=dev would drop them').not.toContain('--omit=dev');
    expect(spaCopy, 'the sources are copied after npm ci runs').toBeGreaterThan(-1);
  });

  it('puts the built bundle where the binary looks for it', () => {
    // LEARN_WEB_DIR is the only wiring between `vite build` and the routes;
    // without the ENV the same image silently serves no pages.
    expect(apiGoDockerfile).toMatch(/COPY --from=web\s+\S*spa\/dist\s+\/web/);
    expect(apiGoDockerfile).toMatch(/^ENV LEARN_WEB_DIR=\/web$/m);
  });
});

describe('the Go image is self-contained: embedded migrations, no repo tree', () => {
  it('embeds the migration SQL instead of reading db/migrations off disk', () => {
    const migrate = readFileSync(path.join(repoRoot, 'api-go', 'internal', 'migrate', 'migrate.go'), 'utf8');
    expect(migrate, 'the binary no longer embeds its migrations; this test needs revisiting').toContain(
      '//go:embed sql/*.sql',
    );
    const embedded = execFileSync('git', ['ls-files', 'api-go/internal/migrate/sql'], {
      cwd: repoRoot,
      encoding: 'utf8',
    }).split('\n').filter((l) => l.endsWith('.sql'));
    expect(embedded.length, 'the embedded sql/ directory is empty').toBeGreaterThan(0);

    // And the runtime stage must not start reading files that are no longer
    // there: db/migrations was deleted with the Node API.
    const finalStage = instructions(apiGoDockerfile).split('FROM alpine')[1] ?? '';
    expect(finalStage, 'the runtime stage copies a sql tree again').not.toMatch(/^COPY (?!--from)/m);
    expect(copiedPaths(instructions(apiGoDockerfile)).some((p) => p.startsWith('db/')), 'db/ is gone').toBe(false);
  });

  it('runs unprivileged, as the numeric id the old distroless base used', () => {
    const dockerfile = instructions(apiGoDockerfile);
    expect(dockerfile, 'node-era images already had users at UID 1000; so did alpine').not.toMatch(
      /useradd[^\n]*-u\s*1000/,
    );
    const user = dockerfile.match(/^USER (\S+)/m)?.[1];
    expect(user, 'api-go.Dockerfile never switches away from root').toBeDefined();
    expect(user).not.toBe('root');
  });
});

describe('the health probe is the compiled-in subcommand, not an inline one-liner', () => {
  /**
   * An inline `node -e` probe in a compose file lost twenty-nine characters
   * somewhere between being written and being run, and then failed with a
   * SyntaxError on every interval while the API behind it was serving
   * normally. Exec form referencing a compiled binary removes every layer
   * that could mangle it — and this image installs no curl to fall back on.
   */
  it('api-go.Dockerfile uses exec form pointing at learn-api healthcheck', () => {
    const healthcheck = joinContinuations(apiGoDockerfile).match(/^HEALTHCHECK[^\n]*/m)?.[0];
    expect(healthcheck, 'api-go.Dockerfile declares no HEALTHCHECK').toBeDefined();
    expect(healthcheck, 'exec form, so no shell parses it').toMatch(/CMD \["\/learn-api", "healthcheck"\]/);
    expect(healthcheck, 'an inline -e probe is what this replaced').not.toContain('-e');
  });

  it('no compose service re-declares a health probe the image cannot run', () => {
    // The image knows how to check itself. A compose override is a second
    // copy that can drift, and was the one that broke. Only learn-db has an
    // inline test — postgres ships no HEALTHCHECK of its own — and it may not
    // name a binary alpine or postgres:17 lacks (curl, wget).
    for (const [name, service] of Object.entries(compose.services)) {
      const test = service.healthcheck?.test;
      if (!test) continue;
      expect(name, `${name} re-declares a health probe the image already declares`).toBe('learn-db');
      const command = Array.isArray(test) ? test.join(' ') : test;
      expect(command, `${name}'s healthcheck uses a binary its image does not ship`).not.toMatch(
        /\b(curl|wget)\b/,
      );
    }
  });
});

describe('the api image has the binaries its code shells out to', () => {
  /**
   * Found by reading the code for spawn/exec after the first real build got
   * far enough to matter: minimal images carry neither git nor postgres client
   * tools. A missing binary is invisible in a Dockerfile — nothing in it
   * mentions the dependency — and surfaces as ENOENT the first time a feature
   * is used in anger.
   */
  it('installs git, which content/clone.go spawns to import from a URL', () => {
    const clone = readFileSync(path.join(repoRoot, 'api-go', 'internal', 'content', 'clone.go'), 'utf8');
    expect(clone, 'clone.go no longer spawns git; this test needs revisiting').toMatch(/exec\.Command\("git"/);
    expect(apiGoDockerfile, 'api-go.Dockerfile never installs git').toMatch(/apk add[^\n]*\bgit\b/);
  });

  it('does NOT install postgresql-client, which would have to track the server major', () => {
    // The backup code spawns pg_dump, and pg_dump refuses a newer server.
    // Rather than pin this image to the database's major version forever,
    // backups are taken from the postgres image, which always matches.
    expect(instructions(apiGoDockerfile)).not.toMatch(/postgresql-client/);
  });
});

describe('.dockerignore keeps the wrong things out of the build context', () => {
  it('excludes .env — a build context is not a place for a signing key', () => {
    // apps/learn-app/.env holds AUTH_JWT_PRIVATE_KEY and the database
    // password in a real deployment. Nothing copies it today; this is about
    // the one careless `COPY . .` that would.
    expect(dockerignore).toContain('.env');
    expect(dockerignore).toContain('.env.*');
  });

  it('excludes test files, which `tsc -p spa/tsconfig.json` would otherwise type-check', () => {
    // The build script is tsc --noEmit over src/, and *.test.ts import
    // `vitest`, a ROOT devDependency the web stage never installs.
    expect(dockerignore).toContain('**/*.test.ts');
  });

  it('excludes node_modules, so a host build never ships its own platform binaries', () => {
    // sharp resolves a platform-specific binary. Copying a host's
    // node_modules into a linux image is how that goes wrong quietly.
    expect(dockerignore.some((line) => line === 'node_modules/' || line === '**/node_modules/')).toBe(true);
  });
});

describe('docker-compose.yml', () => {
  it('is the three-service stack: db, migrate, one api — no web service', () => {
    // The old rule was "web must NEVER receive DATABASE_URL". It is enforced
    // structurally now: there is no second application container to leak to.
    expect(Object.keys(compose.services).sort()).toEqual(['learn-api', 'learn-db', 'learn-migrate']);
    expect(composeRaw, 'a Next build arg survived into the one-origin stack').not.toContain('NEXT_PUBLIC_');
  });

  it('runs migrations as a subcommand that exits, before the api starts', () => {
    const migrate = compose.services['learn-migrate']!;
    expect(migrate.command).toEqual(['migrate']);
    expect(migrate.restart, 'a one-shot service must not restart forever').toBe('no');

    // The raw text too: the parsed map hides an `entrypoint:` that turns
    // `command:` into an argument of something else.
    const block = composeRaw.slice(composeRaw.indexOf('\n  learn-migrate:'), composeRaw.indexOf('\n  learn-api:'));
    expect(block).not.toMatch(/^\s+entrypoint:/m);

    const apiDeps = compose.services['learn-api']!.depends_on as Record<string, { condition?: string }>;
    expect(apiDeps['learn-migrate'].condition, 'the api must wait for migrations to SUCCEED').toBe(
      'service_completed_successfully',
    );
  });

  it('declares no obsolete top-level version key', () => {
    expect(compose.version, 'Compose v2 ignores `version:` and warns about it').toBeUndefined();
  });

  it('builds every service from a Dockerfile that exists', () => {
    for (const [name, service] of Object.entries(compose.services)) {
      if (!service.build) continue;
      const dockerfile = path.resolve(repoRoot, 'docker', service.build.dockerfile!.replace(/^docker\//, ''));
      expect(() => statSync(dockerfile), `${name} points at a missing ${service.build!.dockerfile}`).not.toThrow();
    }
  });
});
