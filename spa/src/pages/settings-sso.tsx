import { useEffect, useRef } from 'react';
import { useLoaderData } from 'react-router';
import type { SsoSettings } from '../lib/api';
import { fetchSsoSettings, saveSsoSettings, testSsoIssuer } from '../lib/api';
import { withAuthRedirect } from '../lib/require-auth';
import { ssoScreen } from '../daylight/sso.js';

/*
 * The admin single-sign-on screen: the one every app has (daylight/sso.js). Access is the API's
 * decision like every /admin route: a refusal arrives here as the ForbiddenError
 * `withAuthRedirect` turns into a trip to /no-access — no local role check (CLAUDE.md rule 2).
 *
 * Without APP_SECRET there is no key to seal a client secret under: GET answers 404 (null here), or
 * the environment's values with `locked`. The screen says so rather than offer a form that can only fail.
 */

const NO_KEY =
  'Saving a client secret needs APP_SECRET, and it is not set. Create one with "openssl rand -base64 48", add it to the environment and restart.';

const OFF: SsoSettings = {
  source: 'off',
  enabled: false,
  issuer: '',
  client_id: '',
  button_label: '',
  scopes: [],
  has_secret: false,
  secret_unreadable: false,
  redirect_url: '',
  updated_at: '',
  updated_by: '',
  locked: true,
};

const viewOf = (settings: SsoSettings) => ({
  ...settings,
  locked: settings.locked ? NO_KEY : undefined,
});

export async function ssoLoader(): Promise<SsoSettings | null> {
  return withAuthRedirect('/settings/sso', () => fetchSsoSettings());
}

export default function SettingsSsoPage() {
  const settings = (useLoaderData() as SsoSettings | null) ?? OFF;
  const root = useRef<HTMLDivElement>(null);
  useEffect(
    () =>
      ssoScreen(root.current!, {
        sub: 'Accounts are matched by verified email, so nobody gets a second one.',
        load: async () => viewOf(settings),
        save: async (patch) => {
          const result = await saveSsoSettings(patch);
          if (!result.ok) throw new Error(result.message);
          return viewOf(result.settings);
        },
        test: async (issuer) => {
          const result = await testSsoIssuer(issuer);
          if (!result.ok) throw new Error(result.message);
          return result.authorizationEndpoint;
        },
      }),
    [settings]
  );
  return <div ref={root} />;
}
