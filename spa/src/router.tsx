import { createBrowserRouter, Outlet, useRouteLoaderData } from 'react-router';
import { fetchCanInvite, fetchCanSearch, fetchIsAdmin, fetchIsTeacher, fetchMeOrNull, fetchMyCourses } from './lib/api';
import type { EnrolledCourse, Me } from './lib/api';
import type { NavAudience } from './lib/nav';
import type { ThemePreference } from './lib/theme';
import { applyTheme, readThemePreference } from './lib/browser-theme';
import Shell from './shell/Shell';
import CatalogPage, { catalogLoader } from './pages/catalog';
import CoursePage, { courseLoader } from './pages/course';
import LessonPage, { lessonLoader } from './pages/lesson/lesson';
import GradingViewPage, { gradingViewLoader } from './pages/lesson/grading';
import SearchPage, { searchLoader } from './pages/search';
import HomePage, { homeLoader } from './home/Home';
import LoginPage, { loginLoader } from './pages/login';
import NoAccessPage, { noAccessLoader } from './pages/no-access';
import NotFoundPage from './pages/not-found';
import ProfilePage, { profileLoader } from './pages/profile';
import ProfileSettingsPage, { profileSettingsLoader } from './pages/settings-profile';
import SettingsAccountPage, { accountSettingsLoader } from './pages/settings-account';
import InvitesPage, { invitesLoader } from './pages/invites';
import InvitePage, { inviteLoader } from './pages/invite';
import AdminImportsPage, { adminImportsLoader } from './pages/admin-imports';
import AdminCoursesPage, { adminCoursesLoader } from './pages/admin-courses';
import AdminPeoplePage, { peopleLoader } from './pages/admin-people';
import AdminAuditPage, { adminAuditLoader } from './pages/admin-audit';
import AdminSsoPage, { adminSsoLoader } from './pages/admin-sso';
import GradingQueuePage, { gradingLoader } from './pages/grading';
import KitchenSinkPage from './pages/kitchen-sink/page';

/*
 * The route table — one entry per page of web/app (see
 * docs/plans/2026-12-18-web-spa-plan.md). The root route IS web's layout.tsx:
 * the same shell on every screen, fetched the same way (session first, then
 * four audience probes + the rail's enrolled list in parallel), with the
 * same rule that all of it is skipped while signed out because Nav renders
 * nothing for that visitor. It also applies the `theme` cookie to <html> —
 * layout did that from the server on every byte; a loader at document start
 * is the earliest this side can do it (see lib/browser-theme.ts).
 */

interface RootData {
  theme: ThemePreference;
  user: Me | null;
  audience: NavAudience;
  enrolledCourses: EnrolledCourse[];
}

async function rootLoader(): Promise<RootData> {
  const theme = readThemePreference();
  applyTheme(theme);

  // fetchMeOrNull turns "no session" — the api client reads any 401 as
  // signed out — into null rather than throwing, so the shell renders for
  // every visitor (Task D). Pages that REQUIRE a session say so themselves
  // via withAuthRedirect.
  const user = await fetchMeOrNull();
  const signedIn = user !== null;

  const [audience, enrolledCourses] = await Promise.all([navAudience(signedIn), myCourses(signedIn)]);
  return { theme, user, audience, enrolledCourses };
}

/** The rail's ENROLLED list (artboard-spec §6) — one request, skipped when signed out. */
async function myCourses(signedIn: boolean): Promise<EnrolledCourse[]> {
  if (!signedIn) return [];
  return fetchMyCourses();
}

/** The four role probes behind Nav's restricted destinations (§9.4, §12, §5.1, §16). */
async function navAudience(signedIn: boolean): Promise<NavAudience> {
  if (!signedIn) return { isTeacher: false, canInvite: false, isAdmin: false, canSearch: false };
  const [isTeacher, canInvite, isAdmin, canSearch] = await Promise.all([
    fetchIsTeacher(),
    fetchCanInvite(),
    fetchIsAdmin(),
    fetchCanSearch(),
  ]);
  return { isTeacher, canInvite, isAdmin, canSearch };
}

function Root() {
  const data = useRouteLoaderData('root') as RootData;
  return (
    <Shell theme={data.theme} user={data.user} audience={data.audience} enrolledCourses={data.enrolledCourses}>
      <Outlet />
    </Shell>
  );
}

export const router = createBrowserRouter([
  {
    id: 'root',
    path: '/',
    element: <Root />,
    loader: rootLoader,
    children: [
      { index: true, element: <CatalogPage />, loader: catalogLoader },
      { path: 'me', element: <HomePage />, loader: homeLoader },
      // web/app/courses/[courseSlug]. The lesson routes below are web's
      // /courses/[courseSlug]/lessons/*; the grading view ranks on its own
      // segment count and neither competes with the catch-all.
      { path: 'courses/:courseSlug', element: <CoursePage />, loader: courseLoader },
      { path: 'courses/:courseSlug/lessons/:lessonSlug', element: <LessonPage />, loader: lessonLoader },
      {
        path: 'courses/:courseSlug/lessons/:lessonSlug/submissions/:userId',
        element: <GradingViewPage />,
        loader: gradingViewLoader,
      },
      { path: 'search', element: <SearchPage />, loader: searchLoader },
      // /login and /no-access must never participate in the auth redirect —
      // they ARE its destinations (web/app/layout.tsx had no say here either;
      // each page fetches only what cannot 401/403 on them).
      { path: 'login', element: <LoginPage />, loader: loginLoader },
      { path: 'no-access', element: <NoAccessPage />, loader: noAccessLoader },
      { path: 'u/:handle', element: <ProfilePage />, loader: profileLoader },
      { path: 'settings/profile', element: <ProfileSettingsPage />, loader: profileSettingsLoader },
      { path: 'settings/account', element: <SettingsAccountPage />, loader: accountSettingsLoader },
      { path: 'invites', element: <InvitesPage />, loader: invitesLoader },
      { path: 'invite', element: <InvitePage />, loader: inviteLoader },
      // web/app/admin/* and web/app/grading — the role-restricted screens.
      // Each page's own guard is withAuthRedirect over its loader; no route-
      // level role checks here (CLAUDE.md rule 2). /kitchen-sink is the token
      // proof sheet (Gate 1), open like web served it.
      { path: 'admin/imports', element: <AdminImportsPage />, loader: adminImportsLoader },
      { path: 'admin/courses', element: <AdminCoursesPage />, loader: adminCoursesLoader },
      { path: 'admin/people', element: <AdminPeoplePage />, loader: peopleLoader },
      { path: 'admin/audit', element: <AdminAuditPage />, loader: adminAuditLoader },
      { path: 'admin/sso', element: <AdminSsoPage />, loader: adminSsoLoader },
      { path: 'grading', element: <GradingQueuePage />, loader: gradingLoader },
      { path: 'kitchen-sink', element: <KitchenSinkPage /> },
      { path: '*', element: <NotFoundPage /> },
    ],
  },
]);
