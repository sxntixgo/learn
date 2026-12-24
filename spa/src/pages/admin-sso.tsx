import { useState } from 'react';
import { useLoaderData } from 'react-router';
import type { SsoPatch, SsoSettings } from '../lib/api';
import { fetchSsoSettings, saveSsoSettings, testSsoIssuer } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import AdminNav from './AdminNav';
import styles from './sso.module.css';

/*
 * The admin single-sign-on screen (gokit ssoconfig). Access is the API's
 * decision like every /admin route: `instance:settings:read` and
 * `instance:settings:update` are admin-only cells of the §5 matrix, and a
 * refusal arrives here as the ForbiddenError `withAuthRedirect` turns into a
 * trip to /no-access — no local role check (CLAUDE.md rule 2).
 *
 * THREE STATES THE PAGE HAS TO SHOW, because the backend has three:
 *
 *  - loader data is null → GET answered 404, which happens exactly when
 *    APP_SECRET is unset. There is no key to seal a client secret under, so
 *    in-app settings do not exist here; password login and any SSO configured
 *    by environment variables keep working untouched. The screen says so
 *    rather than offering a form that could only fail.
 *  - source "env" → OIDC_ISSUER wins (design: env config is the operator's,
 *    and an admin editing it away mid-incident would lock everyone out). The
 *    values are shown read-only; saving is refused with 409 by the API, which
 *    this screen does not re-implement.
 *  - source "app" or "off" → editable.
 *
 * THE CLIENT SECRET NEVER COMES BACK. GET reports has_secret only, so the
 * password field is empty on load and an empty field is simply omitted from
 * the patch — which is gokit's documented way to say "keep the stored one".
 * Sending "" would be a 400 naming client_secret, not a clear: turning SSO
 * off means unchecking Enable.
 */

export async function adminSsoLoader(): Promise<SsoSettings | null> {
  return withAuthRedirect('/admin/sso', () => fetchSsoSettings());
}

const SOURCE_LABEL: Record<SsoSettings['source'], string> = {
  env: 'managed by environment variables',
  app: 'managed in this instance',
  off: 'not configured yet',
};

export default function AdminSsoPage() {
  const settings = useLoaderData() as SsoSettings | null;

  return (
    <div className={styles.page}>
      <AdminNav current="/admin/sso" />
      <h1 className={styles.title}>Single sign-on</h1>
      <p className={styles.intro}>
        Log in with your organisation&apos;s identity provider instead of a password here. Accounts
        are matched by verified email, so an account that already exists is never duplicated or
        replaced.
      </p>

      {settings === null ? (
        <p className={styles.note} role="status">
          In-app single sign-on settings are unavailable on this instance: APP_SECRET is not
          configured, and a stored client secret needs it to be encrypted. Set it in the environment
          (generate one with <code>openssl rand -base64 48</code>) and restart. SSO configured
          through environment variables, if any, keeps working exactly as it is; password sign-in is
          unaffected either way.
        </p>
      ) : (
        <SsoForm initial={settings} />
      )}
    </div>
  );
}

