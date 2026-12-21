import { createHash, randomBytes } from 'node:crypto';
import { existsSync } from 'node:fs';
import { mkdir, writeFile } from 'node:fs/promises';
import * as path from 'node:path';
import { fileURLToPath } from 'node:url';
import pg from 'pg';
import { parseLesson } from '@learn/api/content/parse';
import { hashSnapshot, presentBlocks } from '@learn/api/content/present';
import { hashInviteToken } from '@learn/api/invites/token';
import { hashPassword } from '@learn/api/auth/password';
import { parseConnectionString } from './pg-conn.ts';

const { Pool } = pg;

// Fixture identifiers live in e2e/fixtures.json, typed and loaded by
// e2e/fixtures.ts — the one place that defines what "the seeded course" and
// "the invite" mean for every consumer: this seeder, the Go seeder
// (`learn-api e2e-seed`, api-go/internal/e2eseed) and the Playwright specs.
// The per-fixture WHY comments moved there with the values; that file's
// header explains why JSON is the single source. Modeled on tools/src/seed.ts's
// "scratch course" idiom (direct SQL, idempotent upserts): where the row shape
// matters for a later journey to work (invite token hashing, lesson blocks),
// this reuses the exact production code that produces it —
// @learn/api/content/parse for blocks, @learn/api/invites/token for the token
// hash — rather than a second, possibly-drifting implementation of either.
import {
  FIXTURES,
  E2E_ADMIN_PASSWORD,
  E2E_AVATAR_EMAIL,
  E2E_AVATAR_HANDLE,
  E2E_AVATAR_PASSWORD,
  E2E_COURSE_SLUG,
  E2E_COURSE_TAG,
  E2E_DEGREE_SLUG,
  E2E_DEGREE_TITLE,
  E2E_DELETABLE_EMAIL,
  E2E_DELETABLE_HANDLE,
  E2E_DELETABLE_PASSWORD,
  E2E_FEED_EMAIL,
  E2E_FEED_HANDLE,
  E2E_FEED_PASSWORD,
  E2E_HOME_EMAIL,
  E2E_HOME_HANDLE,
  E2E_HOME_PASSWORD,
  E2E_INVITE_EMAIL,
  E2E_ISSUER_EMAIL,
  E2E_PASSWORD_ADMIN_EMAIL,
  E2E_PASSWORD_ADMIN_HANDLE,
  E2E_PASSWORD_ADMIN_PASSWORD,
  E2E_PASSWORD_EMAIL,
  E2E_PASSWORD_HANDLE,
  E2E_PASSWORD_PASSWORD,
  E2E_SESSION_EMAIL,
  E2E_SESSION_HANDLE,
  E2E_SESSION_PASSWORD,
  E2E_TEACHER_EMAIL,
  E2E_TEACHER_HANDLE,
  E2E_TEACHER_PASSWORD,
  E2E_UNOWNED_COURSE_SLUG,
  E2E_VIEWPORT_EMAIL,
  E2E_VIEWPORT_HANDLE,
  E2E_VIEWPORT_PASSWORD,
  type E2eFixtures,
} from '../../e2e/fixtures.ts';

// Identifiers only this seeder consumes — named bindings onto the same file.
const E2E_MODULE_KEY = FIXTURES.course.moduleKey;
const E2E_LESSON_KEY = FIXTURES.course.lessonKey;
const E2E_EXERCISE_MODULE_KEY = FIXTURES.exerciseModule.key;
const E2E_EXERCISE_LESSON_KEY = FIXTURES.exerciseLessonKey;
const E2E_ISSUER_HANDLE = FIXTURES.issuer.handle;
const E2E_A11Y_INVITE_EMAIL = FIXTURES.a11yInviteEmail;
const E2E_BURN_INVITE_EMAIL = FIXTURES.burnInviteEmail;
const INVITE_TTL_DAYS = FIXTURES.inviteTtlDays;
const LESSON_MARKDOWN = FIXTURES.lessonMarkdown;
const LESSON_SOURCE_PATH = FIXTURES.lessonSourcePath;
const EXERCISE_MARKDOWN = FIXTURES.exerciseMarkdown;
const EXERCISE_SOURCE_PATH = FIXTURES.exerciseSourcePath;


/**
 * Creates/resets the fixture course admin-courses.spec.ts publishes: hidden,
 * unowned, every run — reset explicitly (not just inserted once) so a
 * previous local run's admin publishing it does not leave the next run
 * unable to exercise the same "freshly imported" starting state.
 */
