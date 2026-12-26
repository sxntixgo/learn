import { readFileSync } from 'node:fs';
import { test, expect, type Page } from '@playwright/test';
import type { E2eFixtures } from '../fixtures.ts';
import { E2E_AVATAR_HANDLE } from '../fixtures.ts';

const fixtures: E2eFixtures = JSON.parse(
  readFileSync(new URL('../.fixtures.json', import.meta.url), 'utf8')
);

async function signIn(page: Page, email: string, password: string, next: string) {
  await page.goto(`/login?next=${encodeURIComponent(next)}`);
  await page.getByLabel('Username').fill(email);
  await page.getByLabel('Password').fill(password);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(/^(?!.*\/login\?).*$/);
}

test('an admin gives a course nobody owns to somebody', async ({ page }) => {
  await signIn(page, fixtures.adminUser.email, fixtures.adminUser.password, '/admin/courses');
  await expect(page.getByRole('heading', { name: 'Admin', level: 1 })).toBeVisible();
  // Only what nobody owns: other people's courses are not the admin's business.
  await expect(page.getByRole('region', { name: 'E2E Course', exact: true })).toHaveCount(0);
  const card = page.getByRole('region', { name: 'E2E Unowned Course' });

  await card.getByLabel('New owner').fill('nobody-with-this-name');
  await card.getByRole('button', { name: 'Change owner' }).click();
  const dialog = page.getByRole('alertdialog');
  await dialog.getByRole('button', { name: 'Change owner' }).click();
  await expect(card.getByRole('alert')).toBeVisible();

  await card.getByLabel('New owner').fill(E2E_AVATAR_HANDLE);
  await card.getByRole('button', { name: 'Change owner' }).click();
  await dialog.getByRole('button', { name: 'Change owner' }).click();
  await expect(card).toHaveCount(0);
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Admin', level: 1 })).toBeVisible();
  await expect(card).toHaveCount(0);
});

test('nobody else gets the page, or a way to it', async ({ page }) => {
  await signIn(page, fixtures.viewportUser.email, fixtures.viewportUser.password, '/');
  const nav = page.getByRole('navigation', { name: 'Primary' });
  await expect(nav.getByRole('link', { name: 'Grading queue' })).toBeVisible();
  await expect(nav.getByRole('link', { name: 'Admin' })).toHaveCount(0);
  for (const path of ['/admin/courses', '/admin/audit', '/settings/users', '/settings/sso', '/settings/activity']) {
    await page.goto(path);
    await expect(page).toHaveURL(/\/no-access/);
  }
});
