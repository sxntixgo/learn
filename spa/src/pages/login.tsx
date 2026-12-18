import { redirect, useLoaderData } from 'react-router';
import type { LoaderFunctionArgs } from 'react-router';
import { fetchMeOrNull, fetchOidcConfig } from '../lib/api';
import type { OidcConfig } from '../lib/api';
import { ssoErrorMessage, ssoLoginHref } from '../lib/sso';
import { sanitizeNextPath } from '../lib/next-path';
import LoginForm from './LoginForm';
import styles from './login.module.css';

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
  ssoError: string | null;
  sso: OidcConfig;
}

export async function loginLoader({ request }: LoaderFunctionArgs): Promise<LoginData> {
  const params = new URL(request.url).searchParams;
  const next = sanitizeNextPath(params.get('next'));

  // Already signed in: nothing to do here but land where they were headed.
  const me = await fetchMeOrNull();
  if (me) throw redirect(next);
  const sso = await fetchOidcConfig();

  return { next, justDeleted: params.get('deleted') === '1', ssoError: ssoErrorMessage(params.get('sso_error')), sso };
}

export default function LoginPage() {
  const { next, justDeleted, ssoError, sso } = useLoaderData() as LoginData;

  return (
    <div className={styles.page}>
      <h1 className={styles.title}>Sign in</h1>
      {justDeleted ? (
        <p className={styles.notice} role="status">
          Your account has been permanently deleted.
        </p>
      ) : null}
      <p className={styles.intro}>Sign in to browse courses and pick up where you left off.</p>
      {ssoError ? (
        <p className={styles.ssoError} role="alert">
          {ssoError}
        </p>
      ) : null}
      {sso.enabled ? (
        <>
          <a className={styles.ssoButton} href={ssoLoginHref(next)}>
            Sign in with {sso.name}
          </a>
          <p className={styles.divider}>or with your password</p>
        </>
      ) : null}
      <LoginForm next={next} />
    </div>
  );
}
