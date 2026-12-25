import type { ReactNode } from 'react';
import { Link, useLocation, useNavigate, useNavigation } from 'react-router';
import type { EnrolledCourse, Me } from '../lib/api';
import {
  isNavActive,
  MANAGE_DESTINATIONS,
  visibleNavDestinations,
  type NavAudience,
  type NavDestination,
} from '../lib/nav';
import { Shell, useShell, type NavItem } from '../daylight/Shell';
import { AppIcon, cx, type IconName } from '../daylight/ui';
import Progress from '../components/Progress';

export const NAV_ICONS: Record<string, IconName> = {
  '/me': 'home',
  '/': 'cards',
  '/search': 'search',
  '/grading': 'check',
  '/invites': 'mail',
  '/admin/imports': 'shield',
};

/** The courses you take, each with how far you are. */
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
  audience,
  enrolledCourses,
  children,
}: {
  user: Me | null;
  audience: NavAudience;
  enrolledCourses: readonly EnrolledCourse[];
  children: ReactNode;
}) {
  const { pathname } = useLocation();
  const navigate = useNavigate();
  const busy = useNavigation().state === 'loading';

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
    // A course you take is marked under "Your courses", not on Catalog as well.
    current:
      isNavActive(pathname, d) &&
      !(d.href === '/' && enrolledCourses.some((c) => pathname.startsWith(`/courses/${c.slug}`))),
  });
  const main = visibleNavDestinations(audience).map(item);
  const manage = visibleNavDestinations(audience, MANAGE_DESTINATIONS).map(item);
  const settings: NavItem = {
    label: 'Settings',
    href: '/settings',
    icon: 'settings',
    current: pathname.startsWith('/settings'),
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
      settings={settings}
      bar={[
        ...visibleNavDestinations(audience).map((d) => ({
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
