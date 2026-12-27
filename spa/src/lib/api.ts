import type { components } from './api-types';
import { AuthRequiredError, ForbiddenError, classifyStatus } from './api-errors';

/*
 * THE BROWSER API CLIENT (ported from the retired Next app's client for the
 * SPA). Same exported functions and types as that client - this file is a
 * transport swap only: every call is now a same-origin browser fetch to the
 * Go binary that also serves spa/dist (LEARN_WEB_DIR, W1), with
 * `credentials: 'same-origin'` so the session cookies ride along natively.
 * The old next/headers cookie and x-forwarded-for forwarding existed purely
 * because web's calls were server-to-server; there is no middle hop any more,
 * which also means the per-IP rate limiter of design 13 now sees the visitor
 * directly. Cookie relay (web's auth-cookies.ts) is gone for the same reason:
 * Set-Cookie from login/logout lands in the browser jar on its own.
 *
 * Sessions are server-side (gokit): there is no access token to renew and no
 * refresh endpoint, so a 401 here means exactly "signed out" and becomes an
 * `AuthRequiredError` - loaders route to /login from it, as they always did.
 * Some doc comments below still say "the Next.js server"; that phrasing is a
 * port artifact, every function's error posture is unchanged from web's client.
 */

export type CourseSummary = components['schemas']['CourseSummary'];
export type CourseDetail = components['schemas']['CourseDetail'];
export type CourseManageSummary = components['schemas']['CourseManageSummary'];
export type CourseOwner = components['schemas']['CourseOwner'];
export type CoursePerson = components['schemas']['CoursePerson'];
export type Enrolment = components['schemas']['Enrolment'];
export type Lesson = components['schemas']['Lesson'];
export type LessonSummary = components['schemas']['LessonSummary'];
export type Heatmap = components['schemas']['Heatmap'];
export type HeatmapDay = components['schemas']['HeatmapDay'];
export type ActivityEvent = components['schemas']['ActivityEvent'];
export type ActivityEventType = components['schemas']['ActivityEventType'];
export type CourseProgressSummary = components['schemas']['CourseProgressSummary'];
export type EnrolledCourse = components['schemas']['EnrolledCourse'];
export type LessonProgressDetail = components['schemas']['LessonProgressDetail'];
export type ProgressState = components['schemas']['ProgressState'];
export type QuizSubmitRequest = components['schemas']['QuizSubmitRequest'];
export type QuizSubmitResult = components['schemas']['QuizSubmitResult'];
export type Submission = components['schemas']['Submission'];
export type SubmissionAnnotationInput = components['schemas']['SubmissionAnnotationInput'];
export type GradingQueueItem = components['schemas']['GradingQueueItem'];
export type GradeRequest = components['schemas']['GradeRequest'];
export type BadgeProgress = components['schemas']['BadgeProgress'];
export type DegreeProgress = components['schemas']['DegreeProgress'];
export type DegreeRequirement = components['schemas']['DegreeRequirement'];
export type CriterionProgress = components['schemas']['CriterionProgress'];
export type AwardNotice = components['schemas']['AwardNotice'];
export type AwardedBadge = components['schemas']['AwardedBadge'];
export type AwardedDegree = components['schemas']['AwardedDegree'];
export type Me = components['schemas']['Me'];
export type AccountExport = components['schemas']['AccountExport'];
export type AccountExportProfile = components['schemas']['AccountExportProfile'];
export type Profile = components['schemas']['Profile'];
export type ProfileSections = components['schemas']['ProfileSections'];
export type ProfileSettings = components['schemas']['ProfileSettings'];
export type ProfileSettingsUpdateRequest = components['schemas']['ProfileSettingsUpdateRequest'];
export type ProfileVisibility = components['schemas']['ProfileVisibility'];
export type ProfileSection = components['schemas']['ProfileSection'];
export type ProfileAvatar = components['schemas']['ProfileAvatar'];
export type SectionVisibility = components['schemas']['SectionVisibility'];
export type ProfileBadge = components['schemas']['ProfileBadge'];
export type ProfileDegree = components['schemas']['ProfileDegree'];
export type ProfileCourse = components['schemas']['ProfileCourse'];
export type ProfileActivityEvent = components['schemas']['ProfileActivityEvent'];
export type ImportRunSummary = components['schemas']['ImportRunSummary'];
export type ImportProgressEvent = components['schemas']['ImportProgressEvent'];
export type ImportCounts = components['schemas']['ImportCounts'];
export type AuthUser = components['schemas']['AuthUser'];
export type AuditEntry = components['schemas']['AuditEntry'];
export type AccountRequest = components['schemas']['AccountRequest'];
export type SearchResults = components['schemas']['SearchResults'];
export type SearchCourseGroup = components['schemas']['SearchCourseGroup'];
export type SearchHit = components['schemas']['SearchHit'];

