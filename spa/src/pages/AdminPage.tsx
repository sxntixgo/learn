import { Navigate, Outlet, useLocation, useNavigate, useRouteLoaderData } from 'react-router';
import type { NavAudience } from '../lib/nav';
import { PageHead, useShell } from '../daylight/Shell';
import { Tabs } from '../daylight/ui';
import { GoRow, type TabPage } from './SettingsPage';

const PAGES: TabPage[] = [
  { value: '/admin/imports', label: 'Imports', icon: 'inbox' },
  { value: '/admin/courses', label: 'Courses', icon: 'cards' },
  { value: '/admin/people', label: 'People', icon: 'person' },
  { value: '/admin/audit', label: 'Audit log', icon: 'logs' },
  { value: '/admin/sso', label: 'Single sign-on', icon: 'key' },
];

/** Admin: tabs, or a list of pages on phones. A teacher only ever gets here for Courses, so sees no tabs. */
export default function AdminPage() {
  const { pathname } = useLocation();
  const navigate = useNavigate();
  const { mode } = useShell();
  const { audience } = useRouteLoaderData('root') as { audience: NavAudience };
  const here = PAGES.find((page) => page.value === pathname);

  if (here && (mode === 'phone' || !audience.isAdmin)) {
    return (
      <>
        <PageHead
          title={here.label}
          back={
            audience.isAdmin
              ? { label: 'Back to admin', onClick: () => void navigate('/admin') }
              : undefined
          }
        />
        <Outlet />
      </>
    );
  }
  if (!here && mode === 'phone') {
    return (
      <>
        <PageHead
          title="Admin"
          back={{ label: 'Back to settings', onClick: () => void navigate('/settings') }}
        />
        <div className="dl-card settingslist">
          {PAGES.map((page) => (
            <GoRow key={page.value} page={page} />
          ))}
        </div>
      </>
    );
  }
  if (!here) return <Navigate to={PAGES[0]!.value} replace />;
  return (
    <>
      <PageHead title="Admin" />
      <Tabs
        label="Admin pages"
        value={here.value}
        options={PAGES}
        onChange={(to) => void navigate(to)}
      />
      <Outlet />
    </>
  );
}