async function ensureUnownedHiddenCourse(client: pg.PoolClient): Promise<void> {
  await client.query(
    `insert into courses (slug, title, subtitle, tags, visibility, owner_id)
     values ($1, $2, $3, $4, 'hidden', null)
     on conflict (slug) do update set
       title = excluded.title,
       subtitle = excluded.subtitle,
       tags = excluded.tags,
       visibility = 'hidden',
       owner_id = null`,
    [
      E2E_UNOWNED_COURSE_SLUG,
      FIXTURES.unownedCourse.title,
      FIXTURES.unownedCourse.subtitle,
      [],
    ],
  );
}

async function ensureCourseModuleLesson(
  client: pg.PoolClient,
): Promise<{ courseId: string; courseSlug: string; lessonSlug: string }> {
  // `visibility` defaults to 'hidden' (db/migrations/0008); set explicitly
  // to 'open' on every run so a course a previous local run happened to
  // unpublish (there is no code path that does this today, but nothing
  // stops a future admin-UI test from task 2 doing it) doesn't leave the
  // catalog spec unable to see it.
  //
  // `tags` carries one real tag (not `[]`, the column default) so
  // catalog.spec.ts (Phase 3, docs/design/2026-09-02-artboard-spec.md §2)
  // has a real chip to click — src/lib/catalog.ts derives the filter set
  // from whatever tags the returned courses actually carry, so an untagged
  // fixture course would render a filter row with nothing in it to filter.
  const course = await client.query<{ id: string; slug: string }>(
    `
    insert into courses (slug, title, subtitle, tags, visibility)
    values ($1, $2, $3, $4, 'open')
    on conflict (slug) do update set
      title = excluded.title,
      subtitle = excluded.subtitle,
      tags = excluded.tags,
      visibility = 'open'
    returning id, slug
    `,
    [E2E_COURSE_SLUG, FIXTURES.course.title, FIXTURES.course.subtitle, [E2E_COURSE_TAG]],
  );
  const courseId = course.rows[0]!.id;

  const module = await client.query<{ id: string }>(
    `
    insert into modules (course_id, key, title, position)
    values ($1, $2, $3, 0)
    on conflict (course_id, key) do update set title = excluded.title
    returning id
    `,
    [courseId, E2E_MODULE_KEY, FIXTURES.course.moduleTitle],
  );
  const moduleId = module.rows[0]!.id;

  const parsed = parseLesson(LESSON_MARKDOWN);
  const contentHash = createHash('sha256').update(LESSON_MARKDOWN).digest('hex');
  const blocksJson = JSON.stringify(parsed.blocks);

  const lesson = await client.query<{ slug: string }>(
    `
    insert into lessons (course_id, module_id, lesson_key, slug, title, source_path, content_hash, blocks, position)
    values ($1, $2, $3, $3, $4, $5, $6, $7, 0)
    on conflict (module_id, lesson_key) do update set
      title = excluded.title,
      source_path = excluded.source_path,
      content_hash = excluded.content_hash,
      blocks = excluded.blocks,
      updated_at = now()
    returning slug
    `,
    [courseId, moduleId, E2E_LESSON_KEY, parsed.title, LESSON_SOURCE_PATH, contentHash, blocksJson],
  );

  return { courseId, courseSlug: course.rows[0]!.slug, lessonSlug: lesson.rows[0]!.slug };
}

/**
 * The one degree the suite seeds — see E2E_DEGREE_SLUG's own comment for
 * why it names `courseSlug` and why that alone does not contain the blast
 * radius.
 *
 * A plain insert, not an upsert: `clearAwardableState` truncates `degrees`
 * (cascading to `user_degrees`) at the top of every `seedE2eFixtures` run,
 * so the table is always empty by the time this runs and there is nothing
 * to conflict with.
 */
async function ensureDegree(client: pg.PoolClient, courseSlug: string): Promise<void> {
  await client.query(
    `insert into degrees (slug, title, description, required_slugs, electives_choose, electives_from)
     values ($1, $2, $3, $4, 0, '{}')`,
    [
      E2E_DEGREE_SLUG,
      E2E_DEGREE_TITLE,
      FIXTURES.degree.description,
      [courseSlug],
    ],
  );
}

/**
 * The account that issues the fixture invite. Admin, so its unlimited
 * invite budget (design §12) never needs modeling here. Phase 15 task 4
 * gives it a real password (hashed exactly like ensureViewportUser's) so
 * it doubles as the admin session /admin/* and /invites need — it already
 * carries the 'admin' role for task 2's purposes.
 */
