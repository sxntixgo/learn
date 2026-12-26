import { Link, redirect, useLoaderData, useRouteLoaderData } from 'react-router';
import { fetchIsAdmin, fetchMeOrNull, fetchProfileSettings } from '../lib/api';
import type { Me, ProfileSettings } from '../lib/api';
import { loginRedirectPath } from '../lib/next-path';
import { withAuthRedirect } from '../lib/require-auth';
import { logoutAction } from '../shell/auth-actions';
import AvatarForm from './AvatarForm';
import ChangePasswordForm from './ChangePasswordForm';
import DeleteAccountForm from './DeleteAccountForm';
import ProfileSettingsForm from './ProfileSettingsForm';

/*
 * PROFILE, /settings/profile: who you are, your session, your password and
 * your data. An admin account is instance infrastructure, not a learner or
 * teacher record: it has no public profile, no export and no deletion.
 * The export link is a plain anchor: GET /settings/account/export is a server
 * route, never something a fetch-then-blob download should replace.
 */

interface ProfilePage {
  /** Null for an account without a public profile. */
  settings: ProfileSettings | null;
  isAdmin: boolean;
}

export async function profileSettingsLoader(): Promise<ProfilePage> {
  const me = await fetchMeOrNull();
  if (!me) throw redirect(loginRedirectPath('/settings/profile'));
  const [settings, isAdmin] = await Promise.all([
    me.hasProfile ? withAuthRedirect('/settings/profile', fetchProfileSettings) : null,
    fetchIsAdmin(),
  ]);
  return { settings, isAdmin };
}

export default function ProfileSettingsPage() {
  const { settings, isAdmin } = useLoaderData() as ProfilePage;
  const { user } = useRouteLoaderData('root') as { user: Me | null };
  return (
    <>
      <section className="dl-card" aria-label="Your profile">
        <div className="dl-setting">
          <div>
            {user?.displayName ?? user?.handle ?? 'Signed in'}
            {user?.handle ? <small>{`@${user.handle}`}</small> : null}
          </div>
          {settings?.handle ? (
            <Link className="dl-btn" to={`/u/${settings.handle}`}>
              View your profile
            </Link>
          ) : null}
          <button type="button" className="dl-btn" onClick={() => void logoutAction()}>
            Sign out
          </button>
        </div>
        {settings ? <AvatarForm avatar={settings.avatar} /> : null}
      </section>
      {settings ? <ProfileSettingsForm settings={settings} /> : null}

      {user?.canChangePassword ? (
        <section className="dl-card" aria-labelledby="password-heading">
          <h2 id="password-heading">Change your password</h2>
          <p className="dl-muted">
            This signs out every other device. Keep the new password somewhere safe: Learn App sends
            no email, so it cannot reset it for you.
          </p>
          <ChangePasswordForm />
        </section>
      ) : null}

      {isAdmin ? (
        <p className="dl-muted">
          An admin account has no learning data to download, and it cannot delete itself. To leave,
          ask another admin to remove your admin role first.
        </p>
      ) : (
        <>
          <section className="dl-card" aria-label="Your data">
            <div className="dl-setting">
              <div>
                Download your data
                <small>
                  Profile, courses, progress, quizzes, exercises, badges, degrees and activity, in
                  one JSON file
                </small>
              </div>
              {/* A plain link: the server answers with a file. */}
              <a className="dl-btn" href="/settings/account/export">
                Download my data
              </a>
            </div>
          </section>

          <section className="dl-card" aria-labelledby="delete-heading">
            <h2 id="delete-heading">Delete your account</h2>
            <p>
              This cannot be undone. It removes your account and everything personal in it:
              progress, enrolments, quiz answers, exercises with their notes and scores, badges,
              degrees, profile and activity.
            </p>
            <h3 className="groupname">What stays</h3>
            <ul className="bullets">
              <li>
                Grades and feedback you left on other people&rsquo;s work, no longer linked to you.
              </li>
              <li>Courses you own. They have no owner until another teacher takes them.</li>
              <li>Invitations you sent and roles you gave.</li>
              <li>
                Audit log entries about what you did, with an id that no longer points to an
                account.
              </li>
            </ul>
            <DeleteAccountForm />
          </section>
        </>
      )}
    </>
  );
}
