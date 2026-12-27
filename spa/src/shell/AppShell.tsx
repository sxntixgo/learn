import type { ReactNode } from 'react';
import { Link, useLocation, useNavigate, useNavigation } from 'react-router';
import type { EnrolledCourse, Me } from '../lib/api';
import {
  isNavActive,
  MANAGE_DESTINATIONS,
  visibleNavDestinations,
  type NavDestination,
} from '../lib/nav';
import { Shell, useShell, type NavItem } from '../daylight/Shell';
import { AppIcon, cx, Icon, type IconName } from '../daylight/ui';
import { useFeedback } from '../lib/useFeedback';
import { isYours } from '../pages/SettingsPage';
import { logoutAction } from './auth-actions';
import Progress from '../components/Progress';

export const NAV_ICONS: Record<string, IconName> = {
  '/me': 'home',
  '/': 'cards',
  '/search': 'search',
  '/grading': 'check',
  '/admin': 'shield',
};

/** Your own courses and the ones shared with you, each with how far you are. */
function YourCourses({
  courses,
  pathname,
}: {
  courses: readonly EnrolledCourse[];
  pathname: string;
}) {
  const { closeSidebar } = useShell();
  return (
    <div role="group" aria-label="Your courses">
      <div className="dl-navhead">Your courses</div>
      {courses.map((course) => {
        const href = `/courses/${course.slug}`;
        return (
          <Link
            key={course.slug}
            className="coursenav"
            to={href}
            aria-current={pathname === href || pathname.startsWith(`${href}/`) ? 'page' : undefined}
            onClick={closeSidebar}
          >
            {course.title}
            <span className="dl-sr">, {course.percent}% complete</span>
            <Progress percent={course.percent} />
          </Link>
        );
      })}
    </div>
  );
}

export default function AppShell({
  user,
  enrolledCourses,
  children,
}: {
  user: Me | null;
  enrolledCourses: readonly EnrolledCourse[];
  children: ReactNode;
}) {
  const { pathname } = useLocation();
  const navigate = useNavigate();
  const busy = useNavigation().state === 'loading';
  const feedback = useFeedback();

  if (!user) {
    // Only a public profile, or an address that needs no account, gets here.
    return (
      <div className="visitor">
        <header>
          <Link to="/">
            <AppIcon app="learn" />
            Learn App
          </Link>
          <Link className="dl-btn on-ground" to="/login">
            Sign in
          </Link>
        </header>
        <main id="main">{children}</main>
      </div>
    );
  }

  const item = (d: NavDestination): NavItem => ({
    label: d.label,
    href: d.href,
    icon: NAV_ICONS[d.href],
    // A course is marked under "Your courses", not on Courses as well.
    current:
      isNavActive(pathname, d) &&
      !(d.href === '/' && enrolledCourses.some((c) => pathname.startsWith(`/courses/${c.slug}`))),
  });
  const isAdmin = user.role === 'admin';
  const main = visibleNavDestinations(isAdmin).map(item);
  const manage = visibleNavDestinations(isAdmin, MANAGE_DESTINATIONS).map(item);
  const settings: NavItem = {
    label: 'Settings',
    href: '/settings',
    icon: 'settings',
    current: pathname.startsWith('/settings'),
  };
  const yours = isYours(pathname);
  const account = {
    name: user.displayName || user.handle || 'You',
    signOut: () => void logoutAction(),
    profile: { label: 'Your account', href: '/settings/profile', current: yours },
  };
  const phoneSettings = { ...settings, current: settings.current || manage.some((m) => m.current) };

  return (
    <Shell
      app="learn"
      navLabel="Primary"
      nav={[
        ...main,
        ...(enrolledCourses.length > 0
          ? [
              {
                key: 'courses',
                node: <YourCourses courses={enrolledCourses} pathname={pathname} />,
              },
            ]
          : []),
      ]}
      groups={manage.length > 0 ? [{ title: 'Manage', items: manage }] : []}
      settings={{ ...settings, current: settings.current && !yours }}
      account={account}
      aside={
        feedback.enabled ? (
          <button type="button" className="dl-nav" onClick={feedback.open}>
            <Icon name="chat" />
            Feedback
          </button>
        ) : undefined
      }
      bar={[
        ...visibleNavDestinations(isAdmin).map((d) => ({
          ...item(d),
          current: isNavActive(pathname, d),
        })),
        phoneSettings,
      ]}
      navigate={(href) => void navigate(href)}
      mainClassName={cx(busy && 'is-busy')}
    >
      {children}
    </Shell>
  );
}