async function ensureIssuer(client: pg.PoolClient): Promise<string> {
  const passwordHash = await hashPassword(E2E_ADMIN_PASSWORD);
  const user = await client.query<{ id: string }>(
    `
    insert into users (email, handle, display_name, password_hash, platform_invite_budget)
    values ($1, $2, $3, $4, 0)
    on conflict (email) do update set handle = excluded.handle, password_hash = excluded.password_hash
    returning id
    `,
    [E2E_ISSUER_EMAIL, E2E_ISSUER_HANDLE, FIXTURES.issuer.displayName, passwordHash],
  );
  const issuerId = user.rows[0]!.id;
  await client.query(
    `insert into user_roles (user_id, role) values ($1, 'admin') on conflict (user_id, role) do nothing`,
    [issuerId],
  );
  return issuerId;
}

/**
 * Creates/refreshes the teacher account and makes it the owner of
 * E2E_COURSE_SLUG — see the module doc on E2E_TEACHER_EMAIL for why.
 */
async function ensureTeacherUser(client: pg.PoolClient, courseSlug: string): Promise<void> {
  const passwordHash = await hashPassword(E2E_TEACHER_PASSWORD);
  const user = await client.query<{ id: string }>(
    `
    insert into users (email, handle, password_hash, display_name)
    values ($1, $2, $3, $4)
    on conflict (email) do update set handle = excluded.handle, password_hash = excluded.password_hash
    returning id
    `,
    [E2E_TEACHER_EMAIL, E2E_TEACHER_HANDLE, passwordHash, FIXTURES.teacherUser.displayName],
  );
  const teacherId = user.rows[0]!.id;
  await client.query(
    `insert into user_roles (user_id, role) values ($1, 'teacher') on conflict (user_id, role) do nothing`,
    [teacherId],
  );
  await client.query(`update courses set owner_id = $2 where slug = $1`, [courseSlug, teacherId]);
}

/**
 * Deletes the account at `email`, cascading its enrollments/progress along
 * with it (0004/0009: user tables reference `users` with on delete
 * cascade) — a prior local run's "register via invite" journey (Phase 15
 * task 2) may have already claimed it.
 *
 * `activity_events` is in that cascade too (`user_id ... on delete
 * cascade`, 0004_progress_and_activity.sql) but is also append-only: a
 * `before delete` trigger unconditionally rejects any DELETE against it,
 * including the one Postgres issues on its own behalf to satisfy that
 * cascade. Once the fixture account has done anything Phase 15 task 2's
 * journey does — marking a lesson complete emits a `lesson_completed` row —
 * a plain `delete from users` starts failing with "activity_events is
 * append-only: DELETE is not permitted", which is not hypothetical: it is
 * exactly what broke the SECOND run of the harness while building that
 * journey, before a single spec even started. Migration 0005 built
 * `audit_log` around this same trap (a bare `actor_id`, deliberately not a
 * foreign key, precisely so an account doing anything privileged doesn't
 * become permanently undeletable) but 0004 predates that lesson and left
 * `activity_events` an FK.
 *
 * Rewriting that schema is out of scope here (Phase 15 task 2 is journeys,
 * not migrations). Disabling the one trigger that blocks the delete, only
 * for the duration of this one transaction, is the narrowest fix available
 * — `learn` owns the table (verified: table owner, not superuser), so this
 * needs no elevated privilege, and the whole thing rolls back cleanly
 * (including the trigger's enabled state, since DDL is transactional in
 * Postgres) if anything here fails. Safe only because this whole module
 * refuses to run against anything but a database whose name contains
 * "test" — see main().
 */
async function resetInvitedAccount(client: pg.PoolClient, email: string): Promise<void> {
  await client.query('begin');
  try {
    // Uses the supported erasure carve-out (migration 0017) rather than
    // disabling the trigger. The previous version did
    // `alter table activity_events disable trigger ...`, which takes an
    // ACCESS EXCLUSIVE lock and switches the append-only guarantee OFF for
    // the whole table — every other session included — for as long as the
    // transaction runs. `set local app.erasing_user` is scoped to this
    // transaction AND to this one account: nobody else's history is
    // deletable even while it is set.
    const { rows } = await client.query<{ id: string }>(`select id from users where email = $1`, [email]);
    for (const row of rows) {
      await client.query(`set local app.erasing_user = '${row.id}'`);
      await client.query(`delete from users where id = $1`, [row.id]);
    }
    await client.query('commit');
  } catch (err) {
    await client.query('rollback');
    throw err;
  }
}

/**
 * Creates/refreshes the already-registered viewport-spec account (a plain
 * upsert, not a run through invites/accept.ts — there is no invite to
 * consume here, and this fixture only ever needs to exist and be able to
 * sign in). Hashing goes through the real `hashPassword` (api/src/auth/
 * password.ts) so login exercises the real Argon2id verify path rather
 * than a hand-rolled stand-in.
 */