// Re-exported so callers (Server Components deciding whether to redirect to
// /login) never need to import from ./api-errors directly — api.ts is the
// one seam that talks to the API, and this is the one error it can throw
// that isn't just "something is broken" (Task B).
export { AuthRequiredError, ForbiddenError } from './api-errors';

const API_BASE = ''; // same origin: learn-api serves spa/dist and /api/v1 together

function rawFetch(path: string, init: RequestInit = {}): Promise<Response> {
  return fetch(`${API_BASE}${path}`, { cache: 'no-store', credentials: 'same-origin', ...init });
}

/**
 * The one place every session-bearing GET/probe goes through - same contract
 * as web's apiFetch (401/403 become AuthRequiredError/ForbiddenError, other
 * statuses are left to callers). With server-side sessions a 401 is final:
 * the cookie is http-only and sliding-expiry is the API's middleware's job,
 * so there is nothing for this client to retry.
 */
async function apiFetch(path: string, init: RequestInit = {}): Promise<Response> {
  const res = await rawFetch(path, init);
  const outcome = classifyStatus(res.status);
  if (outcome === 'auth-required' || outcome === 'forbidden') {
    // Drain before throwing: the thrown error carries no Response, so this is
    // the last chance anyone gets to read this body — and an unread fetch
    // response stays open in Chromium forever. A request left
    // unread never finishes and Playwright's `waitUntil: 'networkidle'`
    // (diagram.spec.ts) hangs for the life of the page.
    await res.text().catch(() => undefined);
    // ForbiddenError extends AuthRequiredError, so every `instanceof
    // AuthRequiredError` probe below still catches it.
    throw outcome === 'auth-required' ? new AuthRequiredError() : new ForbiddenError();
  }
  return res;
}

export async function fetchCourses(): Promise<CourseSummary[]> {
  const res = await apiFetch('/api/v1/courses');
  if (!res.ok) {
    throw new Error(`Failed to fetch courses: ${res.status}`);
  }
  return (await res.json()) as CourseSummary[];
}

export async function fetchCourse(courseSlug: string): Promise<CourseDetail | null> {
  const res = await apiFetch(`/api/v1/courses/${encodeURIComponent(courseSlug)}`);
  if (res.status === 404) {
    return null;
  }
  if (!res.ok) {
    throw new Error(`Failed to fetch course "${courseSlug}": ${res.status}`);
  }
  return (await res.json()) as CourseDetail;
}

/**
 * Full-text search across lesson titles and prose, grouped by course
 * (design §16, plan Phase 16). `limit` is left to the API's own default
 * (20) when omitted.
 *
 * A blank `q` is not special-cased here: the API itself returns `{ query:
 * '', groups: [] }` for one (api-go/internal/search's own comment — "a
 * blank box is not an error and not 'everything' — it is no results"), so
 * there is nothing for this client to short-circuit.
 */
export async function fetchSearch(q: string, limit?: number): Promise<SearchResults> {
  const params = new URLSearchParams({ q });
  if (limit !== undefined) params.set('limit', String(limit));
  const res = await apiFetch(`/api/v1/search?${params.toString()}`);
  if (!res.ok) {
    throw new Error(`Failed to search: ${res.status}`);
  }
  return (await res.json()) as SearchResults;
}

/** What a change answered: the new state, or why the API refused it. */
export type Result<T> = { ok: true; value: T } | { ok: false; message: string };

async function send<T>(
  method: 'POST' | 'PATCH' | 'DELETE',
  path: string,
  body: unknown,
  fallback: string
): Promise<Result<T>> {
  const res = await rawFetch(path, {
    method,
    ...(body === undefined
      ? {}
      : { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }),
  });
  if (!res.ok) return { ok: false, message: await errorMessage(res, fallback) };
  return { ok: true, value: (await res.json()) as T };
}

const coursePath = (courseSlug: string) => `/api/v1/courses/${encodeURIComponent(courseSlug)}`;

/** Takes a course somebody shared off the actor's own list. The progress stays for when it is shared again. */
export function leaveCourse(courseSlug: string): Promise<Result<Enrolment>> {
  return send(
    'DELETE',
    `${coursePath(courseSlug)}/enrolments`,
    undefined,
    'Could not leave this course.'
  );
}

/** Who a course is shared with, and how far each of them is. Its owner only. */
export async function fetchCoursePeople(courseSlug: string): Promise<CoursePerson[]> {
  const res = await apiFetch(`${coursePath(courseSlug)}/people`);
  if (!res.ok) throw new Error(`Failed to fetch the people of "${courseSlug}": ${res.status}`);
  return (await res.json()) as CoursePerson[];
}

/** Shares a course with a username. It is on their list at once. */
export function shareCourse(courseSlug: string, username: string): Promise<Result<CoursePerson[]>> {
  return send(
    'POST',
    `${coursePath(courseSlug)}/people`,
    { username },
    'Could not share this course.'
  );
}

