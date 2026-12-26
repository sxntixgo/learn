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

test('a page for admins says why it refuses, without going back and forth to sign in', async ({
  page,
}) => {
  // The web client once mapped 401 and 403 to the same outcome: a refusal
  // redirected to /login, which found a valid session and redirected back.
  const visited: string[] = [];
  page.on('framenavigated', (frame) => {
    if (frame === page.mainFrame()) visited.push(new URL(frame.url()).pathname);
  });

  await signIn(page, fixtures.viewportUser.email, fixtures.viewportUser.password, '/admin/audit');

  await expect(page).toHaveURL(/\/no-access/);
  await expect(page.getByRole('heading', { name: 'Not available to this account' })).toBeVisible();
  await expect(page.getByText(/Signing in again will not change that/)).toBeVisible();
  expect(visited.filter((p) => p === '/login').length, visited.join(' -> ')).toBeLessThan(3);

  await page.getByRole('main').getByRole('link', { name: 'Courses' }).click();
  await expect(page.getByRole('heading', { name: 'Courses', level: 1 })).toBeVisible();
});

test('an admin takes courses like everybody else', async ({ page }) => {
  await signIn(page, fixtures.adminUser.email, fixtures.adminUser.password, '/');
  await expect(page.getByRole('heading', { name: 'Courses', level: 1 })).toBeVisible();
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