async function ensureViewportUser(client: pg.PoolClient): Promise<string> {
  const passwordHash = await hashPassword(E2E_VIEWPORT_PASSWORD);
  const user = await client.query<{ id: string }>(
    `
    insert into users (email, handle, password_hash, display_name)
    values ($1, $2, $3, $4)
    on conflict (email) do update set handle = excluded.handle, password_hash = excluded.password_hash
    returning id
    `,
    [E2E_VIEWPORT_EMAIL, E2E_VIEWPORT_HANDLE, passwordHash, FIXTURES.viewportUser.displayName],
  );
  const userId = user.rows[0]!.id;
  await client.query(
    `insert into user_roles (user_id, role) values ($1, 'student') on conflict (user_id, role) do nothing`,
    [userId],
  );
  return userId;
}

/**
 * Creates a fresh disposable account for the account-deletion e2e spec to
 * actually delete — see E2E_DELETABLE_EMAIL's own comment for why this
 * fixture, uniquely among the ones in this file, needs no `on conflict do
 * update` upsert: `resetInvitedAccount` (already used above by
 * `issueFreshPlatformInvite` for the identical "idempotent across repeated
 * local runs" reason) deletes any leftover account at this address first,
 * via the same erasure carve-out `deleteAccount` itself uses, so a plain
 * insert afterward always starts from nothing rather than colliding with —
 * or silently reusing — whatever a previous run's deletion spec left
 * behind.
 */
async function ensureDeletableUser(client: pg.PoolClient): Promise<void> {
  await resetInvitedAccount(client, E2E_DELETABLE_EMAIL);
  const passwordHash = await hashPassword(E2E_DELETABLE_PASSWORD);
  const user = await client.query<{ id: string }>(
    `insert into users (email, handle, password_hash, display_name) values ($1, $2, $3, $4) returning id`,
    [E2E_DELETABLE_EMAIL, E2E_DELETABLE_HANDLE, passwordHash, FIXTURES.deletableUser.displayName],
  );
  const userId = user.rows[0]!.id;
  await client.query(`insert into user_roles (user_id, role) values ($1, 'student')`, [userId]);
}

/** The password spec's two accounts, reset each run so the starting password is known. */
async function ensurePasswordUsers(client: pg.PoolClient): Promise<void> {
  for (const [address, handle, password, role, label] of [
    [E2E_PASSWORD_EMAIL, E2E_PASSWORD_HANDLE, E2E_PASSWORD_PASSWORD, 'student', FIXTURES.passwordUser.displayName],
    [E2E_PASSWORD_ADMIN_EMAIL, E2E_PASSWORD_ADMIN_HANDLE, E2E_PASSWORD_ADMIN_PASSWORD, 'admin', FIXTURES.passwordAdmin.displayName],
  ] as const) {
    await resetInvitedAccount(client, address);
    const user = await client.query<{ id: string }>(
      `insert into users (email, handle, password_hash, display_name) values ($1, $2, $3, $4) returning id`,
      [address, handle, await hashPassword(password), label],
    );
    await client.query(`insert into user_roles (user_id, role) values ($1, $2)`, [user.rows[0]!.id, role]);
  }
}

/** The refresh spec's account. Nothing else signs in as it, so its token family is undisturbed. */
async function ensureSessionUser(client: pg.PoolClient, courseId: string): Promise<void> {
  await resetInvitedAccount(client, E2E_SESSION_EMAIL);
  const passwordHash = await hashPassword(E2E_SESSION_PASSWORD);
  const user = await client.query<{ id: string }>(
    `insert into users (email, handle, password_hash, display_name) values ($1, $2, $3, $4) returning id`,
    [E2E_SESSION_EMAIL, E2E_SESSION_HANDLE, passwordHash, FIXTURES.sessionUser.displayName],
  );
  const userId = user.rows[0]!.id;
  await client.query(`insert into user_roles (user_id, role) values ($1, 'student')`, [userId]);
  await client.query(
    `insert into enrollments (user_id, course_id) values ($1, $2) on conflict (user_id, course_id) do nothing`,
    [userId, courseId],
  );
}

/**
 * The stale-dashboard spec's account: enrolled in the course, with nothing
 * completed. Reset every run so "the first completion" is genuinely the
 * first one.
 */