/** Stops sharing a course with somebody. */
export function unshareCourse(courseSlug: string, userId: string): Promise<Result<CoursePerson[]>> {
  return send(
    'DELETE',
    `${coursePath(courseSlug)}/people/${encodeURIComponent(userId)}`,
    undefined,
    'Could not stop sharing.'
  );
}

/** The courses the actor owns, and for an admin also the ones without an owner. */
export async function fetchManageableCourses(): Promise<CourseManageSummary[]> {
  const res = await apiFetch('/api/v1/courses/manage');
  if (!res.ok) {
    throw new Error(`Failed to fetch manageable courses: ${res.status}`);
  }
  return (await res.json()) as CourseManageSummary[];
}

/** Gives a course to somebody else, by username. */
export function setCourseOwner(courseSlug: string, owner: string): Promise<Result<CourseOwner>> {
  return send('PATCH', coursePath(courseSlug), { owner }, 'Could not change the owner.');
}

/**
 * The actor's activity heatmap. `weeks` is a trailing window ending today;
 * the API clamps it to [1, 53] and zero-fills every day in between, so the UI
 * never infers a gap. We ask for the full year and let CSS decide how much of
 * it is visible without scrolling — see src/lib/heatmap.ts for why.
 */
export async function fetchHeatmap(weeks: number): Promise<Heatmap> {
  const res = await apiFetch(`/api/v1/me/heatmap?weeks=${encodeURIComponent(String(weeks))}`);
  if (!res.ok) {
    throw new Error(`Failed to fetch heatmap: ${res.status}`);
  }
  return (await res.json()) as Heatmap;
}

export async function fetchLesson(courseSlug: string, lessonSlug: string): Promise<Lesson | null> {
  const res = await apiFetch(
    `/api/v1/courses/${encodeURIComponent(courseSlug)}/lessons/${encodeURIComponent(lessonSlug)}`
  );
  if (res.status === 404) {
    return null;
  }
  if (!res.ok) {
    throw new Error(
      `Failed to fetch lesson "${lessonSlug}" in course "${courseSlug}": ${res.status}`
    );
  }
  return (await res.json()) as Lesson;
}

/**
 * The actor's recent activity feed, newest first (design §10). `limit` is
 * left to the API's own default/clamp ([1, 100], default 20) when omitted.
 */
export async function fetchActivity(limit?: number): Promise<ActivityEvent[]> {
  const query = limit !== undefined ? `?limit=${encodeURIComponent(String(limit))}` : '';
  const res = await apiFetch(`/api/v1/me/activity${query}`);
  if (!res.ok) {
    throw new Error(`Failed to fetch activity: ${res.status}`);
  }
  return (await res.json()) as ActivityEvent[];
}

/**
 * The actor's badges — EARNED AND LOCKED, in that order (design §9.3).
 *
 * Locked ones are not filtered out here or in the API: "a badge nobody can
 * see is not a goal", and each carries the scalar progress the dashboard
 * renders as "3 of 5 lessons".
 */
export async function fetchMyBadges(): Promise<BadgeProgress[]> {
  const res = await apiFetch('/api/v1/me/badges');
  if (!res.ok) {
    throw new Error(`Failed to fetch badges: ${res.status}`);
  }
  return (await res.json()) as BadgeProgress[];
}

/** The actor's degrees, earned and in progress (design §9.2). */
export async function fetchMyDegrees(): Promise<DegreeProgress[]> {
  const res = await apiFetch('/api/v1/me/degrees');
  if (!res.ok) {
    throw new Error(`Failed to fetch degrees: ${res.status}`);
  }
  return (await res.json()) as DegreeProgress[];
}

/**
 * The courses in the sidebar, with progress: the actor's own and the ones shared with them.
 * A refusal is an empty list: the shell renders for every visitor, signed in or not.
 */
export async function fetchMyCourses(): Promise<EnrolledCourse[]> {
  try {
    const res = await apiFetch('/api/v1/me/courses');
    if (!res.ok) {
      throw new Error(`Failed to fetch enrolled courses: ${res.status}`);
    }
    return (await res.json()) as EnrolledCourse[];
  } catch (err) {
    if (err instanceof AuthRequiredError) return [];
    throw err;
  }
}

/** The actor's progress summary for a course: totals, percent, and every lesson's state. */
export async function fetchCourseProgress(
  courseSlug: string
): Promise<CourseProgressSummary | null> {
  const res = await apiFetch(`/api/v1/courses/${encodeURIComponent(courseSlug)}/progress`);
  if (res.status === 404) {
    return null;
  }
  if (!res.ok) {
    throw new Error(`Failed to fetch progress for course "${courseSlug}": ${res.status}`);
  }
  return (await res.json()) as CourseProgressSummary;
}

