import { Link, useLoaderData } from 'react-router';
import type { InvitePreview, Me } from '../lib/api';
import { fetchMeOrNull, previewInviteClaim } from '../lib/api';
import { loginRedirectPath } from '../lib/next-path';
import AcceptForm from './AcceptForm';
import styles from './accept.module.css';

/*
 * ACCEPTING AN INVITATION — /invite (port of web/app/invite/page.tsx). The
 * link itself is spent by the SERVER before this page runs: Next's
 * [token]/route.ts and, for the SPA, api-go/internal/webui routes.go exchange
 * /invite/{token} for a claim cookie and 303 to /invite. The URL here never
 * carries a credential — same as web — and everything below rides the claim.
 *
 * The claim cookie (learn_invite) is HttpOnly and Path=/invite, so page script
 * never sees it: Go's /invite/claim/lookup and /invite/claim/accept
 * (api-go/internal/webui/invite_claim.go) read it where the browser sends it
 * and attach it to the API call, as web's server component and action did.
 */

type InviteData = { invite: InvitePreview | null; me: Me | null };

export async function inviteLoader(): Promise<InviteData> {
  return {
    invite: await previewInviteClaim(),
    me: await fetchMeOrNull(),
  };
}

export default function InvitePage() {
  const { invite, me } = useLoaderData() as InviteData;
  if (invite === null) {
    return (
      <div className={styles.page}>
        <h1 className={styles.title}>This invitation is not valid</h1>
        <p className={styles.intro}>
          It may have expired, been revoked, or already been used. Ask whoever invited you for a new
          link — they can issue one in a moment.
        </p>
        <p className={styles.intro}>
          <Link className={styles.link} to="/login">
            Sign in
          </Link>{' '}
          if you already have an account.
        </p>
      </div>
    );
  }
  const signedIn = me !== null;
  const acceptPath = '/invite';
  return (
    <div className={styles.page}>
      <h1 className={styles.title}>
        {invite.courseTitle ? `You are invited to ${invite.courseTitle}` : 'You are invited'}
      </h1>
      <p className={styles.intro}>
        This invitation is for <strong>{invite.email}</strong>
        {invite.courseTitle ? (
          <> and enrols you in {invite.courseTitle} as soon as you accept.</>
        ) : (
          <>.</>
        )}
      </p>
      {invite.needsAccount ? (
        <AcceptForm email={invite.email} needsAccount courseTitle={invite.courseTitle} />
      ) : signedIn ? (
        <AcceptForm email={invite.email} needsAccount={false} courseTitle={invite.courseTitle} />
      ) : (
        <p className={styles.intro}>
          That address already has an account, so this invitation grants course access rather than
          creating one.{' '}
          <Link className={styles.link} to={loginRedirectPath(acceptPath)}>
            Sign in as {invite.email}
          </Link>{' '}
          and open this link again to accept it.
        </p>
      )}
    </div>
  );
}
