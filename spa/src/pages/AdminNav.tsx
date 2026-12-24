import { Link } from 'react-router';
import styles from './admin-nav.module.css';

/*
 * The link strip shared by the admin screens (design §14 item 6: "Admin —
 * repo list, import run log with errors, invite table"). Phase 13 turns
 * /admin from one page into three, and without this the two new ones would
 * be reachable only by typing the URL.
 *
 * Plain links and no active-state highlighting derived from the URL: in web
 * that would have needed `usePathname`, pulling a client component into
 * every admin page for a decoration; here each page already knows which
 * screen it is and passes `current`. Ported verbatim from
 * web/app/admin/AdminNav.tsx — the only change is where Link comes from.
 */

const ADMIN_SCREENS: ReadonlyArray<{ href: string; label: string }> = [
  { href: '/admin/imports', label: 'Imports' },
  { href: '/admin/courses', label: 'Courses' },
  { href: '/admin/people', label: 'People' },
  { href: '/admin/audit', label: 'Audit log' },
  { href: '/admin/sso', label: 'Single sign-on' },
  { href: '/invites', label: 'Invitations' },
];

export default function AdminNav({ current }: { current: string }) {
  return (
    <nav className={styles.nav} aria-label="Admin sections">
      <ul className={styles.list}>
        {ADMIN_SCREENS.map((screen) => (
          <li key={screen.href}>
            {screen.href === current ? (
              <span className={styles.currentLink} aria-current="page">
                {screen.label}
              </span>
            ) : (
              <Link className={styles.link} to={screen.href}>
                {screen.label}
              </Link>
            )}
          </li>
        ))}
      </ul>
    </nav>
  );
}
