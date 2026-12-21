// The typed face of e2e/fixtures.json — the ONE file that defines which
// slugs, emails, handles and passwords "the seeded fixtures" mean.
//
// WHY IT EXISTS: these identifiers are used by three things at once — the
// Node seeder (tools/src/e2e-seed.ts), the Go seeder (`learn-api e2e-seed`,
// api-go/internal/e2eseed) and the Playwright specs here. Defined in any one
// of those places they drift into "the spec's email" vs "the other CLI's
// email"; defined here, every consumer reads the same JSON (Go embeds a
// committed copy pinned byte-for-byte by internal/e2eseed/drift_test.go;
// Node reads this file's path at runtime). Change an identifier by editing
// fixtures.json — nothing here needs to change unless you add a key.
//
// The per-fixture WHY comments below moved with the constants they describe:
// they explain what each account protects against, which is now data about
// this file's exports rather than about either seeder.

import { readFileSync } from 'node:fs';

export interface E2eFixtureAccount {
  email: string;
  handle: string;
  password: string;
  /** users.display_name as seeded. */
  displayName: string;
}

/** The shape of e2e/fixtures.json. Mirrored by api-go/internal/e2eseed and tools/src/e2e-seed.ts. */
export interface E2eFixturesFile {
  inviteTtlDays: number;
  course: {
    slug: string;
    title: string;
    subtitle: string;
    tag: string;
    moduleKey: string;
    moduleTitle: string;
    lessonKey: string;
  };
  unownedCourse: { slug: string; title: string; subtitle: string };
  degree: { slug: string; title: string; description: string };
  issuer: { email: string; handle: string; displayName: string };
  adminPassword: string;
  inviteEmail: string;
  a11yInviteEmail: string;
  burnInviteEmail: string;
  viewportUser: E2eFixtureAccount;
  teacherUser: E2eFixtureAccount;
  exerciseModule: { key: string; title: string };
  exerciseLessonKey: string;
  deletableUser: E2eFixtureAccount;
  avatarUser: E2eFixtureAccount;
  passwordUser: E2eFixtureAccount;
  passwordAdmin: E2eFixtureAccount;
  sessionUser: E2eFixtureAccount;
  feedUser: E2eFixtureAccount;
  homeUser: E2eFixtureAccount;
  lessonMarkdown: string;
  lessonSourcePath: string;
  exerciseMarkdown: string;
  exerciseSourcePath: string;
}

/**
 * What one seed run produced, written to e2e/.fixtures.json by both seeders
 * (tools/src/e2e-seed.ts and `learn-api e2e-seed`) and read back by every
 * spec. The static identifiers above say WHICH fixtures exist; this says what
 * THIS database handed out — fresh invite tokens, generated slugs, ids.
 */
export interface E2eFixtures {
  courseSlug: string;
  lessonSlug: string;
  /** admin-courses.spec.ts: a hidden, unowned course — see E2E_UNOWNED_COURSE_SLUG. */
  unownedCourseSlug: string;
  invite: {
    email: string;
    /** Plaintext, valid exactly once per seed run — see issueFreshPlatformInvite in tools/src/e2e-seed.ts. */
    token: string;
    acceptPath: string;
  };
  /** Phase 15 task 3: sign in with these rather than consuming `invite`. */
  viewportUser: {
    email: string;
    password: string;
  };
  /** Phase 15 task 4: sign in as the admin who issued `invite`, to reach /admin/* and /invites. */
  adminUser: {
    email: string;
    password: string;
  };
  /** Phase 15 task 4: sign in as the teacher who owns `courseSlug`, to reach /grading and /invites. */
  teacherUser: {
    email: string;
    password: string;
  };
  /** Phase 15 task 4: a live, never-consumed invite distinct from `invite` — see FIXTURES.a11yInviteEmail. */
  a11yInvite: {
    acceptPath: string;
  };
  /**
   * Phase 17: the invite link invite-link.spec.ts spends. Single-use by
   * design, so nothing else may touch it.
   */
  burnInvite: {
    email: string;
    token: string;
    acceptPath: string;
  };
  /** Phase 15 task 4: the grading view — a real submitted exercise, owned by `teacherUser`, submitted by `viewportUser`. */
  exerciseSubmission: {
    courseSlug: string;
    lessonSlug: string;
    studentUserId: string;
  };
  /** A student whose password the password spec changes. Nothing else may sign in as it. */
  passwordUser: { email: string; password: string; handle: string };
  /** An ADMIN whose password the password spec changes — the role the bug was reported for. */
  passwordAdmin: { email: string; password: string; handle: string };
  /** A student nothing else signs in as, so the refresh spec's token family is undisturbed. */
  sessionUser: {
    email: string;
    password: string;
    handle: string;
  };
  /** A student enrolled but with nothing completed, for the stale-dashboard spec. */
  feedUser: {
    email: string;
    password: string;
    handle: string;
  };
  /** A student enrolled, with one activity event and nothing finished, for the Home spec. */
  homeUser: {
    email: string;
    password: string;
    handle: string;
  };
  /** Phase 12 (§11.1): a student dedicated to the avatar spec's mutations. */
  avatarUser: {
    email: string;
    password: string;
    handle: string;
  };
  deletableUser: {
    email: string;
    password: string;
    handle: string;
  };
}

