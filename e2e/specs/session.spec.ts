import { readFileSync } from 'node:fs';
import { test, expect, type Page } from '@playwright/test';
import type { E2eFixtures } from '../fixtures.ts';

/*
 * Two failures found by running the app behind Caddy for the first time.
 * Both are about what happens AFTER a successful login, which is why a suite
 * that always signed in as the right role for the page it was testing never
 * saw either.
 */
const fixtures: E2eFixtures = JSON.parse(
  readFileSync(new URL('../.fixtures.json', import.meta.url), 'utf8')
);

test.describe.configure({ mode: 'serial' });

async function signIn(page: Page, email: string, password: string, next: string) {
  await page.goto(`/login?next=${encodeURIComponent(next)}`);
  await page.getByLabel('Username').fill(email);
  await page.getByLabel('Password').fill(password);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(/^(?!.*\/login\?).*$/);
}

test('an admin landing on the catalog is told why, not bounced between two pages', async ({
  page,
}) => {
  // THE BUG: `course:list` is student-only (§5.1 — operator accounts have no
  // learner surface), so the catalog 403s for an admin. The web client mapped
  // 401 and 403 to the same outcome, so it redirected to /login; /login found
  // a valid session and redirected back. Firefox reported "the page isn't
  // redirecting properly".
  const redirects: string[] = [];
  page.on('framenavigated', (frame) => {
    if (frame === page.mainFrame()) redirects.push(new URL(frame.url()).pathname);
  });

  await signIn(page, fixtures.adminUser.email, fixtures.adminUser.password, '/');

  await expect(page).toHaveURL(/\/no-access/);
  await expect(page.getByRole('heading', { name: 'Not available to this account' })).toBeVisible();
  // It must say the thing the loop could not: you are already signed in.
  await expect(page.getByText(/Signing in again will not change that/)).toBeVisible();

  // And it must actually terminate. Anything above a handful of navigations
  // is the loop coming back in a new form.
  expect(redirects.filter((p) => p === '/login').length, redirects.join(' -> ')).toBeLessThan(3);
});

test('the no-access page offers somewhere the account can actually go', async ({ page }) => {
  await signIn(page, fixtures.adminUser.email, fixtures.adminUser.password, '/');
  await expect(page).toHaveURL(/\/no-access/);

  // Derived from capability probes, not roles — /api/v1/me carries none, and
  // the endpoint that does is itself student-only.
  const users = page.locator('main').getByRole('link', { name: 'Users' });
  await expect(users).toBeVisible();
  await users.click();
  await expect(page).toHaveURL(/\/settings\/users$/);
  // The link has to lead somewhere that works, not back here.
  await expect(page).not.toHaveURL(/no-access/);
});

test('a student is unaffected — the catalog still opens', async ({ page }) => {
  // The split must not turn a working page into a refusal.
  await signIn(page, fixtures.viewportUser.email, fixtures.viewportUser.password, '/');
  await expect(page).toHaveURL(/\/$/);
  await expect(page).not.toHaveURL(/no-access|login/);
});

test('the session survives navigation — one cookie covering the whole site', async ({
  page,
  context,
}) => {
  // The defect this spec was written for: rotating refresh tokens no client
  // spent, so the access cookie simply expired after fifteen minutes and the
  // session was over. Server-side sessions remove both halves of that design:
  // ONE `session` cookie, scoped to / so every request carries it, with a
  // sliding idle window instead of an expiry nobody refreshed.
  //
  // A DEDICATED ACCOUNT: signing out everywhere (or deleting the account) in
  // any other spec ends sessions by USER, and specs run concurrently — this
  // cookie must belong only to this test.
  await signIn(page, fixtures.sessionUser.email, fixtures.sessionUser.password, '/');

  const before = await context.cookies();
  const names = before.map((c) => c.name);
  expect(names, 'login sets the session cookie').toContain('session');
  expect(names, 'the JWT-era cookies are gone').not.toContain('learn_at');
  expect(names).not.toContain('learn_rt');

  // Scoped to / — a path-scoped auth cookie is what the browser never sent.
  const sessionCookie = before.find((c) => c.name === 'session');
  expect(sessionCookie?.path).toBe('/');

  await page.goto('/'); // a full reload rides on the same stored session

  await expect(page).not.toHaveURL(/login/);
  const after = (await context.cookies()).find((c) => c.name === 'session');
  expect(after?.value, 'an ordinary request does not rotate the session').toBe(
    sessionCookie?.value
  );
});

test('a signed-out visitor still goes to sign in, not to no-access', async ({ page }) => {
  // The correction to the first attempt at this fix. The API answers 403 for
  // an anonymous caller too, so keying the remedy off the status alone sent
  // signed-out visitors to a page that told them they were signed in.
  await page.goto('/');
  await expect(page).toHaveURL(/\/login/);
  await expect(page).not.toHaveURL(/no-access/);
  await expect(page.getByRole('heading', { name: 'Sign in to Learn App' })).toBeVisible();
});