async function ensureFeedUser(client: pg.PoolClient, courseId: string): Promise<void> {
  await resetInvitedAccount(client, E2E_FEED_EMAIL);
  const passwordHash = await hashPassword(E2E_FEED_PASSWORD);
  const user = await client.query<{ id: string }>(
    `insert into users (email, handle, password_hash, display_name) values ($1, $2, $3, $4) returning id`,
    [E2E_FEED_EMAIL, E2E_FEED_HANDLE, passwordHash, FIXTURES.feedUser.displayName],
  );
  const userId = user.rows[0]!.id;
  await client.query(`insert into user_roles (user_id, role) values ($1, 'student')`, [userId]);
  // Enrolled already: the spec is about what happens after a COMPLETION, and
  // walking the enrolment flow first would only add a second thing that could
  // fail for unrelated reasons.
  await client.query(
    `insert into enrollments (user_id, course_id) values ($1, $2) on conflict (user_id, course_id) do nothing`,
    [userId, courseId],
  );
}

/**
 * The Home spec's account: enrolled, nothing finished, one real event in
 * its history.
 *
 * The event is written directly rather than by driving the enrolment flow,
 * for the same reason `ensureFeedUser` inserts its enrolment directly —
 * this fixture's job is to put a known screen in front of home.spec.ts, and
 * every step of a UI flow in a seed is another thing that can fail for a
 * reason the spec is not about. `activity_events` is append-only (migration
 * 0004) so this INSERT is the only shape a write to it can take anyway; the
 * account is deleted and rebuilt each run by `clearAccumulatedAccounts`, so
 * events never accumulate.
 */
async function ensureHomeUser(client: pg.PoolClient, courseId: string): Promise<void> {
  await resetInvitedAccount(client, E2E_HOME_EMAIL);
  const passwordHash = await hashPassword(E2E_HOME_PASSWORD);
  const user = await client.query<{ id: string }>(
    `insert into users (email, handle, password_hash, display_name) values ($1, $2, $3, $4) returning id`,
    [E2E_HOME_EMAIL, E2E_HOME_HANDLE, passwordHash, FIXTURES.homeUser.displayName],
  );
  const userId = user.rows[0]!.id;
  await client.query(`insert into user_roles (user_id, role) values ($1, 'student')`, [userId]);
  await client.query(
    `insert into enrollments (user_id, course_id) values ($1, $2) on conflict (user_id, course_id) do nothing`,
    [userId, courseId],
  );
  // Dated `now()` on purpose: the streak and the "this week" count are both
  // windows ending today, so an event backdated even one day would make
  // both of them zero and the assertions vacuous.
  await client.query(
    `insert into activity_events (user_id, type, course_id, occurred_at) values ($1, 'course_enrolled', $2, now())`,
    [userId, courseId],
  );
}

/**
 * Phase 12 (§11.1): the account the avatar spec uploads to. Reset the same
 * way `ensureDeletableUser` is, so every run starts on the identicon.
 */
async function ensureAvatarUser(client: pg.PoolClient): Promise<void> {
  await resetInvitedAccount(client, E2E_AVATAR_EMAIL);
  const passwordHash = await hashPassword(E2E_AVATAR_PASSWORD);
  const user = await client.query<{ id: string }>(
    `insert into users (email, handle, password_hash, display_name) values ($1, $2, $3, $4) returning id`,
    [E2E_AVATAR_EMAIL, E2E_AVATAR_HANDLE, passwordHash, FIXTURES.avatarUser.displayName],
  );
  const userId = user.rows[0]!.id;
  await client.query(`insert into user_roles (user_id, role) values ($1, 'student')`, [userId]);
  // The public page has to be reachable for the anonymous half of the spec,
  // and every section defaults to private (§11) — which is right, and means
  // the header alone is what a stranger sees. That header is where the
  // avatar lives, so nothing else needs opening.
  await client.query(`update users set profile_noindex = true where id = $1`, [userId]);
}

/**
 * Phase 15 task 4: the exercise lesson + its one submitted submission, so
 * the grading view (/courses/.../submissions/[userId]) has something real
 * to render. `studentUserId` is E2E_VIEWPORT_EMAIL's id — reusing the
 * viewport account rather than minting a third student, since nothing here
 * needs it to be a distinct identity, only a real one that can log in.
 *
 * Snapshot/hash are computed with the SAME production functions
 * (`presentBlocks`, `hashSnapshot`, api/src/content/present.ts) the real
 * submit route uses (api/src/routes/submissions.ts's own
 * `createSubmission`), so this is a real, valid snapshot, not a hand-built
 * one the route's own invariants would reject.
 *
 * Idempotent the same way the rest of this module is: the exercise
 * content never changes between seed runs, so re-running this with the
 * same snapshot/hash is a no-op UPDATE that migration 0011's freeze
 * trigger allows (it only rejects a snapshot/snapshot_hash that actually
 * changes) — status/submitted_at may legitimately move to 'returned' if a
 * spec grades it, and this resets them back to 'submitted' on the next
 * seed run without touching the frozen columns.
 */
