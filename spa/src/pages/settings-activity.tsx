import { useEffect, useRef } from 'react';
import { redirect } from 'react-router';
import { fetchMeOrNull } from '../lib/api';
import { loginRedirectPath } from '../lib/next-path';
import { accountsOverHttp } from '../daylight/accounts.js';
import { activityOverHttp, activityScreen } from '../daylight/activity.js';

/** The page is for admins, like the API behind it, which decides for itself. */
export async function activityLoader(): Promise<null> {
  const me = await fetchMeOrNull();
  if (!me) throw redirect(loginRedirectPath('/settings/activity'));
  if (me.role !== 'admin') throw redirect('/no-access?from=/settings/activity');
  return null;
}

/** Who signed in, from where, and what changed: the screen every app has. */
export default function SettingsActivityPage() {
  const root = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const accounts = accountsOverHttp('/api/v1/admin/accounts');
    return activityScreen(root.current!, {
      ...activityOverHttp('/api/v1/admin/activity'),
      people: async () =>
        (await accounts.load()).accounts.map((a) => ({ id: a.id, name: a.name || a.login })),
    });
  }, []);
  return <div ref={root} />;
}
