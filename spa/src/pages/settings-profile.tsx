import { Link, useLoaderData } from 'react-router';
import { fetchProfileSettings } from '../lib/api';
import type { ProfileSettings } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import AvatarForm from './AvatarForm';
import ProfileSettingsForm from './ProfileSettingsForm';
import styles from './settings.module.css';

/*
 * PROFILE & VISIBILITY — /settings/profile. Ported from
 * web/app/settings/profile/page.tsx: the same identity panel, the same two
 * forms. The session check that withAuthRedirect does is what the server
 * component did before rendering any of it.
 */

export function profileSettingsLoader(): Promise<ProfileSettings> {
  return withAuthRedirect('/settings/profile', fetchProfileSettings);
}

export default function ProfileSettingsPage() {
  const settings = useLoaderData() as ProfileSettings;
  return (
    <div className={styles.page}>
      <h1 className={styles.title}>Profile &amp; visibility</h1>
      <section className={styles.identity} aria-labelledby="identity-heading">
        <h2 className={styles.groupTitle} id="identity-heading">
          Your profile
        </h2>
        <div className={styles.identityRow}>
          <div>
            <p className={styles.name}>{settings.displayName ?? settings.handle}</p>
            {settings.handle ? (
              <Link className={styles.profileLink} to={`/u/${settings.handle}`}>
                View your public page
              </Link>
            ) : (
              <p className={styles.noHandle}>
                Your account has no handle yet, so it has no profile page. Ask an administrator to set one.
              </p>
            )}
          </div>
        </div>
        {/* The file input is a client job end to end; nothing here refetches
            the settings row to show the new picture — AvatarForm keeps the
            uploaded avatar in its own state and revalidates for the rail. */}
        <AvatarForm avatar={settings.avatar} />
      </section>
      <ProfileSettingsForm settings={settings} />
      {/* Account-level actions live on their own page, not beside these
          per-section switches. */}
      <p className={styles.accountLinkRow}>
        <Link className={styles.profileLink} to="/settings/account">
          Export my data or delete my account
        </Link>
      </p>
    </div>
  );
}