async function ensureExerciseSubmission(
  client: pg.PoolClient,
  courseId: string,
  studentUserId: string,
): Promise<{ lessonSlug: string }> {
  const module = await client.query<{ id: string }>(
    `
    insert into modules (course_id, key, title, position)
    values ($1, $2, $3, 1)
    on conflict (course_id, key) do update set title = excluded.title
    returning id
    `,
    [courseId, E2E_EXERCISE_MODULE_KEY, FIXTURES.exerciseModule.title],
  );
  const moduleId = module.rows[0]!.id;

  const parsed = parseLesson(EXERCISE_MARKDOWN);
  const contentHash = createHash('sha256').update(EXERCISE_MARKDOWN).digest('hex');
  const blocksJson = JSON.stringify(parsed.blocks);

  const lesson = await client.query<{ id: string; slug: string }>(
    `
    insert into lessons
      (course_id, module_id, lesson_key, slug, title, kind, source_path, content_hash, blocks, position)
    values ($1, $2, $3, $3, $4, 'exercise', $5, $6, $7, 0)
    on conflict (module_id, lesson_key) do update set
      title = excluded.title,
      source_path = excluded.source_path,
      content_hash = excluded.content_hash,
      blocks = excluded.blocks,
      updated_at = now()
    returning id, slug
    `,
    [courseId, moduleId, E2E_EXERCISE_LESSON_KEY, parsed.title, EXERCISE_SOURCE_PATH, contentHash, blocksJson],
  );
  const lessonId = lesson.rows[0]!.id;

  const snapshotJson = JSON.stringify(presentBlocks(parsed.blocks));
  const snapshotHash = hashSnapshot(snapshotJson);

  await client.query(
    `
    insert into exercise_submissions (user_id, lesson_id, status, snapshot, snapshot_hash, submitted_at)
    values ($1, $2, 'submitted', $3::jsonb, $4, now())
    on conflict (user_id, lesson_id) do update set
      status = 'submitted',
      submitted_at = now(),
      returned_at = null,
      updated_at = now()
    `,
    [studentUserId, lessonId, snapshotJson, snapshotHash],
  );

  return { lessonSlug: lesson.rows[0]!.slug };
}

/**
 * Issues a fresh, pending platform invite for `email` and returns its
 * plaintext token.
 *
 * Idempotency here can't mean "reuse what's there": invite tokens are
 * stored only as a SHA-256 hash (api/src/invites/token.ts) precisely so the
 * plaintext can never be recovered after issue, which is exactly what a
 * second `npm run e2e:seed` would need to hand back a still-valid token.
 * So a re-seed instead resets to a known-good state:
 *
 *   1. delete any account at that address — see resetInvitedAccount.
 *   2. revoke any invite still pending for that address, so at most one is
 *      ever live for it.
 *   3. issue a brand new one.
 *
 * Safe only because this whole module refuses to run against anything but
 * a database whose name contains "test" — see main(). Generalised over
 * `email` in Phase 15 task 4 so the accessibility pass's own invite
 * (E2E_A11Y_INVITE_EMAIL) can be issued the identical way task 2's is,
 * without a second copy of this logic.
 */
async function issueFreshPlatformInvite(
  client: pg.PoolClient,
  issuerId: string,
  email: string,
): Promise<E2eFixtures['invite']> {
  await resetInvitedAccount(client, email);
  await client.query(
    `update invites set revoked_at = now() where email = $1 and accepted_at is null and revoked_at is null`,
    [email],
  );

  const token = randomBytes(32).toString('base64url');
  const expiresAt = new Date(Date.now() + INVITE_TTL_DAYS * 24 * 60 * 60 * 1000);

  await client.query(
    `
    insert into invites (kind, issued_by, email, token_hash, course_id, expires_at, creates_account, budget_consumed)
    values ('platform', $1, $2, $3, null, $4, true, false)
    `,
    [issuerId, email, hashInviteToken(token), expiresAt],
  );

  return { email, token, acceptPath: `/invite/${token}` };
}

