import { Navigate, Outlet, useLocation, useNavigate, useRouteLoaderData } from 'react-router';
import type { Me } from '../lib/api';
import { MANAGE_DESTINATIONS, visibleNavDestinations } from '../lib/nav';
import { PageHead, useShell } from '../daylight/Shell';
import { Icon, Tabs, type IconName } from '../daylight/ui';
import { NAV_ICONS } from '../shell/AppShell';
import { logoutAction } from '../shell/auth-actions';
import { useFeedback } from '../lib/useFeedback';

export interface TabPage {
  value: string;
  label: string;
  icon: IconName;
  adminOnly?: boolean;
  /** Yours (the account menu's "Your account"), not the app's (Settings). */
  you?: boolean;
}

/** A row of a list that leads to another page. */
export function GoRow({ page }: { page: TabPage }) {
  const navigate = useNavigate();
  return (
    <button type="button" className="dl-row" onClick={() => void navigate(page.value)}>
      <Icon name={page.icon} />
      <span className="grow">{page.label}</span>
      <Icon name="right" size={20} />
    </button>
  );
}

const PAGES: TabPage[] = [
  { value: '/settings/profile', label: 'Profile', icon: 'person', you: true },
  { value: '/settings/view', label: 'View', icon: 'eye' },
  { value: '/settings/users', label: 'Users', icon: 'share', adminOnly: true },
  { value: '/settings/feedback', label: 'Feedback', icon: 'chat', adminOnly: true },
  { value: '/settings/sso', label: 'Single sign-on', icon: 'link', adminOnly: true },
  { value: '/settings/activity', label: 'Activity', icon: 'clock', adminOnly: true },
];

/** Whether a settings address is yours (Your account) rather than the app's (Settings). */
export const isYours = (pathname: string) =>
  PAGES.some((page) => page.you && page.value === pathname);

/** Settings: tabs, or a list of pages on phones, where the pages of the sidebar's Manage group join the list. */
export default function SettingsPage() {
  const { pathname } = useLocation();
  const navigate = useNavigate();
  const { mode } = useShell();
  const feedback = useFeedback();
  const { user } = useRouteLoaderData('root') as { user: Me | null };
  const isAdmin = user?.role === 'admin';
  // Hiding a section is not a permission: the API decides again for each.
  const pages = PAGES.filter((page) => !page.adminOnly || isAdmin);
  const here = pages.find((page) => page.value === pathname);

  if (mode !== 'phone') {
    // Settings opens on the app's first tab; Profile is under Your account.
    if (!here) return <Navigate to={pages.find((page) => !page.you)!.value} replace />;
    const title = here.you ? 'Your account' : 'Settings';
    const tabs = pages.filter((page) => !!page.you === !!here.you);
    return (
      <>
        <PageHead title={title} />
        {tabs.length > 1 ? (
          <Tabs
            label={title}
            value={here.value}
            options={tabs}
            onChange={(to) => void navigate(to)}
          />
        ) : null}
        <div className="narrow">
          <Outlet />
        </div>
      </>
    );
  }
  if (here) {
    return (
      <>
        <PageHead
          title={here.label}
          back={{ label: 'Back to settings', onClick: () => void navigate('/settings') }}
        />
        <Outlet />
      </>
    );
  }
  const manage = visibleNavDestinations(isAdmin, MANAGE_DESTINATIONS);
  return (
    <>
      <PageHead title="Settings" />
      {(
        [
          ['You', true],
          ['App', false],
        ] as const
      ).map(([title, yours]) => (
        <section key={title} aria-label={title}>
          <h2 className="dl-navhead">{title}</h2>
          <div className="dl-card settingslist">
            {pages
              .filter((page) => !!page.you === yours)
              .map((page) => (
                <GoRow key={page.value} page={page} />
              ))}
          </div>
        </section>
      ))}
      {manage.length > 0 ? (
        <section className="dl-card settingslist" aria-label="Manage">
          {manage.map((d) => (
            <GoRow
              key={d.href}
              page={{
                value: d.href,
                label: d.label,
                icon: NAV_ICONS[d.href] ?? 'settings',
              }}
            />
          ))}
        </section>
      ) : null}
      {feedback.enabled ? (
        <div className="dl-card settingslist">
          <button type="button" className="dl-row" onClick={feedback.open}>
            <Icon name="chat" />
            <span className="grow">Send feedback</span>
          </button>
        </div>
      ) : null}
      <button
        type="button"
        className="dl-btn on-ground is-wide"
        onClick={() => void logoutAction()}
      >
        Sign out
      </button>
    </>
  );
}
