# Removing Node from learn's backend (2026-12-20)

learn runs as one Go binary (API + SPA) since 2026-12-18. What is left of Node:
`api/` (Fastify, no longer deployed), `web/` (Next.js, no longer deployed) and `tools/`, whose dev
commands (seed, validate, scaffold, backup, restore, e2e-seed) import the content parser, password
hashing and invite tokens from `api/`. Decision: port those commands to `learn-api` subcommands, then
delete `api/`, `web/` and the Node tools. Node stays only for the SPA build, the Playwright and contract
suites, lint and repo checks.

| Step | What | Judge |
|---|---|---|
| N1 | `learn-api validate <dir>`, `learn-api scaffold <repo>` | ported validate/scaffold tests (Go) |
| N2 | `learn-api seed`, `learn-api backup`, `learn-api restore` | ported seed/backup/restore tests (Go) |
| N3 | `learn-api e2e-seed`; fixture identifiers in `e2e/fixtures.json` | Node vs Go seeded data diff; full Playwright twice |
| N4 | SPA-only Playwright, Go defaults everywhere, delete `api/`, `web/`, Node tools, `db/migrations` | lint, typecheck, unit, contract, Playwright |

Then (Claude): CI (Go tests, contract suite, Playwright on Go + SPA), CLAUDE.md, README.

Subcommands follow `migrate`/`import`: dispatched in `cmd/learn-api/main.go` before `config.Load`,
`Command(args, getenv, stdout, stderr) int`, same arguments, output and exit codes as the Node CLI they
replace (only paths in messages may differ).