// Read at runtime rather than statically imported so the same loader works
// under every consumer's TS pipeline (Playwright's transpiler, vitest and a
// bare `node tools/src/e2e-seed.ts`), none of which is configured to inline
// JSON across project boundaries.
export const FIXTURES = JSON.parse(
  readFileSync(new URL('./fixtures.json', import.meta.url), 'utf8'),
) as E2eFixturesFile;

const f = FIXTURES;

export const E2E_COURSE_SLUG = f.course.slug;
/** Phase 3 (catalog.spec.ts): the one tag the seeded course carries. */
export const E2E_COURSE_TAG = f.course.tag;

/**
 * The admin course-management spec's fixture: a course exactly as a fresh
 * import leaves it — `visibility` at its column default 'hidden' (migration
 * 0008) and `owner_id` at its default null (migration 0007) — because
 * nothing else in the seed produces that combination. The seeders'
 * course/lesson step deliberately forces E2E_COURSE_SLUG to 'open' so the
 * catalog spec can see it, and gives it a teacher owner; this is the one
 * course meant to stay hidden and unowned between runs, which is the whole
 * state admin-courses.spec.ts exists to publish out of.
 */
export const E2E_UNOWNED_COURSE_SLUG = f.unownedCourse.slug;

/** The address that issues the fixture invites; also the harness's admin session (see E2E_ADMIN_PASSWORD). */
export const E2E_ISSUER_EMAIL = f.issuer.email;
/**
 * Phase 15 task 4 (accessibility pass): the issuer account already exists
 * as an admin purely to issue the platform invites. Giving it a password too
 * means the suite can sign in as an admin to reach /admin/* and the admin
 * half of /invites without inventing a second admin identity — there is
 * nothing role-specific left to model once it can log in, it already carries
 * the 'admin' row.
 */
export const E2E_ADMIN_PASSWORD = f.adminPassword;

/** The address Phase 15 task 2's "register via invite" journey registers as. */
export const E2E_INVITE_EMAIL = f.inviteEmail;

/**
 * Phase 15 task 3 (viewport specs): an already-registered account with a
 * known password, distinct from E2E_INVITE_EMAIL.
 *
 * The invite above is single-use (invites are single-use by design, §13)
 * and task 2's core-journeys spec is the one thing allowed to consume it —
 * two specs racing to accept the same token would mean whichever runs
 * second gets a 410 and no session. Viewport specs need a session too (the
 * heatmap and feed are behind auth, design §10/§13) but have no need to
 * exercise registration itself — that is task 2's job — so this fixture
 * skips straight to a signed-in state via the login form instead of
 * spending the invite.
 */
export const E2E_VIEWPORT_EMAIL = f.viewportUser.email;
export const E2E_VIEWPORT_HANDLE = f.viewportUser.handle;
export const E2E_VIEWPORT_PASSWORD = f.viewportUser.password;

