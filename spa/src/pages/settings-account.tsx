import { redirect, useLoaderData } from 'react-router';
import { fetchIsAdmin, fetchMeOrNull } from '../lib/api';
import { loginRedirectPath } from '../lib/next-path';
import ChangePasswordForm from './ChangePasswordForm';
import DeleteAccountForm from './DeleteAccountForm';
import styles from './account.module.css';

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
    <div className={styles.page}>
      <h1 className={styles.title}>Account &amp; password</h1>
      <section className={styles.group} aria-labelledby="password-heading">
        <h2 className={styles.groupTitle} id="password-heading">
          Change your password
        </h2>
        <p className={styles.groupNote}>
          There is no password-reset email on this instance, by design. This form is the only way to change your
          password, so keep the new one somewhere safe. Changing it signs out every other session.
        </p>
        <ChangePasswordForm />
      </section>
      {isAdmin ? (
        <p className={styles.empty}>
          Data export and account deletion aren&rsquo;t available for an admin account — an admin account is instance
          infrastructure, not a learner or teacher record. If you need to leave this instance, ask another
          administrator to remove your admin access first.
        </p>
      ) : (
        <>
          <section className={styles.group} aria-labelledby="export-heading">
            <h2 className={styles.groupTitle} id="export-heading">
              Download your data
            </h2>
            <p className={styles.groupNote}>
              Everything this instance holds about your account, as one JSON file: your profile, enrolments, progress,
              quiz attempts, exercise submissions, badges, degrees, and activity history.
            </p>
            {/* A link, not a fetch(): the browser's own download flow keeps
                the filename the server sets in Content-Disposition. */}
            <a className={styles.exportLink} href="/settings/account/export">
              Download my data
            </a>
          </section>
          <section className={styles.group} aria-labelledby="delete-heading">
            <h2 className={styles.groupTitle} id="delete-heading">
              Delete your account
            </h2>
            <p className={styles.groupNote}>
              Permanent and irreversible. This removes your account and everything personal to it: your progress,
              enrolments, quiz attempts, exercise submissions (with the annotations and rubric scores on them),
              badges, degrees, profile, signed-in sessions, and activity history.
            </p>
            <div className={styles.noticeBox}>
              <p className={styles.noticeTitle}>What is NOT removed</p>
              <p className={styles.noticeIntro}>
                These are records about other people or about the instance, not about you, so deleting your account
                takes your name off them rather than deleting them:
              </p>
              <ul className={styles.noticeList}>
                <li>Grades and feedback you left on other people&rsquo;s submissions — kept, no longer linked to you.</li>
                <li>Courses you own become unowned, so another teacher can adopt them.</li>
                <li>Invitations you issued, and any roles you granted, remain in effect.</li>
                <li>Audit-log entries describing what you did remain, identified by an id that no longer resolves to any account.</li>
              </ul>
            </div>
            <DeleteAccountForm />
          </section>
        </>
      )}
    </div>
  );
}