/** The actor's own profile — id, display name, and effective timezone (design §15). */
export async function fetchMe(): Promise<Me> {
  const res = await apiFetch('/api/v1/me');
  if (!res.ok) {
    throw new Error(`Failed to fetch me: ${res.status}`);
  }
  return (await res.json()) as Me;
}

// =============================================================================
// ACCOUNT EXPORT & DELETION (plan: "Account deletion and data export").
// The API refuses to delete the only admin.
// =============================================================================

/**
 * The actor's own data export (the GET /me/export handler) — everything the
 * instance holds about the account, as one JSON document. Routed through
 * `apiFetch`: a signed-out visitor becomes an `AuthRequiredError`.
 *
 * The actual DOWNLOAD does not call this: a browser download has to be a
 * same-origin navigation (the CSP's `connect-src 'self'` and the API
 * carrying no CORS headers both rule out the browser fetching the API
 * directly — see admin/imports/stream/route.ts's module comment for the
 * same constraint), so app/settings/account/export/route.ts proxies the API
 * response itself, fresh, rather than reusing this call's result.
 */
export async function fetchAccountExport(): Promise<AccountExport> {
  const res = await apiFetch('/api/v1/me/export');
  if (!res.ok) {
    throw new Error(`Failed to fetch account export: ${res.status}`);
  }
  return (await res.json()) as AccountExport;
}

export type DeleteAccountResult = { ok: true } | { ok: false; message: string };

/**
 * Permanently deletes the actor's own account (api-go/internal/auth/me_routes.go).
 * Not routed through `apiFetch`: a 400 (missing or wrong `confirmHandle`) is
 * an ordinary outcome the delete form shows as a message WITHOUT redirecting
 * away — same posture as `gradeSubmission` — not an auth
 * failure.
 *
 * On success the API's own response clears its session cookies; the
 * credentialed browser fetch lets that Set-Cookie land in the jar directly.
 */
export async function deleteMyAccount(confirmHandle: string): Promise<DeleteAccountResult> {
  const res = await rawFetch(`/api/v1/me/account`, {
    method: 'DELETE',
    cache: 'no-store',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ confirmHandle }),
  });
  if (!res.ok) {
    return {
      ok: false,
      message: await errorMessage(res, `Could not delete your account: ${res.status}`),
    };
  }
  return { ok: true };
}

// =============================================================================
// PROFILES (design §11, Phase 12).
// =============================================================================

/**
 * A learner's public profile page (design §11).
 *
 * Deliberately NOT routed through `apiFetch`: this is the one page in the app
 * that a signed-out visitor is supposed to be able to read, so a missing
 * session must render the anonymous view rather than redirect to /login. The
 * session cookie is still forwarded when there IS one — that is what makes
 * the API serve the owner's or a peer's view instead.
 *
 * 404 becomes null: an unknown handle and an account with no learner profile
 * answer identically by design, and the page renders Next's notFound() for
 * both.
 */
export async function fetchProfile(handle: string): Promise<Profile | null> {
  const res = await rawFetch(`/api/v1/profiles/${encodeURIComponent(handle)}`, {
    cache: 'no-store',
  });
  if (res.status === 404) {
    return null;
  }
  if (!res.ok) {
    throw new Error(`Failed to fetch profile "${handle}": ${res.status}`);
  }
  return (await res.json()) as Profile;
}

/** The actor's own profile settings — bio, noindex, and the five section toggles. */
export async function fetchProfileSettings(): Promise<ProfileSettings> {
  const res = await apiFetch('/api/v1/me/profile');
  if (!res.ok) {
    throw new Error(`Failed to fetch profile settings: ${res.status}`);
  }
  return (await res.json()) as ProfileSettings;
}

/**
 * Saves any subset of the actor's profile settings. Not routed through
 * `apiFetch`: a 400 (an unknown section, an over-long bio) is an ordinary
 * outcome the settings form shows as a message, not an auth failure.
 */
