import { useLoaderData } from 'react-router';
import type { AdminUser } from '../lib/api';
import { fetchAdminUsers } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import AdminNav from './AdminNav';
import PersonCard from './PersonCard';
import styles from './people.module.css';

/*
 * The admin roster (design §5's "Assign roles, grant invite budgets", §12's
 * budgets). Ported from web/app/admin/people/page.tsx.
 *
 * Admin-restricted the same way /admin/imports and /grading are: the API
 * gates `GET /api/v1/admin/users` on `user:list`, an admin-only cell of the
 * §5 matrix, and its refusal arrives here as the AuthRequiredError
 * `withAuthRedirect` turns into a trip to /login (or /no-access for a
 * signed-in non-admin). There is deliberately no role check in this file —
 * that decision lives in one tested policy module, not scattered across
 * pages (CLAUDE.md rule 2).
 */
export async function peopleLoader(): Promise<AdminUser[]> {
  return withAuthRedirect('/admin/people', () => fetchAdminUsers(200));
}

export default function AdminPeoplePage() {
  const people = useLoaderData() as AdminUser[];

  return (
    <div className={styles.page}>
      <AdminNav current="/admin/people" />
      <div className={styles.heading}>
        <h1 className={styles.title}>People</h1>
        <span className={styles.adminBadge}>Admin</span>
      </div>
      <p className={styles.intro}>
        Every account on this instance. Roles are a set, not a ladder — student and teacher combine freely, and admin is
        exclusive of both: an operator account learns nothing, so a stolen session is not a takeover.
      </p>

      {people.length === 0 ? (
        <p className={styles.empty}>No accounts yet.</p>
      ) : (
        <ul className={styles.list}>
          {people.map((person) => (
            <PersonCard key={person.id} person={person} />
          ))}
        </ul>
      )}
    </div>
  );
}
