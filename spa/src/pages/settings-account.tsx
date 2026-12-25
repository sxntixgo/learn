import { redirect, useLoaderData } from 'react-router';
import { fetchIsAdmin, fetchMeOrNull } from '../lib/api';
import { loginRedirectPath } from '../lib/next-path';
import ChangePasswordForm from './ChangePasswordForm';
import DeleteAccountForm from './DeleteAccountForm';
import { logoutAction } from '../shell/auth-actions';

/*
 * ACCOUNT & PASSWORD — /settings/account. Ported from
 * web/app/settings/account/page.tsx. Not withAuthRedirect: this page asks
 * for `me` itself because the deletion/export panels are about that account,
 * and an admin gets neither (an admin account is instance infrastructure,
 * not a learner or teacher record). The export link is a plain anchor —
 * GET /settings/account/export is a server route (Go serves it; web's proxy
 * did), never something a fetch-then-blob download should replace.
 */

export async function accountSettingsLoader(): Promise<{ isAdmin: boolean }> {
  const me = await fetchMeOrNull();
  if (!me) {
    throw redirect(loginRedirectPath('/settings/account'));
  }
  return { isAdmin: await fetchIsAdmin() };
}

export default function SettingsAccountPage() {
  const { isAdmin } = useLoaderData() as { isAdmin: boolean };
  return (
    <>
      <section className="dl-card" aria-label="Session">
        <div className="dl-setting">
          <div>
            Sign out
            <small>On this device only</small>
          </div>
          <button type="button" className="dl-btn" onClick={() => void logoutAction()}>
            Sign out
          </button>
        </div>
      </section>

      <section className="dl-card" aria-labelledby="password-heading">
        <h2 id="password-heading">Change your password</h2>
        <p className="dl-muted">
          This signs out every other device. Keep the new password somewhere safe: Learn App sends
          no email, so it cannot reset it for you.
        </p>
        <ChangePasswordForm />
      </section>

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
