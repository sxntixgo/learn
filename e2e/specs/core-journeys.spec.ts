import { readFileSync } from 'node:fs';
import { test, expect, type Browser, type Page } from '@playwright/test';
import type { E2eFixtures } from '../fixtures.ts';
import { E2E_REGISTER } from '../fixtures.ts';

/*
 * How somebody new gets to a course: they register, an admin accepts them, an
 * owner shares a course with their username, and they take it. One spec, because
 * every step needs what the step before made. All assertions are on what the
 * page shows.
 */
const fixtures: E2eFixtures = JSON.parse(
  readFileSync(new URL('../.fixtures.json', import.meta.url), 'utf8')
);

async function signIn(page: Page, email: string, password: string, next: string) {
  await page.goto(`/login?next=${encodeURIComponent(next)}`);
  await page.getByLabel('Username').fill(email);
  await page.getByLabel('Password').fill(password);
  await page.getByRole('button', { name: 'Sign in' }).click();
}

async function as(
  browser: Browser,
  who: { email: string; password: string },
  path: string,
  run: (page: Page) => Promise<void>
) {
  const context = await browser.newContext();
  const page = await context.newPage();
  await signIn(page, who.email, who.password, path);
  await page.waitForURL((url) => url.pathname === path);
  await run(page);
  await context.close();
}

test('register, be accepted, get a course, take it, and leave it', async ({ page, browser }) => {
  const { email, handle, password, displayName } = E2E_REGISTER;
  const coursePath = `/courses/${fixtures.courseSlug}`;

  await test.step('register', async () => {
    await page.goto('/login');
    await page.getByRole('link', { name: 'Create an account' }).click();
    await page.getByLabel('E-mail address').fill(email);
    await page.getByLabel('Username').fill(handle);
    await page.getByLabel('Display name').fill(displayName);
    await page.getByLabel('Password', { exact: true }).fill(password);
    await page.getByLabel('Repeat the password').fill('another-password');
    await page.getByRole('button', { name: 'Create account' }).click();
    await expect(page.getByText("The passwords don't match.")).toBeVisible();
    await expect(page.getByLabel('Username')).toHaveValue(handle);

    await page.getByLabel('Repeat the password').fill(password);
    await page.getByRole('button', { name: 'Create account' }).click();
    await expect(page.getByText('Your account waits for an admin.')).toBeVisible();
  });

  await test.step('cannot sign in while waiting', async () => {
    await signIn(page, email, password, '/');
    await expect(page.getByRole('alert')).toBeVisible();
    await expect(page).toHaveURL(/\/login/);
  });

  await test.step('an admin accepts them', async () => {
    await as(browser, fixtures.adminUser, '/settings/users', async (admin) => {
      const waiting = admin.getByRole('region', { name: 'Waiting for you' });
      await waiting.getByRole('button', { name: new RegExp(`^Accept .*${handle}`) }).click();
      await expect(admin.getByText(/can sign in now/)).toBeVisible();
    });
  });

  await test.step('has no courses yet', async () => {
    await signIn(page, email, password, '/');
    await expect(page.getByText('No courses yet')).toBeVisible();
    await page.goto(coursePath);
    await expect(page.getByRole('heading', { name: 'E2E Course' })).toHaveCount(0);
  });

  await test.step('the owner shares a course', async () => {
    await as(browser, fixtures.ownerUser, coursePath, async (owner) => {
      const people = owner.getByRole('region', { name: 'People' });
      await people.getByLabel('Share with').fill('nobody-with-this-name');
      await people.getByRole('button', { name: 'Share', exact: true }).click();
      await expect(people.getByRole('alert')).toBeVisible();
      await people.getByLabel('Share with').fill(handle);
      await people.getByRole('button', { name: 'Share', exact: true }).click();
      await expect(people.getByRole('list', { name: 'Shared with' })).toContainText(displayName);
    });
  });

  await test.step('the admin reads it in Activity, with the sign-ins', async () => {
    await as(browser, fixtures.adminUser, '/settings/activity', async (admin) => {
      await expect(admin.getByText(/course shared/i).first()).toBeVisible();
      await expect(admin.getByText('Signed in with a password').first()).toBeVisible();
    });
  });

  await test.step('it is in their courses at once', async () => {
    await page.goto('/');
    await page
      .getByRole('main')
      .getByRole('link', { name: /E2E Course/ })
      .click();
    await expect(page.getByRole('heading', { name: 'E2E Course', level: 1 })).toBeVisible();
    await expect(page.getByRole('region', { name: 'People' })).toHaveCount(0);
  });

  await test.step('read a lesson and mark it complete', async () => {
    await page.getByRole('link', { name: /Getting started/ }).click();
    await expect(page.getByRole('heading', { name: 'Getting started', level: 1 })).toBeVisible();
    await expect(page.getByText('hello, e2e')).toBeVisible();
    await page.getByRole('button', { name: 'Mark complete' }).click();
    await expect(page.getByText('Completed')).toBeVisible();
    await page
      .getByRole('navigation', { name: 'Primary' })
      .getByRole('link', { name: 'Home' })
      .click();
    await expect(page.getByText('Getting started, E2E Course')).toBeVisible();
  });

  await test.step('the owner sees how far they are', async () => {
    await as(browser, fixtures.ownerUser, coursePath, async (owner) => {
      const row = owner
        .getByRole('list', { name: 'Shared with' })
        .getByRole('listitem')
        .filter({ hasText: displayName });
      await expect(row).toContainText('1 of 2 lessons');
    });
  });

  await test.step('leave it', async () => {
    await page.goto(coursePath);
    await page.getByRole('button', { name: 'More for this course' }).click();
    await page.getByRole('menuitem', { name: 'Leave course' }).click();
    await page.getByRole('alertdialog').getByRole('button', { name: 'Leave course' }).click();
    await expect(page.getByText('No courses yet')).toBeVisible();
  });
});
