import { Link, useLoaderData } from 'react-router';
import type { InvitePreview, Me } from '../lib/api';
import { fetchMeOrNull, previewInviteClaim } from '../lib/api';
import { loginRedirectPath } from '../lib/next-path';
import AcceptForm from './AcceptForm';
import AuthCard from '../components/AuthCard';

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
      <AuthCard
        title="This invitation is not valid"
        sub="It may have expired, been revoked, or been used already. Ask whoever invited you for a new link."
      >
        <Link className="dl-btn is-large is-wide" to="/login">
          Sign in
        </Link>
      </AuthCard>
    );
  }

  const acceptPath = '/invite';
  return (
    <AuthCard
      title={invite.courseTitle ? `You are invited to ${invite.courseTitle}` : 'You are invited'}
      sub={
        <>
          For <b>{invite.email}</b>
          {invite.courseTitle ? '. Accepting also enrols you in the course.' : null}
        </>
      }
    >
      {invite.needsAccount || me !== null ? (
        <AcceptForm
          email={invite.email}
          needsAccount={invite.needsAccount}
          courseTitle={invite.courseTitle}
        />
      ) : (
        <>
          <p>This address already has an account. Sign in, then open this link again to accept.</p>
          <Link className="dl-btn is-primary is-large is-wide" to={loginRedirectPath(acceptPath)}>
            Sign in as {invite.email}
          </Link>
        </>
      )}
    </AuthCard>
  );
}