function SsoForm({ initial }: { initial: SsoSettings }) {
  const [enabled, setEnabled] = useState(initial.enabled);
  const [issuer, setIssuer] = useState(initial.issuer);
  const [clientId, setClientId] = useState(initial.client_id);
  const [secret, setSecret] = useState('');
  const [label, setLabel] = useState(initial.button_label);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [note, setNote] = useState<string | null>(null);

  // Env-managed means read-only: the API answers every write with 409, and a
  // form whose Save button can only ever fail is worse than none.
  const managedByEnv = initial.source === 'env';

  /** The patch for what is on screen: an empty secret is absent, not "". */
  function patch(): SsoPatch {
    const body: SsoPatch = {
      enabled,
      issuer: issuer.trim(),
      client_id: clientId.trim(),
      button_label: label.trim(),
    };
    if (secret !== '') body.client_secret = secret;
    return body;
  }

  async function save(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (busy || managedByEnv) return;
    setBusy(true);
    setError(null);
    setNote(null);
    let result;
    try {
      result = await saveSsoSettings(patch());
    } catch (err) {
      // Anything that escapes the client is a network failure — refusals are
      // already { ok: false, message }, same as PersonCard's mutations.
      setBusy(false);
      setError(err instanceof Error ? err.message : 'Could not save SSO settings.');
      return;
    }
    setBusy(false);
    if (!result.ok) {
      setError(result.message);
      return;
    }
    // Re-seed from the response: it carries the effective label and scopes,
    // which the API fills in when a field was left empty.
    setIssuer(result.settings.issuer);
    setClientId(result.settings.client_id);
    setLabel(result.settings.button_label);
    setEnabled(result.settings.enabled);
    setSecret('');
    setNote(result.settings.enabled ? 'Saved. SSO is on the sign-in page.' : 'Saved. SSO is off.');
  }

  async function test() {
    if (busy || managedByEnv) return;
    setBusy(true);
    setError(null);
    setNote(null);
    let result;
    try {
      result = await testSsoIssuer(issuer.trim());
    } catch (err) {
      setBusy(false);
      setError(err instanceof Error ? err.message : 'Could not reach that issuer.');
      return;
    }
    setBusy(false);
    if (!result.ok) {
      setError(result.message);
      return;
    }
    setNote(`Discovery answered. Authorization endpoint: ${result.authorizationEndpoint}`);
  }

  async function copyRedirect() {
    const url = initial.redirect_url;
    if (url === '') return;
    try {
      await navigator.clipboard.writeText(url);
      setNote('Redirect URI copied.');
      setError(null);
    } catch {
      // No permission, or an insecure origin: the field is selectable anyway.
      setError('Could not copy it. Select the value and copy it manually.');
    }
  }

  return (
    <form className={styles.card} onSubmit={save}>
      <div className={styles.source}>
        Settings are {SOURCE_LABEL[initial.source]}.
        {initial.has_secret ? <span className={styles.badge}>client secret set</span> : null}
        {initial.enabled ? <span className={styles.badge}>enabled</span> : null}
      </div>

      {initial.secret_unreadable ? (
        <p className={styles.error} role="alert">
          The stored client secret could not be decrypted — APP_SECRET changed since it was saved.
          SSO is off until you re-enter the secret and save.
        </p>
      ) : null}

      {managedByEnv ? (
        <p className={styles.note}>
          This instance configures single sign-on through environment variables, so those values win
          and cannot be edited here. Remove OIDC_ISSUER from the environment and restart to manage
          SSO on this screen instead.
        </p>
      ) : null}

      <div className={styles.check}>
        <input
          id="sso-enabled"
          type="checkbox"
          checked={enabled}
          disabled={busy || managedByEnv}
          onChange={(e) => setEnabled(e.target.checked)}
        />
        <label className={styles.label} htmlFor="sso-enabled">
          Offer single sign-on on the sign-in page
        </label>
      </div>

      <div className={styles.field}>
        <label className={styles.label} htmlFor="sso-issuer">
          Issuer URL
        </label>
        <input
          id="sso-issuer"
          className={`${styles.input} ${styles.mono}`}
          type="text"
          inputMode="url"
          autoComplete="off"
          placeholder="https://idp.example.com/realms/main"
          value={issuer}
          disabled={busy || managedByEnv}
          onChange={(e) => setIssuer(e.target.value)}
        />
        <p className={styles.hint}>
          The provider&apos;s own URL. Test runs OIDC discovery against it without saving anything.
        </p>
      </div>

      <div className={styles.field}>
        <label className={styles.label} htmlFor="sso-client-id">
          Client ID
        </label>
        <input
          id="sso-client-id"
          className={`${styles.input} ${styles.mono}`}
          type="text"
          autoComplete="off"
          value={clientId}
          disabled={busy || managedByEnv}
          onChange={(e) => setClientId(e.target.value)}
        />
      </div>

      <div className={styles.field}>
        <label className={styles.label} htmlFor="sso-client-secret">
          Client secret
        </label>
        <input
          id="sso-client-secret"
          className={styles.input}
          type="password"
          autoComplete="new-password"
          placeholder={
            initial.has_secret ? 'unchanged — leave empty to keep it' : 'the client secret'
          }
          value={secret}
          disabled={busy || managedByEnv}
          onChange={(e) => setSecret(e.target.value)}
        />
        <p className={styles.hint}>
          Stored encrypted at rest. It is never sent back to this page, so leaving it empty keeps
          the stored secret; turning SSO off does not erase it.
        </p>
      </div>

      <div className={styles.field}>
        <label className={styles.label} htmlFor="sso-label">
          Button label
        </label>
        <input
          id="sso-label"
          className={styles.input}
          type="text"
          maxLength={60}
          placeholder="Continue with SSO"
          value={label}
          disabled={busy || managedByEnv}
          onChange={(e) => setLabel(e.target.value)}
        />
        <p className={styles.hint}>What the sign-in page calls the button.</p>
      </div>

      <div className={styles.field}>
        <label className={styles.label} htmlFor="sso-redirect">
          Redirect URI
        </label>
        <div className={styles.redirectRow}>
          <input
            id="sso-redirect"
            className={`${styles.input} ${styles.mono}`}
            type="text"
            readOnly
            value={initial.redirect_url}
            onFocus={(e) => e.currentTarget.select()}
          />
          <button
            className={styles.button}
            type="button"
            disabled={initial.redirect_url === ''}
            onClick={() => void copyRedirect()}
          >
            Copy
          </button>
        </div>
        <p className={styles.hint}>Register this exact address as the callback in your provider.</p>
      </div>

      <div className={styles.actions}>
        <button className={styles.button} type="submit" disabled={busy || managedByEnv}>
          Save
        </button>
        <button
          className={styles.button}
          type="button"
          disabled={busy || managedByEnv || issuer.trim() === ''}
          onClick={() => void test()}
        >
          Test connection
        </button>
      </div>

      {error !== null ? (
        <p className={styles.error} role="alert">
          {error}
        </p>
      ) : null}
      {note !== null ? (
        <p className={styles.ok} role="status">
          {note}
        </p>
      ) : null}
    </form>
  );
}
