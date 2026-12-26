import { useLoaderData } from 'react-router';
import type { AdminUser } from '../lib/api';
import { fetchAdminUsers } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import PersonCard from './PersonCard';

/*
 * The admin roster (design §5's "Assign roles, grant invite budgets", §12's
 * budgets). A section of Settings, like in every app.
 *
 * Admin-restricted the same way /admin/imports and /grading are: the API
 * gates `GET /api/v1/admin/users` on `user:list`, an admin-only cell of the
 * §5 matrix, and its refusal arrives here as the AuthRequiredError
 * `withAuthRedirect` turns into a trip to /login (or /no-access for a
 * signed-in non-admin). There is deliberately no role check in this file —
 * that decision lives in one tested policy module, not scattered across
 * pages (CLAUDE.md rule 2).
 */
export async function usersLoader(): Promise<AdminUser[]> {
  return withAuthRedirect('/settings/users', () => fetchAdminUsers(200));
}

export default function SettingsUsersPage() {
  const people = useLoaderData() as AdminUser[];

  return (
    <>
      <p className="dl-muted">
        Somebody can be a student and a teacher at once. An admin is neither: that account only runs
        the site.
      </p>
      {people.map((person) => (
        <PersonCard key={person.id} person={person} />
      ))}
    </>
  );
}
