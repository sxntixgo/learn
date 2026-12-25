import { describe, expect, it } from 'vitest';
import { ssoButtonLabel, ssoErrorMessage, ssoLoginHref } from './sso';

describe('ssoErrorMessage', () => {
  it('explains every code the API sends back', () => {
    for (const code of [
      'sso_disabled',
      'sso_unavailable',
      'sso_denied',
      'sso_expired',
      'sso_state',
      'sso_failed',
      'sso_unverified',
      'sso_no_group',
    ]) {
      expect(ssoErrorMessage(code), code).toMatch(/\w/);
    }
  });

  it('tells someone in no learn group to ask an administrator', () => {
    expect(ssoErrorMessage('sso_no_group')).toMatch(/administrator/);
  });

  it('shows nothing for no code, an unknown code, or an inherited property name', () => {
    expect(ssoErrorMessage(undefined)).toBeNull();
    expect(ssoErrorMessage('<script>')).toBeNull();
    expect(ssoErrorMessage('toString')).toBeNull();
  });
});

describe('ssoLoginHref', () => {
  it("starts at web's own relay route and carries where to land", () => {
    expect(ssoLoginHref('/')).toBe('/auth/sso/login');
    expect(ssoLoginHref('/courses/intro?tab=2')).toBe(
      '/auth/sso/login?next=%2Fcourses%2Fintro%3Ftab%3D2'
    );
  });
});

describe('ssoButtonLabel', () => {
  it('makes a sentence of a bare provider name, and keeps one that already is', () => {
    expect(ssoButtonLabel('authentik')).toBe('Sign in with authentik');
    expect(ssoButtonLabel('Continue with SSO')).toBe('Continue with SSO');
    expect(ssoButtonLabel(null)).toBe('Sign in with single sign-on');
  });
});
