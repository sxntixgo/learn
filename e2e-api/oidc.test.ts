import { describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient, setCookies, type ApiResponse } from './lib/client.ts';

// The OIDC surface as an instance with NO provider configured answers it —
// which is every instance this suite boots. The redirect targets are part of
// the contract: web's /login page keys its entire SSO error UX off them.

const url = () => inject('CONTRACT_API_URL');

describe('GET /api/v1/auth/oidc/config', () => {
  it('is public and reports the provider as disabled', async () => {
    const res = await createClient(url()).get('/api/v1/auth/oidc/config');

    expect(res.status).toBe(200);
    expect(res.json).toEqual({ enabled: false, name: null });
  });
});

describe('GET /api/v1/auth/oidc/login', () => {
  it('redirects anonymous callers to the sso_disabled login error', async () => {
    const res = await createClient(url()).get('/api/v1/auth/oidc/login');

    expect(res.status).toBe(302); // or whatever Location follows; asserted below
    expectLocationAndClear(res, '/login?sso_error=sso_disabled');
  });
});

describe('GET /api/v1/auth/oidc/callback', () => {
  it('refuses a request with no state cookie', async () => {
    const res = await createClient(url()).get('/api/v1/auth/oidc/callback?code=x&state=y');
    expect(res.status).toBe(302);
    expectLocationAndClear(res, '/login?sso_error=sso_disabled');
  });

  it('refuses a forged state cookie', async () => {
    const client = createClient(url());
    // The real cookie is signed with OIDC_STATE_SECRET; any other value —
    // including one of the right shape — must be refused.
    client.seedCookie('learn_oidc', 'a'.repeat(43), '/api/v1/auth/oidc');
    const res = await client.get('/api/v1/auth/oidc/callback?code=x&state=y');
    expect(res.status).toBe(302);
    expectLocationAndClear(res, '/login?sso_error=sso_disabled');
  });

  it('refuses a valid-shaped state while the provider is disabled', async () => {
    // Same refusal regardless of query shape: missing params do not produce
    // a 400 here — an unconfigured instance always answers the same redirect.
    for (const path of [
      '/api/v1/auth/oidc/callback',
      '/api/v1/auth/oidc/callback?code=x',
      '/api/v1/auth/oidc/callback?state=y',
      '/api/v1/auth/oidc/callback?error=access_denied&error_description=nope',
    ]) {
      const res = await createClient(url()).get(path);
      expect(res.status).toBe(302);
      expectLocationAndClear(res, '/login?sso_error=sso_disabled');
    }
  });
});

/**
 * Every OIDC failure is the same three things: a 302 to this exact location,
 * the state cookie cleared (empty value), and no body.
 */
function expectLocationAndClear(res: ApiResponse, location: string): void {
  expect(res.headers.get('location')).toBe(location);
  expect(res.text).toBe('');

  const cookies = setCookies(res);
  const stateCookie = cookies.find((c) => c.name === 'learn_oidc');
  expect(stateCookie, 'state cookie is cleared on every refusal').toBeDefined();
  expect(stateCookie?.value).toBe('');
}
