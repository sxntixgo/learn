# Web port: Next.js → React SPA served by the Go binary

Decided 2026-12-18, after the API cutover to Go (learn-api 89 → 7.8 MiB). The Next.js
container (`web/`, ~100 MiB on moon) is the last Node process in production.

## Shape

- **`spa/`** (new npm workspace): Vite + React 19 + react-router 7 (data mode:
  `createBrowserRouter`, loaders for what server components fetched, actions/plain calls for
  what server actions did). Same CSS (CSS modules + `globals.css`/`tokens.css` copied as-is),
  same fonts (self-hosted via `@fontsource`, latin subset, same weights).
- **One origin.** The Go binary serves `spa/dist` (env `LEARN_WEB_DIR`) next to `/api/v1`.
  The browser calls the API directly with its cookies; nothing relays `Set-Cookie` any more.
  Caddy sends `learn.h…` to `learn-api:3001`; the `learn-web` container goes away.
- **Server-only web routes move into Go** (`web/app/**/route.ts`): `/auth/sso/login`,
  `/auth/sso/callback` (cookie path rescoping as `sso-relay.ts`), `/avatars/:handle`,
  `/invite/:token`, `/settings/account/export`, `/admin/imports/stream`.
- **Security headers** for HTML come from Go: the CSP of `web/proxy.ts` minus the nonce
  (`script-src 'self'` — Vite emits no inline script), same other directives.
- **Highlighting stays at render time**: shiki runs in the browser on lesson pages (lazy
  chunk, same themes and `defaultColor: false`), so code blocks look identical.
- Pure modules in `web/src/lib` (no `next/*` imports) are copied to `spa/src/lib` with their
  vitest tests; `web/` stays untouched until the cutover, then it is deleted.

## Judge

The 264 Playwright tests (`e2e/specs`), unchanged except `csp.spec.ts` (Next's nonce
handshake → nonce-free strict CSP). `playwright.config.ts` gains `E2E_WEB=spa`: build `spa/`,
serve it from the Go binary with `LEARN_WEB_DIR`, no Next server. Each page task names the
specs that must pass; the last task runs all of them.

## Tasks

| id | scope | judged by |
|---|---|---|
| W1 | Go: `LEARN_WEB_DIR` static + SPA fallback + headers; the six web routes | Go tests; contract suite unchanged |
| W2 | SPA shell: layout, Nav/NavDrawer/AccountMenu, theme, auth fetch (refresh on 401, `/login?next=`), login, no-access, home | shell-*, session, auth-screens, home, account-menu, password |
| W3 | catalog, course page (enrol, publish), search | catalog, course, search, stale-dashboard |
| W4 | lesson page: blocks, shiki, Diagram, AnnotatableCode, Quiz, ExercisePanel, MarkComplete, Contents, awards | core-journeys, diagram, shiki-dual-theme, annotation-geometry |
| W5 | profile `/u/:handle`, heatmap, settings (profile, avatar, account, password, delete, export), invites, invite accept | avatar, profile-empty, account-export-deletion, invite-link |
| W6 | admin (people, courses, imports, audit), grading, submissions, kitchen-sink | admin-courses, grading, a11y |
| W7 | everything: csp.spec rewrite, viewport, full suite twice; Docker (node stage builds spa → `/web` in the Go image); compose without learn-web; Caddy; deploy script | all 264 |