export async function updateProfileSettings(
  body: ProfileSettingsUpdateRequest
): Promise<ProfileSettings> {
  const res = await rawFetch(`/api/v1/me/profile`, {
    method: 'PATCH',
    cache: 'no-store',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
  if (!res.ok) {
    throw new Error(await errorMessage(res, `Failed to save profile settings: ${res.status}`));
  }
  return (await res.json()) as ProfileSettings;
}

/**
 * Uploads a new avatar (§11.1). The body is the raw image bytes and the
 * content type is the one the browser reported for the chosen file — the API
 * decides the real format from the file's own magic bytes and refuses
 * anything outside its allowlist, so this header is a routing hint, not a
 * claim anyone trusts.
 *
 * Not routed through `apiFetch`: a 400 (wrong format) or 413 (too big) is an
 * ordinary outcome the settings form shows as a message, not an auth failure
 * to redirect on.
 */
export async function uploadAvatar(
  bytes: ArrayBuffer,
  contentType: string
): Promise<ProfileAvatar> {
  const res = await rawFetch(`/api/v1/me/avatar`, {
    method: 'PUT',
    cache: 'no-store',
    headers: { 'Content-Type': contentType },
    body: bytes,
  });
  if (!res.ok) {
    throw new Error(await errorMessage(res, `Failed to upload the image: ${res.status}`));
  }
  return (await res.json()) as ProfileAvatar;
}

/** Reverts the actor to their generated identicon. Idempotent (§11.1). */
export async function removeAvatar(): Promise<void> {
  const res = await rawFetch(`/api/v1/me/avatar`, {
    method: 'DELETE',
    cache: 'no-store',
  });
  if (!res.ok) {
    throw new Error(await errorMessage(res, `Failed to remove the image: ${res.status}`));
  }
}

/** Import run history, newest first (design plan phase 5's admin screen). */
export async function fetchImportRuns(limit?: number): Promise<ImportRunSummary[]> {
  const query = limit !== undefined ? `?limit=${encodeURIComponent(String(limit))}` : '';
  const res = await apiFetch(`/api/v1/admin/import-runs${query}`);
  if (!res.ok) {
    throw new Error(`Failed to fetch import runs: ${res.status}`);
  }
  return (await res.json()) as ImportRunSummary[];
}

/** The audit log, newest first (design §12), optionally filtered to one action. */
export async function fetchAuditLog(
  options: { limit?: number; action?: string } = {}
): Promise<AuditEntry[]> {
  const params = new URLSearchParams();
  if (options.limit !== undefined) params.set('limit', String(options.limit));
  if (options.action) params.set('action', options.action);
  const query = params.toString();
  const res = await apiFetch(`/api/v1/admin/audit${query ? `?${query}` : ''}`);
  if (!res.ok) {
    throw new Error(`Failed to fetch the audit log: ${res.status}`);
  }
  return (await res.json()) as AuditEntry[];
}

// =============================================================================
// IN-APP SSO SETTINGS (gokit ssoconfig, api-go/internal/auth/adminsso.go).
//
// The read goes through `apiFetch` like every admin screen: a signed-out
// visitor or somebody who is no admin and types /settings/sso meets the shell's own redirect.
// The two WRITES do not — "this instance configures SSO by environment",
// "the issuer answers no discovery" and "that client_secret is empty" are
// ordinary outcomes the form shows without discarding what the admin typed,
// the same reason `gradeSubmission` bypasses it.
// =============================================================================

export type SsoSettings = components['schemas']['SsoSettingsView'];
export type FeedbackSettings = components['schemas']['FeedbackSettingsView'];
export type FeedbackSettingsPatch = components['schemas']['FeedbackSettingsPatch'];

/** Settings, Feedback (admins): where the Feedback button sends to. Never the key, only key_set. */
export async function fetchFeedbackSettings(): Promise<FeedbackSettings> {
  const res = await apiFetch('/api/v1/admin/feedback');
  if (!res.ok) {
    throw new Error(`Failed to fetch feedback settings: ${res.status}`);
  }
  return (await res.json()) as FeedbackSettings;
}

/** Saves a patch; omit key to keep the stored one, "" removes it. A refusal comes back as `message`. */
export async function saveFeedbackSettings(
  patch: FeedbackSettingsPatch
): Promise<{ ok: true; settings: FeedbackSettings } | { ok: false; message: string }> {
  const res = await rawFetch('/api/v1/admin/feedback', {
    method: 'PUT',
    cache: 'no-store',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(patch),
  });
  if (!res.ok) {
    return {
      ok: false,
      message: await errorMessage(res, `Could not save feedback settings: ${res.status}`),
    };
  }
  return { ok: true, settings: (await res.json()) as FeedbackSettings };
}
export type SsoPatch = components['schemas']['SsoSettingsPatch'];

/**
 * The instance's in-app single sign-on settings. Null answers "this instance
 * cannot offer in-app settings at all" — the API 404s exactly when APP_SECRET
 * is unset (there is no key to seal a client secret under). Env-configured
 * SSO still works then; the page says so rather than pretending to edit it.
 */
export async function fetchSsoSettings(): Promise<SsoSettings | null> {
  const res = await apiFetch('/api/v1/admin/sso');
  if (res.status === 404) {
    return null;
  }
  if (!res.ok) {
    throw new Error(`Failed to fetch SSO settings: ${res.status}`);
  }
  return (await res.json()) as SsoSettings;
}

export type SsoSaveResult = { ok: true; settings: SsoSettings } | { ok: false; message: string };

/**
 * Saves a patch of the in-app SSO settings. An omitted client_secret keeps
 * the stored one — the wire never carries a secret back out, so "unchanged"
 * and "cleared" can only be expressed by absence. A 400
 * naming a field and a 502 discovery failure come back as `message`.
 */
export async function saveSsoSettings(patch: SsoPatch): Promise<SsoSaveResult> {
  const res = await rawFetch('/api/v1/admin/sso', {
    method: 'PUT',
    cache: 'no-store',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(patch),
  });
  if (!res.ok) {
    return {
      ok: false,
      message: await errorMessage(res, `Could not save SSO settings: ${res.status}`),
    };
  }
  return { ok: true, settings: (await res.json()) as SsoSettings };
}

export type SsoTestResult =
  { ok: true; authorizationEndpoint: string } | { ok: false; message: string };

/** Runs OIDC discovery against an issuer without saving anything. */
export async function testSsoIssuer(issuer: string): Promise<SsoTestResult> {
  const res = await rawFetch('/api/v1/admin/sso/test', {
    method: 'POST',
    cache: 'no-store',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ issuer }),
  });
  if (!res.ok) {
    return {
      ok: false,
      message: await errorMessage(res, `Could not reach that issuer: ${res.status}`),
    };
  }
  const body = (await res.json()) as components['schemas']['SsoTestResult'];
  return { ok: true, authorizationEndpoint: body.authorization_endpoint ?? '' };
}