/**
 * Clears badge and degree definitions, and with them (by `cascade`) every
 * award and activity event in the database.
 *
 * This exists because vitest and Playwright share one physical
 * `TEST_DATABASE_URL`, and the badge suites leave their definitions behind —
 * roughly fourteen per `npm test`, accumulating without bound across runs.
 * Badges are awarded by criteria, not by name, so every stale definition the
 * fixture student happens to satisfy becomes another `badge_awarded` row in
 * their feed. The dashboard feed shows twenty entries; once the leftovers
 * exceed that, they push the `lesson_completed` event the core journey
 * asserts on off the end of the list and the spec fails — having proved
 * nothing about the app. Locally that is a hard failure; in CI, where the
 * database is fresh, it is a single `npm test` worth of leftovers sitting
 * just under the limit, which is a spec waiting to break rather than one
 * that works.
 *
 * `truncate`, not `delete`: `activity_events` is append-only, enforced by a
 * `before delete` trigger (migration 0004) that rejects a plain `delete`
 * outright. `truncate` does not fire row-level triggers, and `cascade`
 * reaches `user_badges`, `user_degrees` and `activity_events` — which
 * reference `badges` — in one statement.
 *
 * Safe only because this module refuses to run against anything but a
 * database whose name says "test" (see main()).
 */
async function clearAwardableState(client: pg.PoolClient): Promise<void> {
  await client.query('truncate table badges, degrees cascade');
}

/**
 * The uuid migration 0004 seeds as DEV_ACTOR. Every phase-1..5 progress and
 * activity row points at it, and policy/can.ts names it, so it is the one
 * account that must survive a reset.
 */
const DEV_ACTOR_ID = '00000000-0000-0000-0000-000000000001';

/**
 * Removes every account except the seeded DEV_ACTOR, so a run starts from a
 * known population rather than an accumulated one.
 *
 * Same failure mode as the stale badges above, found the same way. vitest and
 * Playwright share one TEST_DATABASE_URL and both create accounts; nothing
 * removed them, so they accumulated — 2,354 of them by the time this was
 * written. `/admin/people` renders that list, and the accessibility spec's
 * axe scan of it walks every row: the scan had grown to 18-20s against a 30s
 * test timeout, and eventually tipped over it. The spec was not flaky; it was
 * measuring a database that kept getting bigger.
 *
 * Ordered after clearAwardableState deliberately: that truncates
 * `activity_events` (via its FK to `badges`), so no account has history left
 * and this plain DELETE cannot hit the append-only trigger. Everything else
 * follows each FK's own rule — personal rows cascade, `courses.owner_id` and
 * `invites.issued_by` go null.
 *
 * Safe only because this module refuses to run against anything but a
 * database whose name says "test" (see main()).
 */
async function clearAccumulatedAccounts(client: pg.PoolClient): Promise<void> {
  await client.query(`delete from users where id <> $1`, [DEV_ACTOR_ID]);
}

/**
 * Removes every invitation, so `/invites` starts each run at the three this
 * seed issues rather than at every one any run ever issued.
 *
 * THE SAME FAILURE MODE AS `clearAccumulatedAccounts`, ONE TABLE OVER, AND IT
 * SURVIVED THAT FIX. That function's own comment notes `invites.issued_by`
 * goes null when an account goes — which is exactly why deleting accounts
 * never removed the invitations: the rows outlive their issuer, orphaned but
 * still rendered. 336 of them had piled up by the time this was written, and
 * `/invites` renders all of them, so `a11y.spec.ts`'s axe scan of that page
 * walks every row. It had reached 31s against a 30s timeout — failing, then
 * passing in isolation, and looking for all the world like a flake. It was
 * measuring a database that kept getting bigger, the same way `/admin/people`
 * was.
 *
 * Ordered before the `issueFreshPlatformInvite` calls below, so the three the
 * harness actually needs are re-created immediately after the wipe.
 */
async function clearAccumulatedInvites(client: pg.PoolClient): Promise<void> {
  await client.query('delete from invites');
}

