import { Navigate, Outlet, useLocation, useNavigate } from 'react-router';
import { PageHead, useShell } from '../daylight/Shell';
import { Tabs } from '../daylight/ui';
import { GoRow, type TabPage } from './SettingsPage';

const PAGES: TabPage[] = [
  { value: '/admin/courses', label: 'Courses without an owner', icon: 'cards' },
  { value: '/admin/audit', label: 'Audit log', icon: 'logs' },
];

/** Admin: tabs, or a list of pages on phones. */
export default function AdminPage() {
  const { pathname } = useLocation();
  const navigate = useNavigate();
  const { mode } = useShell();
  const here = PAGES.find((page) => page.value === pathname);

  if (mode === 'phone') {
    return here ? (
      <>
        <PageHead
          title={here.label}
          back={{ label: 'Back to admin', onClick: () => void navigate('/admin') }}
        />
        <Outlet />
      </>
    ) : (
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
