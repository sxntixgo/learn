import { Link, useLoaderData } from 'react-router';
import { fetchProfileSettings } from '../lib/api';
import type { ProfileSettings } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import AvatarForm from './AvatarForm';
import ProfileSettingsForm from './ProfileSettingsForm';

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
    <>
      <section className="dl-card" aria-label="Your profile">
        <div className="dl-setting">
          <div>
            {settings.displayName ?? settings.handle}
            <small>
              {settings.handle
                ? `@${settings.handle}`
                : 'This account has no handle, so it has no profile page. Ask an admin to set one.'}
            </small>
          </div>
          {settings.handle ? (
            <Link className="dl-btn" to={`/u/${settings.handle}`}>
              View your profile
            </Link>
          ) : null}
        </div>
        <AvatarForm avatar={settings.avatar} />
      </section>
      <ProfileSettingsForm settings={settings} />
    </>
  );
}
