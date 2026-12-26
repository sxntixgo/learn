# Learn App

A self-hosted place to take courses that live in git.

- **Courses are folders of Markdown** with quizzes, exercises, charts, diagrams and annotated code. Import them from a
  repository; `npm run validate` checks one and `npm run scaffold` starts one.
- **Everybody creates and takes courses.** Whoever imports a course owns it. It is theirs alone until they share it
  with somebody's username; then it is in that person's courses at once, and they can leave it again.
- **Learn:** read, answer, and pick up where you stopped. Search covers every lesson you can see.
- **Get reviewed:** submitted exercises wait for the owner of the course; attempts and feedback stay with the lesson.
- **Badges and degrees**, a profile with an activity map, and settings for who sees it.
- **Two roles:** users, and admins, who also run the server: accounts, registration, single sign-on, audit log.
- **Backups** that are checked, and that can be restored with one command.

A Go server with Postgres serves the API and the React app. Design and plans: [docs/](docs/).

## Directory Layout

```
.
├── api-go/           # Go API server (also serves the built SPA)
├── spa/              # Single-page frontend (vite + TypeScript)
├── tools/            # Repo-level checks and helpers
├── docs/             # Documentation and plans
└── package.json      # Root workspaces configuration
```

## Commands

```bash
# Install dependencies
npm install

# Run tests (spa, tools)
npm test

# Type checking
npm run typecheck

# Linting
npm run lint

# Formatting
npm run format
```

### Running the tests locally

The unit suites (`npm test`) need nothing but `npm ci`. The contract suite
(`npm run test:contract`), Playwright (`npx playwright test`) and the Go tests
all talk to a real Postgres 17, and the Go backup/restore tests also run
`pg_dump`/`pg_restore` (client version 17 or newer). CI provides all of it
(`.github/workflows/ci.yml`); locally you also need a Go toolchain — those
suites run the API binary (`npm run build:api`, which `playwright.config.ts`
also does for its test server):

```bash
# Throwaway database (removed when stopped); CI-only test password
docker run -d --rm --name learn-test-pg -p 127.0.0.1:55432:5432 \
  -e POSTGRES_DB=learn_test -e POSTGRES_USER=learn \
  -e POSTGRES_PASSWORD=ci_password_for_testing_only postgres:17

export DATABASE_URL=postgres://learn:ci_password_for_testing_only@127.0.0.1:55432/learn_test
export TEST_DATABASE_URL=$DATABASE_URL

# macOS: client tools (keg-only, so put them on PATH)
brew install libpq && export PATH="$(brew --prefix libpq)/bin:$PATH"

npm run migrate && npm test
docker stop learn-test-pg
```

## Development

Each workspace has its own `package.json`. The root coordinates builds and testing via npm workspaces.

- **API**: `npm run build:api` then `./tools/learn-api.sh` (or `go run ./cmd/learn-api` from `api-go/`)
- **Web**: `npm run dev --workspace spa` — vite's dev server, proxying `/api` to the API

## Running with Docker

To run the full stack with Docker Compose:

1. Copy `.env.example` to `.env` and adjust values if needed:
   ```bash
   cp .env.example .env
   ```

