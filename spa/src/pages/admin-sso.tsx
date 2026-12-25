import { useState } from 'react';
import { useLoaderData } from 'react-router';
import type { SsoPatch, SsoSettings } from '../lib/api';
import { fetchSsoSettings, saveSsoSettings, testSsoIssuer } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import { Field } from '../components/form';
import { useToast } from '../components/Toast';
import { ErrorText, Icon, Note } from '../daylight/ui';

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

export default function AdminSsoPage() {
  const settings = useLoaderData() as SsoSettings | null;
  return settings === null ? (
    <Note tone="warn" role="status">
      <b>These settings are off on this server</b>
      Saving a client secret needs APP_SECRET, and it is not set. Create one with{' '}
      <code>openssl rand -base64 48</code>, add it to the environment and restart. Signing in with a
      password keeps working, and so does single sign-on set through the environment.
    </Note>
  ) : (
    <SsoForm initial={settings} />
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
  const toast = useToast();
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
      toast('Address copied');
      setError(null);
    } catch {
      // No permission, or an insecure origin: the field is selectable anyway.
      setError('Could not copy it. Select the value and copy it manually.');
    }
  }

  const locked = busy || managedByEnv;
  return (
    <form className="dl-card stack16" onSubmit={save}>
      {initial.secret_unreadable ? (
        <Note tone="err">
          <b>The client secret has to be entered again</b>
          APP_SECRET changed since it was saved. Single sign-on is off until you do.
        </Note>
      ) : null}
      {managedByEnv ? (
        <Note>
          These values come from environment variables, so you cannot change them here. Remove
          OIDC_ISSUER from the environment and restart to use this page.
        </Note>
      ) : null}

      <div className="dl-setting">
        <label htmlFor="sso-enabled">
          Offer single sign-on on the sign-in page
          <small>Accounts are matched by verified email, so nobody gets a second one</small>
        </label>
        <input
          id="sso-enabled"
          className="dl-switch"
          type="checkbox"
          checked={enabled}
          disabled={locked}
          onChange={(e) => setEnabled(e.target.checked)}
        />
      </div>

      <div className="formgrid">
        <Field
          className="is-full"
          label="Issuer URL"
          id="sso-issuer"
          inputMode="url"
          autoComplete="off"
          placeholder="https://idp.example.com/realms/main"
          value={issuer}
          disabled={locked}
          onChange={(e) => setIssuer(e.target.value)}
          hint="The address of your identity provider."
        />
        <Field
          label="Client ID"
          id="sso-client-id"
          autoComplete="off"
          value={clientId}
          disabled={locked}
          onChange={(e) => setClientId(e.target.value)}
        />
        <Field
          label="Client secret"
          id="sso-client-secret"
          type="password"
          autoComplete="new-password"
          placeholder={initial.has_secret ? 'Saved' : ''}
          value={secret}
          disabled={locked}
          onChange={(e) => setSecret(e.target.value)}
          hint={
            initial.has_secret
              ? 'Leave empty to keep the saved one.'
              : 'Stored encrypted, and never shown again.'
          }
        />
        <Field
          label="Button label"
          id="sso-label"
          maxLength={60}
          placeholder="Continue with SSO"
          value={label}
          disabled={locked}
          onChange={(e) => setLabel(e.target.value)}
        />
        <div className="dl-field is-full">
          <label htmlFor="sso-redirect">Redirect URI</label>
          <div className="inline">
            <input
              id="sso-redirect"
              className="dl-input"
              type="text"
              readOnly
              value={initial.redirect_url}
              onFocus={(e) => e.currentTarget.select()}
              aria-describedby="sso-redirect-hint"
            />
            <button
              className="dl-btn"
              type="button"
              disabled={initial.redirect_url === ''}
              onClick={() => void copyRedirect()}
            >
              Copy
            </button>
          </div>
          <span className="dl-hint" id="sso-redirect-hint">
            Enter this exact address at your provider.
          </span>
        </div>
      </div>

      <div className="chips">
        <button className="dl-btn is-primary" type="submit" disabled={locked}>
          Save
        </button>
        <button
          className="dl-btn"
          type="button"
          disabled={locked || issuer.trim() === ''}
          onClick={() => void test()}
        >
          Test connection
        </button>
      </div>
      {error !== null ? <ErrorText>{error}</ErrorText> : null}
      {note !== null ? (
        <p className="dl-status is-ok" role="status">
          <Icon name="check" />
          {note}
        </p>
      ) : null}
    </form>
  );
}