/**
 * Phase 15 task 4: an already-registered teacher, same idiom as
 * E2E_VIEWPORT_* — signs in through the login form, never through an
 * invite. The seeders make it the owner of E2E_COURSE_SLUG so task 4 can
 * reach /grading and the teacher half of /invites, and so the course page's
 * owner-only controls have a real owner session to render for. Course READ
 * access is unconditional on ownership for 'open' visibility
 * (api/src/policy/can.ts) — handing this course an owner cannot change what
 * task 2/3's specs already see as an anonymous/student viewer.
 */
export const E2E_TEACHER_EMAIL = f.teacherUser.email;
export const E2E_TEACHER_HANDLE = f.teacherUser.handle;
export const E2E_TEACHER_PASSWORD = f.teacherUser.password;

/**
 * A disposable account, seeded ONLY so the account-deletion e2e spec has
 * something real to actually delete. Every other fixture user (`viewportUser`,
 * `teacherUser`, the issuer) is depended on by other specs — viewport.spec.ts
 * and a11y.spec.ts both sign in as `viewportUser`, for instance — so deleting
 * one of those mid-suite would break every spec that runs after it in the
 * same worker. This account has no such dependents: nothing else in e2e/ ever
 * signs in as it, enrols it, or reads its data.
 *
 * Re-created (not merely upserted-and-left) on every seed run by deleting any
 * leftover account first — because `playwright.config.ts` sets
 * `reuseExistingServer: false`, every `npm run e2e` invocation re-seeds from
 * scratch, so "the account the previous run's deletion spec deleted" and
 * "the account this run's deletion spec expects to find" are the same
 * identity across runs only because that reset makes it so.
 */
export const E2E_DELETABLE_EMAIL = f.deletableUser.email;
export const E2E_DELETABLE_HANDLE = f.deletableUser.handle;
export const E2E_DELETABLE_PASSWORD = f.deletableUser.password;

/**
 * Phase 12 (§11.1): a student who exists only to have their avatar changed.
 *
 * A DEDICATED account rather than reusing `viewportUser`, for the same
 * reason `deletableUser` is one: the avatar spec MUTATES the account it signs
 * in as, and `viewportUser` is depended on, live, by viewport.spec.ts and
 * a11y.spec.ts running in other workers at the same moment
 * (`fullyParallel: true`). Swapping that account's face mid-scan is the kind
 * of cross-file coupling that produces a failure in a spec that never
 * mentioned avatars.
 *
 * Reset on every seed run so a leftover upload from a previous run does not
 * make "starts on the identicon" false.
 */
export const E2E_AVATAR_EMAIL = f.avatarUser.email;
export const E2E_AVATAR_HANDLE = f.avatarUser.handle;
export const E2E_AVATAR_PASSWORD = f.avatarUser.password;

/**
 * Two accounts whose CREDENTIAL is the subject, for the password spec.
 *
 * Dedicated, and for a blunter reason than the other fixtures: that spec
 * changes the password. Pointing it at a shared account would leave every
 * other spec unable to sign in, and the failure would look like a broken
 * login rather than a fixture collision.
 *
 * Two of them because the bug that prompted the feature was an ADMIN having
 * no way to change their password — the account screen returned early for
 * admins with a single sentence — so the admin path needs its own coverage.
 */
export const E2E_PASSWORD_EMAIL = f.passwordUser.email;
export const E2E_PASSWORD_HANDLE = f.passwordUser.handle;
export const E2E_PASSWORD_PASSWORD = f.passwordUser.password;

/** The ADMIN half of the password spec — see E2E_PASSWORD_EMAIL above. */
export const E2E_PASSWORD_ADMIN_EMAIL = f.passwordAdmin.email;
export const E2E_PASSWORD_ADMIN_HANDLE = f.passwordAdmin.handle;
export const E2E_PASSWORD_ADMIN_PASSWORD = f.passwordAdmin.password;

/**
 * A student whose SESSION is the subject, for the refresh spec.
 *
 * Dedicated for a reason specific to auth: `login` calls
 * `revokeDeviceSessions` (api/src/routes/auth.ts) to kill the same device's
 * previous session rather than leave a second live family behind. Six specs
 * sign in as `viewportUser`, so any of them running concurrently revokes the
 * refresh-token family another one is mid-way through testing — the refresh
 * then correctly returns 401 and the spec fails for a reason that has
 * nothing to do with refresh.
 */
