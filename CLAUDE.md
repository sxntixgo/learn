# learn-app — conventions

A self-hosted learning platform. Read `docs/plans/2026-08-15-learning-platform-design.md`
for the design and `docs/plans/2026-08-15-learning-platform-plan.md` for the phased plan.
**Build only the phase you were asked for.**

## Stack (fixed — do not substitute)

| Concern | Choice |
|---|---|
| Runtime | Go 1.27 (`api-go/`, single static binary) + Node 22, **ESM** (`"type": "module"`) for the SPA and tooling |
| Language | Go in `api-go/`; TypeScript `strict: true` everywhere else |
| Repo | npm workspaces: `spa/`, `tools/`; plus the separate Go module `api-go/` |
| API | Go standard-library `net/http` (no framework) — one binary serves the API **and** the built SPA |
| Web | Single-page app in `spa/` (vite + TypeScript), served by the API itself via `LEARN_WEB_DIR` |
| DB | Postgres 17 — `pgx/v5` in Go, `pg` in the test harnesses only |
| Migrations | **Plain SQL** in `api-go/internal/migrate/sql/NNNN_name.sql`, `go:embed`-ed into the binary, applied by `learn-api migrate`. Never an ORM's migration tooling |
| Markdown | `goldmark` (Go), parsed at import time into typed blocks — never stored as HTML |
| Highlighting | `shiki`, **in the browser and at render time only** (`spa/src/lib/highlight.ts`) |
| Tests | `vitest` 4 (unit) + Playwright (e2e, Chromium only) + the Go suite (`go test ./...` in `api-go/`) + the contract suite (`npm run test:contract`) |
| Lint/format | `eslint` (flat config) + `prettier`; `gofmt` + `go vet` for Go |

## Architectural rules (from the design — violating these is a bug)

1. **The database is reachable only from the API binary.** The SPA is static files
   served by that same process and talks to it over HTTP; there is no second
   application container that could be handed `DATABASE_URL` even by accident.
2. **Every API handler takes an `actor` and calls `policy.Can(actor, action, resource)`.**
   Both halves are real: `actor` comes from the access-token cookie (anonymous
   when there is none), and `Can()` is the whole §5 matrix (`api-go/internal/policy`).
   A handler that skips this is a bug, not a shortcut. Three rules follow from it:
   - **Never write `if actor.IsAnonymous() { 401 }` in a route.** Refusing an
    unauthenticated request is `Can()`'s job; a local check moves the decision out
    of the tested module.
   - **The action vocabulary is closed** (`Action` constants in `internal/policy/can.go`).
     A new action needs a row in `matrix` and a case in the matrix test, or it is
     denied for everyone.
   - **Course- and user-scoped actions need context**: pass the course owner id (from
     `courses.owner_id`) and/or the target user id. Omitting it denies — that is deliberate.
3. **`openapi/openapi.yaml` is the contract.** Client types are generated from it, never
   hand-written.
   - **Declare the path BEFORE implementing the route, not after.** This has drifted three
     times in the Node-era API — `annotations` on `CodeBlock`, the `/auth/*` endpoints,
     and the submission routes. Each time the client side worked around it with a local
     type, which is the symptom to watch for: if you are hand-writing a response type,
     the contract is wrong.
   - `gen:api:check` catches a *stale generated file*, not a *missing path*. Nothing
     automatically detects a route that was never declared, so it is on you.
4. **Syntax highlighting happens at render time**, never at import time — now literally
   in the browser: shiki arrives via dynamic import inside the renderer, so grammars
   stay out of the initial bundle.
5. **Content is stored as a typed block array**, not as HTML or an AST. The Go importer
   parses with goldmark; the SPA renders blocks.
6. Postgres is the only stateful service.

## Conventions learned the hard way (follow these)

- **Relative imports in shared TypeScript use `.ts` extensions**, not `.js`.
  `tsconfig.base.json` sets `allowImportingTsExtensions` + `rewriteRelativeImportExtensions`
  (TS 5.7+). Writing `./foo.js` may resolve under vitest — and then fail the vite build
  or tsc. Do not reintroduce it.
- **Verify by running the real thing, not just the tests.** Phase 1 shipped an unbootable
  server past a green suite; later phases found a staleness check that could only ever
  pass and a Docker stack nobody had ever built.