/**
 * The actor's own profile, or null if there is no session — used by the
 * shell (Task D) to decide between "Sign in" and a Sign-out control without
 * a 403 turning into a page-level redirect: the shell renders on every page,
 * signed in or not, so it must never throw where a page's own data-loading
 * would.
 */
export type OidcConfig = components['schemas']['OidcConfig'];

/**
 * Whether the login page offers "Sign in with <name>" (api-go/internal/auth/oidc.go).
 * Anonymous, so a plain fetch rather than apiFetch. A failure reads as "off":
 * the password form must still render when this one call cannot be answered.
 */
export async function fetchOidcConfig(): Promise<OidcConfig> {
  try {
    const res = await rawFetch(`/api/v1/auth/oidc/config`, { cache: 'no-store' });
    if (!res.ok) return { enabled: false, name: null };
    return (await res.json()) as OidcConfig;
  } catch {
    return { enabled: false, name: null };
  }
}

export async function fetchMeOrNull(): Promise<Me | null> {
  try {
    return await fetchMe();
  } catch (err) {
    if (err instanceof AuthRequiredError) return null;
    throw err;
  }
}

async function errorMessage(res: Response, fallback: string): Promise<string> {
  try {
    const body = (await res.json()) as { message?: string };
    return body.message ?? fallback;
  } catch {
    return fallback;
  }
}

/**
 * Marks a lesson complete for the actor. Only `kind: "lesson"` may be
 * completed this way — the API returns 409 for an exercise or quiz, since
 * those complete on submission/passing in later phases. Callers that only
 * ever show this control for `kind === 'lesson'` should not see the 409 in
 * practice, but we surface the API's own message rather than assume.
 */
export async function markLessonComplete(
  courseSlug: string,
  lessonSlug: string
): Promise<LessonProgressDetail> {
  const res = await rawFetch(
    `/api/v1/courses/${encodeURIComponent(courseSlug)}/lessons/${encodeURIComponent(lessonSlug)}/progress`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      cache: 'no-store',
      body: JSON.stringify({ state: 'complete' }),
    }
  );
  if (!res.ok) {
    throw new Error(
      await errorMessage(res, `Failed to mark lesson "${lessonSlug}" complete: ${res.status}`)
    );
  }
  return (await res.json()) as LessonProgressDetail;
}

/**
 * Submits a quiz attempt for scoring (design §9.1: quizzes are
 * machine-scored server-side; the browser never decides pass/fail). On a
 * pass, completes the lesson and emits a quiz_passed activity event —
 * idempotently, so retaking after already passing never double-completes.
 */
export async function submitQuizAttempt(
  courseSlug: string,
  lessonSlug: string,
  answers: QuizSubmitRequest['answers']
): Promise<QuizSubmitResult> {
  const res = await rawFetch(
    `/api/v1/courses/${encodeURIComponent(courseSlug)}/lessons/${encodeURIComponent(lessonSlug)}/quiz`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      cache: 'no-store',
      body: JSON.stringify({ answers }),
    }
  );
  if (!res.ok) {
    throw new Error(
      await errorMessage(res, `Failed to submit quiz for lesson "${lessonSlug}": ${res.status}`)
    );
  }
  return (await res.json()) as QuizSubmitResult;
}

/**
 * The actor's own exercise submission (design §9.4). Like `fetchLesson`,
 * routed through `apiFetch` so a missing/insufficient session redirects to
 * sign-in (Task B) rather than surfacing as an error the lesson page has no
 * way to render. 404 means "not started yet" — a real, common state, not a
 * failure — and becomes `null`, exactly as `fetchCourse` and `fetchLesson`
 * already treat their own 404s.
 */