/** Creates/refreshes every fixture the Playwright harness needs. Safe to call repeatedly. */
export async function seedE2eFixtures(pool: pg.Pool): Promise<E2eFixtures> {
  const client = await pool.connect();
  try {
    await clearAwardableState(client);
    await clearAccumulatedAccounts(client);
    await clearAccumulatedInvites(client);
    const { courseId, courseSlug, lessonSlug } = await ensureCourseModuleLesson(client);
    await ensureUnownedHiddenCourse(client);
    await ensureDegree(client, courseSlug);
    const issuerId = await ensureIssuer(client);
    const invite = await issueFreshPlatformInvite(client, issuerId, E2E_INVITE_EMAIL);
    const a11yInvite = await issueFreshPlatformInvite(client, issuerId, E2E_A11Y_INVITE_EMAIL);
    const burnInvite = await issueFreshPlatformInvite(client, issuerId, E2E_BURN_INVITE_EMAIL);
    const viewportUserId = await ensureViewportUser(client);
    await ensureTeacherUser(client, courseSlug);
    const exercise = await ensureExerciseSubmission(client, courseId, viewportUserId);
    await ensureDeletableUser(client);
    await ensureAvatarUser(client);
    await ensureFeedUser(client, courseId);
    await ensureHomeUser(client, courseId);
    await ensureSessionUser(client, courseId);
    await ensurePasswordUsers(client);
    return {
      courseSlug,
      lessonSlug,
      unownedCourseSlug: E2E_UNOWNED_COURSE_SLUG,
      invite,
      viewportUser: { email: E2E_VIEWPORT_EMAIL, password: E2E_VIEWPORT_PASSWORD },
      adminUser: { email: E2E_ISSUER_EMAIL, password: E2E_ADMIN_PASSWORD },
      teacherUser: { email: E2E_TEACHER_EMAIL, password: E2E_TEACHER_PASSWORD },
      a11yInvite: { acceptPath: a11yInvite.acceptPath },
      burnInvite: {
        email: E2E_BURN_INVITE_EMAIL,
        token: burnInvite.token,
        acceptPath: burnInvite.acceptPath,
      },
      exerciseSubmission: {
        courseSlug,
        lessonSlug: exercise.lessonSlug,
        studentUserId: viewportUserId,
      },
      deletableUser: {
        email: E2E_DELETABLE_EMAIL,
        password: E2E_DELETABLE_PASSWORD,
        handle: E2E_DELETABLE_HANDLE,
      },
      avatarUser: {
        email: E2E_AVATAR_EMAIL,
        password: E2E_AVATAR_PASSWORD,
        handle: E2E_AVATAR_HANDLE,
      },
      passwordUser: {
        email: E2E_PASSWORD_EMAIL,
        password: E2E_PASSWORD_PASSWORD,
        handle: E2E_PASSWORD_HANDLE,
      },
      passwordAdmin: {
        email: E2E_PASSWORD_ADMIN_EMAIL,
        password: E2E_PASSWORD_ADMIN_PASSWORD,
        handle: E2E_PASSWORD_ADMIN_HANDLE,
      },
      sessionUser: {
        email: E2E_SESSION_EMAIL,
        password: E2E_SESSION_PASSWORD,
        handle: E2E_SESSION_HANDLE,
      },
      feedUser: {
        email: E2E_FEED_EMAIL,
        password: E2E_FEED_PASSWORD,
        handle: E2E_FEED_HANDLE,
      },
      homeUser: {
        email: E2E_HOME_EMAIL,
        password: E2E_HOME_PASSWORD,
        handle: E2E_HOME_HANDLE,
      },
    };
  } finally {
    client.release();
  }
}

const FIXTURES_OUT_FILE = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  '../../e2e/.fixtures.json',
);

async function main(): Promise<void> {
  if (existsSync('.env')) {
    process.loadEnvFile('.env');
  }

  const connectionString = process.env.DATABASE_URL;
  if (!connectionString) {
    console.error('DATABASE_URL is not set');
    process.exitCode = 1;
    return;
  }

  // This script DELETEs rows (issueFreshPlatformInvite) to stay idempotent
  // across repeated local runs. That is fine for a disposable test
  // database and never fine for anything else, so it refuses to run
  // against a database whose name doesn't say "test" — the same shape of
  // guard as CLAUDE.md's "web must never receive DATABASE_URL", applied to
  // a script rather than a service.
  const { database } = parseConnectionString(connectionString);
  if (!database.toLowerCase().includes('test') && !process.env.E2E_SEED_ALLOW_NON_TEST_DB) {
    console.error(
      `Refusing to run against database ${JSON.stringify(database)}: tools/src/e2e-seed.ts deletes and ` +
        're-creates fixture rows and is meant for a test database only. Point DATABASE_URL at one whose ' +
        'name contains "test", or set E2E_SEED_ALLOW_NON_TEST_DB=1 to override.',
    );
    process.exitCode = 1;
    return;
  }

  const pool = new Pool({ connectionString });
  try {
    const fixtures = await seedE2eFixtures(pool);
    await mkdir(path.dirname(FIXTURES_OUT_FILE), { recursive: true });
    await writeFile(FIXTURES_OUT_FILE, `${JSON.stringify(fixtures, null, 2)}\n`, 'utf8');
    console.log(
      `Seeded e2e fixtures: course=${fixtures.courseSlug} lesson=${fixtures.lessonSlug} invite=${fixtures.invite.email}`,
    );
    console.log(`Fixture manifest written to ${FIXTURES_OUT_FILE}`);
  } finally {
    await pool.end();
  }
}

const isMain = process.argv[1] !== undefined && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);
if (isMain) {
  main().catch((err: unknown) => {
    console.error(err);
    process.exitCode = 1;
  });
}
