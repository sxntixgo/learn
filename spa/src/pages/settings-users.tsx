import { useEffect, useRef } from 'react';
import { redirect } from 'react-router';
import { fetchMeOrNull } from '../lib/api';
import { loginRedirectPath } from '../lib/next-path';
import { accountsOverHttp, accountsScreen } from '../daylight/accounts.js';

/** The page is for admins, like the API behind it, which decides for itself. */
export async function usersLoader(): Promise<null> {
  const me = await fetchMeOrNull();
  if (!me) throw redirect(loginRedirectPath('/settings/users'));
  if (me.role !== 'admin') throw redirect('/no-access?from=/settings/users');
  return null;
}

/** Who has an account and who waits for one: the screen every app has. */
export default function SettingsUsersPage() {
  const root = useRef<HTMLDivElement>(null);
  useEffect(
    () =>
      accountsScreen(root.current!, {
        ...accountsOverHttp('/api/v1/admin/accounts'),
        loses: 'Their progress goes too. Courses they own stay, without an owner.',
      }),
    []
  );
  return <div ref={root} />;
}