export async function fetchSubmission(
  courseSlug: string,
  lessonSlug: string
): Promise<Submission | null> {
  const res = await apiFetch(
    `/api/v1/courses/${encodeURIComponent(courseSlug)}/lessons/${encodeURIComponent(lessonSlug)}/submission`
  );
  if (res.status === 404) {
    return null;
  }
  if (!res.ok) {
    throw new Error(`Failed to fetch submission for lesson "${lessonSlug}": ${res.status}`);
  }
  return (await res.json()) as Submission;
}

/**
 * Saves a draft of the actor's exercise submission (design §9.4). Replaces
 * the annotation set wholesale — the caller sends every annotation it wants
 * kept, every save. Not routed through `apiFetch`: like `markLessonComplete`
 * and `submitQuizAttempt`, a refusal here (400 bad anchor, 409 already
 * submitted/returned) is an ordinary outcome the caller (ExercisePanel) shows
 * as a message, not a redirect-worthy auth failure.
 */
export async function saveSubmissionDraft(
  courseSlug: string,
  lessonSlug: string,
  annotations: SubmissionAnnotationInput[]
): Promise<Submission> {
  const res = await rawFetch(
    `/api/v1/courses/${encodeURIComponent(courseSlug)}/lessons/${encodeURIComponent(lessonSlug)}/submission`,
    {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      cache: 'no-store',
      body: JSON.stringify({ annotations }),
    }
  );
  if (!res.ok) {
    throw new Error(
      await errorMessage(
        res,
        `Failed to save submission draft for lesson "${lessonSlug}": ${res.status}`
      )
    );
  }
  return (await res.json()) as Submission;
}

/**
 * Submits the actor's exercise (design §9.1/§9.4). Completes the lesson and
 * freezes the snapshot the reader renders from thereafter. Idempotent on the
 * API side — a retried submit returns the same submission rather than
 * erroring — so this never needs to guard against a double click itself.
 */
export async function submitSubmission(
  courseSlug: string,
  lessonSlug: string
): Promise<Submission> {
  const res = await rawFetch(
    `/api/v1/courses/${encodeURIComponent(courseSlug)}/lessons/${encodeURIComponent(lessonSlug)}/submission/submit`,
    {
      method: 'POST',
      cache: 'no-store',
    }
  );
  if (!res.ok) {
    throw new Error(
      await errorMessage(res, `Failed to submit lesson "${lessonSlug}": ${res.status}`)
    );
  }
  return (await res.json()) as Submission;
}

// =============================================================================
// GRADING (design §9.4, Phase 9). Everything below is the OWNER'S half of
// the submissions API — routes/submissions.ts's grading section.
// =============================================================================

/** Every submission waiting for a grade in the actor's own courses (design §9.4), oldest first. */
export async function fetchGradingQueue(): Promise<GradingQueueItem[]> {
  const res = await apiFetch('/api/v1/grading/queue');
  if (!res.ok) {
    throw new Error(`Failed to fetch grading queue: ${res.status}`);
  }
  return (await res.json()) as GradingQueueItem[];
}

/**
 * The owner's view of one person's submission (design §9.4). Same payload
 * `fetchSubmission` returns to the person themself, including
 * `rubricScores`. Routed through `apiFetch`: a course the actor does not
 * own answers 403 from `submission:grade`, which becomes `AuthRequiredError`
 * here — the grading page redirects to sign-in on it via
 * `withAuthRedirect`, the same treatment every other ownership-gated page in
 * this app already gives a 403 (e.g. `fetchCourse`). 404 means this person
 * has no submission for this lesson — a real, common state (they haven't
 * done the exercise), not a failure — and becomes `null`.
 */
export async function fetchSubmissionForGrading(
  courseSlug: string,
  lessonSlug: string,
  userId: string
): Promise<Submission | null> {
  const res = await apiFetch(
    `/api/v1/courses/${encodeURIComponent(courseSlug)}/lessons/${encodeURIComponent(lessonSlug)}/submissions/${encodeURIComponent(userId)}`
  );
  if (res.status === 404) {
    return null;
  }
  if (!res.ok) {
    throw new Error(`Failed to fetch submission for grading: ${res.status}`);
  }
  return (await res.json()) as Submission;
}

/**
 * Scores rubric criteria and/or adds annotations (replies and top-level
 * flags), then returns the submission (design §9.4, Task C) — every call,
 * including a re-grade, moves `status` to `returned`. Not routed through
 * `apiFetch`: like `saveSubmissionDraft`, a refusal here (400 malformed
 * input or an incomplete rubric, 409 still a draft) is an ordinary outcome
 * the grading form shows as a message WITHOUT discarding what the owner
 * typed, not an auth failure to redirect away from.
 */
