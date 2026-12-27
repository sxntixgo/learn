import {
  Navigate,
  createBrowserRouter,
  Outlet,
  ScrollRestoration,
  useLocation,
  useRouteLoaderData,
} from 'react-router';
import { fetchMeOrNull, fetchMyCourses } from './lib/api';
import type { EnrolledCourse, Me } from './lib/api';
import { applyTheme, readThemePreference } from './lib/browser-theme';
import AppShell from './shell/AppShell';
import { Loading } from './daylight/ui';
import ErrorPage from './pages/error';
import CoursesPage, { coursesLoader } from './pages/courses';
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
import SettingsPage from './pages/SettingsPage';
import SettingsViewPage from './pages/settings-view';
import AdminPage from './pages/AdminPage';
import ImportPage, { importLoader } from './pages/import';
import RegisterPage, { registerLoader } from './pages/register';
import AdminCoursesPage, { adminCoursesLoader } from './pages/admin-courses';
import SettingsUsersPage, { usersLoader } from './pages/settings-users';
import AdminAuditPage, { adminAuditLoader } from './pages/admin-audit';
import SettingsFeedbackPage, { feedbackSettingsLoader } from './pages/settings-feedback';
import SettingsSsoPage, { ssoLoader } from './pages/settings-sso';
import SettingsActivityPage, { activityLoader } from './pages/settings-activity';
import GradingQueuePage, { gradingLoader } from './pages/grading';

/*
 * The route table — one entry per page of web/app (see
 * docs/plans/2026-12-18-web-spa-plan.md). The root route IS web's layout.tsx:
 * the same shell on every screen, fetched the same way (the session, then the
 * sidebar's courses, skipped while signed out). It also applies the `theme` cookie to <html> —
 * layout did that from the server on every byte; a loader at document start
 * is the earliest this side can do it (see lib/browser-theme.ts).
 */

interface RootData {
  user: Me | null;
  enrolledCourses: EnrolledCourse[];
}

async function rootLoader(): Promise<RootData> {
  applyTheme(readThemePreference());

  // fetchMeOrNull turns "no session" — the api client reads any 401 as
  // signed out — into null rather than throwing, so the shell renders for
  // every visitor (Task D). Pages that REQUIRE a session say so themselves
  // via withAuthRedirect.
  const user = await fetchMeOrNull();
  return { user, enrolledCourses: user ? await fetchMyCourses() : [] };
}

function Root() {
  const { user, enrolledCourses } = useRouteLoaderData('root') as RootData;
  const { pathname } = useLocation();
  // Signing in and registering are one card on an empty page.
  if (pathname === '/login' || pathname === '/register') return <Outlet />;
  return (
    <AppShell user={user} enrolledCourses={enrolledCourses}>
      <ScrollRestoration />
      <Outlet />
    </AppShell>
  );
}

export const router = createBrowserRouter([
  {
    id: 'root',
    path: '/',
    element: <Root />,
    loader: rootLoader,
    errorElement: <ErrorPage />,
    hydrateFallbackElement: (
      <div className="starting">
        <Loading />
      </div>
    ),
    children: [
      {
        errorElement: <ErrorPage />,
        children: [
          { index: true, element: <CoursesPage />, loader: coursesLoader },
          { path: 'me', element: <HomePage />, loader: homeLoader },
          // web/app/courses/[courseSlug]. The lesson routes below are web's
          // /courses/[courseSlug]/lessons/*; the grading view ranks on its own
          // segment count and neither competes with the catch-all.
          { path: 'courses/:courseSlug', element: <CoursePage />, loader: courseLoader },
          {
            path: 'courses/:courseSlug/lessons/:lessonSlug',
            element: <LessonPage />,
            loader: lessonLoader,
          },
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
          { path: 'register', element: <RegisterPage />, loader: registerLoader },
          { path: 'no-access', element: <NoAccessPage />, loader: noAccessLoader },
          { path: 'u/:handle', element: <ProfilePage />, loader: profileLoader },
          {
            path: 'settings',
            element: <SettingsPage />,
            children: [
              { path: 'profile', element: <ProfileSettingsPage />, loader: profileSettingsLoader },
              { path: 'view', element: <SettingsViewPage /> },
              { path: 'users', element: <SettingsUsersPage />, loader: usersLoader },
              {
                path: 'feedback',
                element: <SettingsFeedbackPage />,
                loader: feedbackSettingsLoader,
              },
              { path: 'sso', element: <SettingsSsoPage />, loader: ssoLoader },
              { path: 'activity', element: <SettingsActivityPage />, loader: activityLoader },
            ],
          },
          { path: 'import', element: <ImportPage />, loader: importLoader },
          // web/app/admin/* and web/app/grading — the role-restricted screens.
          // Each page's own guard is withAuthRedirect over its loader; no route-
          // level role checks here (CLAUDE.md rule 2). /kitchen-sink is the token
          // proof sheet (Gate 1), open like web served it.
          // Addresses from before every app got the same settings.
          { path: 'settings/account', element: <Navigate to="/settings/profile" replace /> },
          { path: 'settings/appearance', element: <Navigate to="/settings/view" replace /> },
          { path: 'admin/people', element: <Navigate to="/settings/users" replace /> },
          { path: 'admin/imports', element: <Navigate to="/import" replace /> },
          { path: 'admin/sso', element: <Navigate to="/settings/sso" replace /> },
          {
            path: 'admin',
            element: <AdminPage />,
            children: [
              { path: 'courses', element: <AdminCoursesPage />, loader: adminCoursesLoader },
              { path: 'audit', element: <AdminAuditPage />, loader: adminAuditLoader },
            ],
          },
          { path: 'grading', element: <GradingQueuePage />, loader: gradingLoader },
          {
            path: 'kitchen-sink',
            lazy: async () => ({ Component: (await import('./pages/kitchen-sink/page')).default }),
          },
          { path: '*', element: <NotFoundPage /> },
        ],
      },
    ],
  },
]);