export const E2E_SESSION_EMAIL = f.sessionUser.email;
export const E2E_SESSION_HANDLE = f.sessionUser.handle;
export const E2E_SESSION_PASSWORD = f.sessionUser.password;

/**
 * A student who has read nothing yet, for the stale-dashboard spec.
 *
 * Dedicated and RESET every run for one reason: the spec's whole subject is
 * what the dashboard shows immediately after a lesson is completed for the
 * FIRST time. An account that already completed it in a previous run would
 * make the assertion pass without the write under test happening at all.
 */
export const E2E_FEED_EMAIL = f.feedUser.email;
export const E2E_FEED_HANDLE = f.feedUser.handle;
export const E2E_FEED_PASSWORD = f.feedUser.password;

/**
 * The account HOME is measured against, for home.spec.ts.
 *
 * Dedicated, and for the reason every other dedicated fixture in this file
 * is: home.spec.ts asserts on a WHOLE SCREEN — resume banner, streak, this
 * week, feed rows, two numbered Up next rows, one course row at 0/2 — and
 * every one of those numbers moves the moment another spec completes a
 * lesson for the account. `feedUser` is the closest existing fit and is
 * exactly the wrong one: stale-dashboard.spec.ts marks a lesson complete as
 * it, in another worker, under `fullyParallel`.
 *
 * SEEDED WITH ONE ACTIVITY EVENT, not zero. The M1 artboard's Home is a
 * populated screen and four of its blocks are empty without history: the
 * feed has no rows, `currentStreak` is 0, "this week" is 0, and
 * `pickCurrentCourse` has no recency signal to read. A `course_enrolled`
 * event is the one the enrolment would really have written, so this is the
 * state a reader reaches by joining a course — not a state the app cannot
 * produce.
 *
 * NO LESSON IS COMPLETED. Leaving both lessons unfinished is what gives Up
 * next its two rows (UP_NEXT_COUNT in web/app/me/page.tsx) and the course
 * row its 0/2 — the artboard draws two Up next rows, and this fixture is
 * the only place in the suite that can show them.
 */
export const E2E_HOME_EMAIL = f.homeUser.email;
export const E2E_HOME_HANDLE = f.homeUser.handle;
export const E2E_HOME_PASSWORD = f.homeUser.password;

/**
 * Phase 4 (design import): the one degree the suite seeds, naming
 * E2E_COURSE_SLUG as its sole requirement and no electives.
 *
 * WHY THIS COURSE. `listDegreeProgress` (api/src/progression/views.ts)
 * joins EVERY row of `degrees` against whichever user asks — degrees are
 * instance-wide curriculum objects, not enrolments, so there is no per-user
 * scoping to lean on. Naming E2E_COURSE_SLUG means `homeUser` — already
 * enrolled in it, already dedicated, already documented above as having
 * finished nothing — gets a real, honest "0 of 1 courses complete" for
 * home.spec.ts's degree-card assertion, without a second course fixture.
 *
 * THE BLAST RADIUS THIS FIXTURE DOES NOT SOLVE ON ITS OWN: naming a course
 * does not stop `/me/degrees` from answering non-empty for every OTHER
 * account too — `avatarUser`, `viewportUser`, anyone — since the query
 * above has no enrolment filter at all. The owner-view profile
 * (web/app/u/[handle]/page.tsx) calls that same endpoint for whichever
 * account is looking at its own profile, so left unfiltered this would put
 * a "0% complete" Degrees section on profile-empty.spec.ts's `avatarUser`
 * and viewport.spec.ts / a11y.spec.ts's `viewportUser` — exactly the
 * collision this phase owns. See DegreesSection.tsx's `hasRealProgress` for
 * the fix: a degree only counts as OWNER content once there is something
 * real to show toward it.
 */
export const E2E_DEGREE_SLUG = f.degree.slug;
export const E2E_DEGREE_TITLE = f.degree.title;