export async function gradeSubmission(
  courseSlug: string,
  lessonSlug: string,
  userId: string,
  body: GradeRequest
): Promise<Submission> {
  const res = await rawFetch(
    `/api/v1/courses/${encodeURIComponent(courseSlug)}/lessons/${encodeURIComponent(lessonSlug)}/submissions/${encodeURIComponent(userId)}/grade`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      cache: 'no-store',
      body: JSON.stringify(body),
    }
  );
  if (!res.ok) {
    throw new Error(await errorMessage(res, `Failed to grade submission: ${res.status}`));
  }
  return (await res.json()) as Submission;
}

// =============================================================================
// Task C/D: the four routes that create or destroy a session
// (api-go/internal/auth). Unlike everything above, these are deliberately
// NOT routed through apiFetch: a 401 from a bad login attempt is the whole
// point of the login form, not a bug to redirect away from, and it must
// never surface as an AuthRequiredError. Every response that sets cookies is
// relayed onto web's own response — see auth-cookies.ts's module comment for
// why that has to happen explicitly.
// =============================================================================

export type LoginResult =
  { ok: true; user: AuthUser } | { ok: false; message: string; retryAfterSeconds?: number };

/**
 * Signs in with email + password (Task C). Never throws on an ordinary
 * credential failure — the login form shows the API's own message (design
 * §13: identical whether the account doesn't exist or the password is
 * wrong, so this surfaces it verbatim rather than adding a distinction the
 * API deliberately does not make).
 */
export async function login(
  email: string,
  password: string,
  deviceLabel?: string
): Promise<LoginResult> {
  const res = await rawFetch(`/api/v1/auth/login`, {
    method: 'POST',
    cache: 'no-store',
    // The visitor's address goes with it: §13's limiter counts per IP as
    // well as per account, and without this every login on the instance
    // would share one counter.
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ email, password, deviceLabel }),
  });

  if (res.ok) {
    const body = (await res.json()) as components['schemas']['AuthSessionResponse'];
    return { ok: true, user: body.user };
  }

  const message = await errorMessage(res, 'Could not sign in.');
  if (res.status === 429) {
    const retryAfter = Number(res.headers.get('Retry-After'));
    return {
      ok: false,
      message,
      retryAfterSeconds: Number.isFinite(retryAfter) ? retryAfter : undefined,
    };
  }
  return { ok: false, message };
}

/** Whether somebody can register now. */
export async function fetchRegistrationOpen(): Promise<boolean> {
  const res = await rawFetch('/api/v1/auth/register');
  if (!res.ok) return false;
  return ((await res.json()) as components['schemas']['RegistrationState']).open;
}

/** Asks for an account. It cannot sign in until an admin accepts it. */
export function register(
  account: AccountRequest
): Promise<Result<components['schemas']['RegistrationResult']>> {
  return send('POST', '/api/v1/auth/register', account, 'Could not register.');
}

export type ChangePasswordResult =
  { ok: true } | { ok: false; message: string; retryAfterSeconds?: number };

/**
 * Changes the signed-in account's password.
 *
 * IN THE BROWSER THIS IS AUTOMATIC. The API ends every OTHER session of the
 * account on success and rotates this one (new id, same login) so the stolen-
 * credential case cannot keep a foothold; the credentialed same-origin fetch
 * lets the rotated Set-Cookie land in the jar directly. The session therefore
 * CONTINUES after a password change here, exactly as on web - no sign-out
 * (web's comment described the symptom of losing it: "changing my password
 * logs me out a quarter of an hour later").
 *
 * Forwarded address for the same reason as login: the route is rate-limited
 * per IP as well as per account, and without it every attempt on the
 * instance shares one counter.
 */
export async function changePassword(
  currentPassword: string,
  newPassword: string
): Promise<ChangePasswordResult> {
  const res = await rawFetch(`/api/v1/auth/password`, {
    method: 'POST',
    cache: 'no-store',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ currentPassword, newPassword }),
  });

  if (res.ok) {
    return { ok: true };
  }

  const message = await errorMessage(res, 'Could not change your password.');
  if (res.status === 429) {
    const retryAfter = Number(res.headers.get('Retry-After'));
    return {
      ok: false,
      message,
      retryAfterSeconds: Number.isFinite(retryAfter) ? retryAfter : undefined,
    };
  }
  return { ok: false, message };
}

/**
 * Ends the current session (Task D's Sign-out control). Keyed off the session
 * cookie by the API itself, not the actor, so this always succeeds — signing
 * out is never an error (api-go/internal/auth) — and always clears the cookie
 * to match, even if the API had nothing to revoke.
 */
export async function logout(): Promise<void> {
  await rawFetch(`/api/v1/auth/logout`, { method: 'POST', cache: 'no-store' });
}
