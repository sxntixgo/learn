# learn: the API in Go (plan, 2026-12-16)

Goal: replace the Fastify API (`api/`, ~16k lines, 64 operations in `openapi/openapi.yaml`, 89 MiB on moon)
with a Go server, without changing a single response the web app or a browser sees. The Next.js web (`web/`)
stays for now; whether it follows is decided after the API is done and measured.

The recipe is the one jobs and books went through (both now Go only):

1. **Phase 0 — a black-box HTTP contract suite** (`e2e-api/`), written against the Node API and passing there.
   It starts the server as a subprocess (`LEARN_API_CMD`, default `node api/src/index.ts`) on a fresh
   Postgres database (`CONTRACT_DATABASE_URL`, migrated with `tools/src/migrate.ts`), creates its fixtures
   through SQL and the API itself — never by importing `api/src` — and asserts status codes, exact JSON key
   sets and values, headers and cookies, and the database effects the API cannot show. The existing vitest
   suite (`api/**/*.test.ts`) is white-box (in-process `inject`, injected actors, spied `can()`), so it
   cannot judge a different implementation; this suite can.
   - C1 harness + health, setup, auth (login, refresh, logout, logout-all, password), OIDC config/login, me.
   - C2 courses, lessons, enrolments, progress, course management, search.
   - C3 quizzes, submissions, grading queue and grades.
   - C4 profiles and avatars, me/profile, activity, heatmap, badges, degrees, export, account deletion.
   - C5 invites; admin: users, roles, invite budget, audit, badges CRUD/export, degrees, imports, import runs.
   - C6 a long transcript across all areas, error shapes (Fastify/ajv validation), security headers, CSP.
2. **Phase 1+ — the Go server** (`api-go/`): pgx, the same SQL migrations (`db/migrations`, same
   `schema_migrations` table), argon2id, ed25519 JWT access tokens + refresh tokens with the same cookies,
   the `can()` matrix ported with a table test generated from the TypeScript matrix, then the routes area by
   area, each task gated by its contract file. Content import (markdown → typed blocks via unified/remark/
   rehype + sanitize) and avatars (sharp) get golden vectors from the TypeScript code before they are ported.
3. **Deploy** — side by side on moon (the web calls the API server to server: point it at the Go container),
   then the cutover, then Node's API leaves.
