import { Link, redirect, useLoaderData } from 'react-router';
import type { LoaderFunctionArgs } from 'react-router';
import { fetchMeOrNull, fetchOidcConfig, fetchRegistrationOpen } from '../lib/api';
import type { OidcConfig } from '../lib/api';
import { ssoButtonLabel, ssoErrorMessage, ssoLoginHref } from '../lib/sso';
import { sanitizeNextPath } from '../lib/next-path';
import LoginForm from './LoginForm';
import AuthCard from '../components/AuthCard';
import { Note } from '../daylight/ui';

/*
 * The login page (Task C), ported from web/app/login/page.tsx. Must stay
 * reachable while anonymous: it fetches nothing that requires a session
 * (Task B's redirect-to-login loop would otherwise start here).
 *
 * `next` (where to land after signing in) comes from the query string and
 * is validated with sanitizeNextPath BEFORE it is ever shown or handed to
 * the form — an absolute or protocol-relative URL, or a path-traversal
 * attempt, all fall back to '/' rather than being trusted as a redirect
 * target (open-redirect fix). The hidden field re-validates again at
 * submit; this half decides what is DISPLAYED.
 *
 * `?deleted=1` (settings/account's delete flow, ported in W5): the API
 * clears the session cookies as part of a successful deletion, so there is
 * no account left to show anything to — this is the one place left to
 * confirm the irreversible action actually happened.
 *
 * Single sign-on (src/lib/sso.ts): when the API says it is on, "Sign in with
 * <name>" sits above the password form, and a failed attempt comes back here
 * as `?sso_error=<code>`, shown as an alert. Signing in that way only ever
 * reaches an existing account, so the password form stays for everyone else.
 */

interface LoginData {
  next: string;
  justDeleted: boolean;
  justRegistered: boolean;
  registration: boolean;
  ssoError: string | null;
  sso: OidcConfig;
}

export async function loginLoader({ request }: LoaderFunctionArgs): Promise<LoginData> {
  const params = new URL(request.url).searchParams;
  const next = sanitizeNextPath(params.get('next'));

  // Already signed in: nothing to do here but land where they were headed.
  const me = await fetchMeOrNull();
  if (me) throw redirect(next);
  const [sso, registration] = await Promise.all([fetchOidcConfig(), fetchRegistrationOpen()]);

  return {
    next,
    justDeleted: params.get('deleted') === '1',
    justRegistered: params.get('registered') === '1',
    registration,
    ssoError: ssoErrorMessage(params.get('sso_error')),
    sso,
  };
}

export default function LoginPage() {
  const { next, justDeleted, justRegistered, registration, ssoError, sso } =
    useLoaderData() as LoginData;

  return (
    <AuthCard title="Sign in to Learn App">
      {justDeleted ? (
        <Note tone="ok" role="status">
          Your account has been permanently deleted.
        </Note>
      ) : null}
      {justRegistered ? (
        <Note tone="ok" role="status">
          Your account waits for an admin. You can sign in once it is accepted.
        </Note>
      ) : null}
      {ssoError ? <Note tone="err">{ssoError}</Note> : null}
      {sso.enabled ? (
        <>
          <a className="dl-btn is-primary is-large is-wide" href={ssoLoginHref(next)}>
            {ssoButtonLabel(sso.name)}
          </a>
          <p className="dl-or">or use a password</p>
        </>
      ) : null}
      <LoginForm next={next} quiet={sso.enabled} />
      {registration ? (
        <p className="last">
          New here? <Link to="/register">Create an account</Link>
        </p>
      ) : null}
    </AuthCard>
  );
}
