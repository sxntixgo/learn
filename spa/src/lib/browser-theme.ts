/*
 * Browser-side theme plumbing: the parts of web's theme story that were
 * done by Next's server (reading the cookie in layout.tsx, writing it in
 * setThemeAction) now happen here. The `theme` cookie is not HttpOnly —
 * web wrote it from a Server Action response header and read it with
 * cookies(); both halves are plain document.cookie access in the browser.
 *
 * No inline <script> sets data-theme before hydration (a CSP-hostile move
 * some SPAs take): rootLoader calls applyTheme() as early as any code runs
 * in this document, which is the same paint order fonts.css already has.
 */

import { resolveThemePreference, themeDataAttribute, THEME_COOKIE_NAME, type ThemePreference } from './theme';

/** Read + resolve the cookie exactly like layout.tsx did (invalid/absent → 'system'). */
export function readThemePreference(): ThemePreference {
  const match = document.cookie.match(new RegExp(`(?:^|; )${THEME_COOKIE_NAME}=([^;]*)`));
  return resolveThemePreference(match ? decodeURIComponent(match[1] ?? '') : undefined);
}

/** Mirror layout.tsx's `data-theme={themeDataAttribute(theme)}` on <html>. */
export function applyTheme(theme: ThemePreference): void {
  const attribute = themeDataAttribute(theme);
  if (attribute) document.documentElement.dataset.theme = attribute;
  else delete document.documentElement.dataset.theme;
}

/** Persist a preference. 'system' clears the cookie, matching web's setThemeAction. */
function writeThemeCookie(theme: ThemePreference): void {
  // max-age=0 deletes for 'system': no expiry to honour for "follow the OS",
  // and a stale explicit choice must not outlive the visitor's intent. One
  // max-age per cookie string — duplicate attributes are implementation-
  // defined territory, and web's Server Action set exactly one too.
  const value = theme === 'system' ? '' : `=${encodeURIComponent(theme)}`;
  const age = theme === 'system' ? 0 : 60 * 60 * 24 * 365; // THEME_COOKIE_MAX_AGE's value, as a literal for Set-Cookie
  document.cookie = `${THEME_COOKIE_NAME}${value}; path=/; max-age=${age}; samesite=lax`;
}

/** Fired on window whenever a ThemeToggle instance changes the preference. */
export const THEME_CHANGE_EVENT = 'learn-theme-change';

/** Apply + persist + tell every other mounted toggle (banner, account menu). */
export function setThemePreference(theme: ThemePreference): void {
  applyTheme(theme);
  writeThemeCookie(theme);
  window.dispatchEvent(new CustomEvent<ThemePreference>(THEME_CHANGE_EVENT, { detail: theme }));
}