2. Start the stack:
   ```bash
   docker compose -f docker/docker-compose.yml up
   ```

   This starts:
   - PostgreSQL 17 database
   - Database migrations (one-shot, runs on startup)
   - API server serving both the API and the SPA (http://localhost:3001)

3. To expose the application via reverse proxy, add the Caddy snippet to your Caddyfile:
   ```bash
   cat docker/Caddyfile.example
   ```

## Accounts

On its first start the server prints a one-time setup token in its log. It makes the first account, an admin:

```bash
curl -X POST http://localhost:3001/api/v1/setup -H 'Content-Type: application/json' -d '{
  "setupToken": "the token from the log",
  "admin": { "email": "you@example.test", "handle": "you", "password": "at least 12 characters" }
}'
```

**Without single sign-on** anybody can register on the sign-in page. The account waits until an admin accepts it in
**Settings → Users**, where an admin also changes roles, turns accounts off, deletes them, and can close registration.

**With single sign-on** the provider decides: `learn-admins` are admins, `learn-users` are users, and somebody in
neither group is refused. Nobody can register, and passwords that already work keep working. Change the groups with
`LEARN_SSO_GROUPS` (see `.env.example`).

Admins do not see other people's courses. They do see the ones nobody owns, in **Admin → Courses without an owner**,
and give them to somebody.

## Single sign-on

Two ways to configure OIDC (authorization code + PKCE): environment variables are
the start, and **what an admin saves on the screen is used from then on.** Accounts
are matched on the provider's verified e-mail.

*By environment* (`OIDC_ISSUER`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET`,
`OIDC_REDIRECT_URI`, optional `OIDC_NAME`; see `.env.example`): on as soon as the
first four are set. The admin screen shows those values, and saving there replaces
them.

*By admin* (`/settings/sso`, admins only):
issuer, client ID, client secret, button label, enable switch, a Test button that
runs discovery without saving, and the redirect URI to paste into the provider —
`https://<this instance>/api/v1/auth/oidc/callback`. Saving takes effect on the
next request; no restart. That address comes from `OIDC_REDIRECT_URI`, or is
derived from `PUBLIC_URL` (that origin plus the callback path) when only
`PUBLIC_URL` is set — one of the two is needed for in-app SSO, since there is no
other way for the app to know where it lives.

**In-app settings need `APP_SECRET`** — it is the key the stored client secret is
sealed under:

```bash
openssl rand -base64 48    # generate one; at least 32 bytes or the API refuses to boot
```

Without it `/settings/sso` shows the environment's settings read-only, or says
in-app settings are unavailable. Env-configured SSO needs no `APP_SECRET`
and is untouched either way, as is password sign-in. Changing `APP_SECRET` does
not rotate anything: the old client secret can no longer be opened, so the API
starts with SSO off and says so on `/settings/sso` until you re-enter it.

The secret itself never leaves the API — the settings endpoint reports
`has_secret`, never a value — and audit entries record changed field *names* only.

## Backups

Postgres is the only stateful service (`CLAUDE.md`). Content, progress, avatars,
credentials — everything the app knows lives in the database, so a `pg_dump` of it
is genuinely a backup of the whole instance, not just "the data we remembered to
include." There is no separate file store to back up alongside it.

**Taking a backup:**

```bash
npm run backup                        # writes to ./backups/, keeps the newest 7
npm run backup -- --out /mnt/backups --keep 30
```

This runs `pg_dump -Fc` (Postgres's custom format — compressed, and restorable
selectively with `pg_restore`, unlike a plain `.sql` dump) against `DATABASE_URL`
and writes a timestamped file: `backups/learn-app-YYYYMMDD-HHMMSS.dump`. After
writing the new dump it prunes `--out` down to the newest `--keep` files (default
7) — and only ever deletes files matching its own `learn-app-<timestamp>.dump`
naming pattern, never anything else that happens to be in that directory.

**Restoring — READ THIS FIRST: restore is destructive and irreversible.**
`pg_restore` overwrites whatever is in the target database. Point it at the wrong
`DATABASE_URL` and you have destroyed real data, not a copy of it.

```bash
npm run restore -- ./backups/learn-app-20260815-030000.dump --into <database-url>
```

By default, restore **refuses to run against a database that already has any
tables** — that guard is the point, not a formality, and it exists specifically so
a mistyped connection string fails loudly instead of quietly clobbering live data.
To intentionally overwrite an existing database (disaster recovery, rebuilding a
scratch environment from a production dump), pass `--force` explicitly:

```bash
npm run restore -- ./backups/learn-app-20260815-030000.dump --into <database-url> --force
```

The Go backup/restore tests (`api-go/internal/backup`, `internal/restore`) are
the proof this loop actually works, not just that the commands run without
error: they populate a scratch database across `users`,
`courses`, `modules`, `lessons`, `lesson_progress`, `activity_events`,
and `enrollments`, backs it up, restores the dump into a second
fresh database, and asserts row counts *and* a content checksum match per table.
It also confirms the restore doesn't just copy rows but preserves real schema
behavior — `activity_events`'s append-only trigger and the check on `users.role` both still
reject the operations they're supposed to reject after a round trip through backup and restore.

An untested restore is not a backup, it's a hope — restore this into a scratch
database occasionally and confirm the app actually comes up against it, not just
that `pg_restore` exited zero.

## License

[MIT](LICENSE). Security problems: [SECURITY.md](SECURITY.md). Changes: [CONTRIBUTING.md](CONTRIBUTING.md).