- **`gen:api:check` requires `spa/src/lib/api-types.ts` to be tracked by git.** It fails
  loudly if not, because `git diff` against an untracked file is silently vacuous.
- **Vitest runs with `fileParallelism: false`** — the DB-touching test files share one
  test database and race otherwise.
- Test databases: apply migrations first (`npm run migrate`), and clean up rows you create.
- **`npm run typecheck` does NOT cover `spa/`.** Its tsconfig is standalone, not in the
  root project's references, so `npm run build --workspace spa` (whose script starts with
  `tsc --noEmit`) is what type-checks the front end. CI runs it; a clean `npm run
  typecheck` says nothing about web code.
- **The API binary is built by the scripts that need it.** `tools/learn-api.sh` compiles
  `api-go/bin/learn-api` (`go build -tags nodynamic`) once and then execs it, so
  `npm run migrate`, the contract harness and Playwright all get a current binary. If you
  bypass it and call a stale `bin/learn-api` directly, you are testing old code.
- **Run Playwright from the REPO ROOT, never from inside a workspace.** A stray run
  started in the wrong directory picks up the wrong config and leaves a `test-results/`
  behind; shell working directories persist between commands, so this is easy to do by
  accident right after a `cd spa`.
- **The SPA bundle calls its own origin.** There is no build-time API URL any more; only
  vite's dev-server proxy needs one (`LEARN_API_URL`, see `.env.example`).

- **A `color-mix()` written inside a CSS module is measured by NOTHING.**
  `tools/check-css-tokens.mjs` is satisfied the moment every part of the value is a
  `var()`, and axe does not check these pairings. Two live contrast defects once reached
  Home this way (3.93:1 and 4.40:1 against a 4.5 floor), both invisible by eye and one
  wrong in dark theme only. A mix over a surface that is itself a wash of the same ink
  lifts the ground and costs more contrast than the same alpha on the bare surface, so
  the alpha you used elsewhere is not transferable. If you write one, give it a measured
  floor — compositing in **gamma-encoded sRGB**, not linear light: linear mixing reports
  a brighter colour than the screen shows, i.e. wrong in the same silent direction as
  the defect. (The SSR app's per-page contrast tests retired with it; nothing currently
  measures `color-mix()` output. Write the floor test before writing the mix.)

## Public repository

This repo is public.

- No secrets in tracked files. `.env` is gitignored; `.env.example` holds placeholders only.
- No personal email addresses anywhere.
- No committed database dumps or fixtures containing real accounts.
- Never default a secret in code (no `SECRET = "changeme"` fallback).

## Local development environment

Postgres 17 runs in a Docker container next to the dev container (`learn-go-devdb`,
published on 127.0.0.1:5432, restart policy `unless-stopped`).

- Databases: `learn_dev`, `learn_test` (plus scratch databases tests create and drop); role `learn`
- Connection strings live in `.env` (gitignored): `set -a; . ./.env; set +a`
- If it is down (`pg_isready -h 127.0.0.1` says "no response"): `docker start learn-go-devdb`.
  Without it every DB-touching test fails for reasons that look nothing like "the database
  is down" — and an orchestrated worker reports "blocked" or times out.
- The backup/restore tests shell out to `pg_dump`/`pg_restore`, which refuse a newer server:
  install the PostgreSQL **17** client tools from PGDG (as CI does), not the distro's 16.
- `docker/` files are authored here but verified on the WSL host. Because nothing here can
  run them, the docker-stack test under `tools/` checks what is decidable statically —
  including deriving from `git ls-files` what the web stage of `api-go.Dockerfile` must
  COPY, after a Node-era stack was found in 2026-08 to have never been built at all (it
  did not copy its own application). **A green test there is not a green `docker compose up`.**

## Commands

```
npm ci                # installs; the Go module needs no install step (go build caches)
npm run build:api     # go build -tags nodynamic -> api-go/bin/learn-api
npm test              # vitest, all workspaces
npm run lint
npm run typecheck     # does NOT cover spa/ — see above
npm run gen:api       # regenerate client types from openapi/openapi.yaml
npx playwright test   # e2e — FROM THE REPO ROOT (see above)
```

## Style

- Test-first: a failing test before the code that satisfies it
- Small modules, explicit names, no speculative abstraction (YAGNI)
- Match surrounding code; do not introduce a second way of doing something
