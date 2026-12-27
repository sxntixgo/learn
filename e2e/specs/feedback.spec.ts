/**
 * The Feedback button: hidden until the server has FEEDBACK_URL and FEEDBACK_KEY (faked here at
 * the network), then a sidebar action, or a row in Settings on a phone, opening the kit's dialog.
 */
import { readFileSync } from 'node:fs';
import { test, expect, type Page } from '@playwright/test';
import type { E2eFixtures } from '../fixtures.ts';

const fixtures: E2eFixtures = JSON.parse(
  readFileSync(new URL('../.fixtures.json', import.meta.url), 'utf8')
);

const PHONE = { width: 375, height: 812 };
const DESKTOP = { width: 1440, height: 900 };

async function signIn(page: Page) {
  await page.goto('/login?next=%2F');
  await page.getByLabel('Username').fill(fixtures.viewportUser.email);
  await page.getByLabel('Password').fill(fixtures.viewportUser.password);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(/^(?!.*\/login).*$/);
}

async function feedbackOn(page: Page, sent: string[]) {
  await page.route('**/api/v1/feedback', async (route) => {
    if (route.request().method() === 'GET') return route.fulfill({ json: { enabled: true } });
    sent.push(route.request().postData() ?? '');
    return route.fulfill({ status: 201, json: { ok: true } });
  });
}

async function send(page: Page, sent: string[], text: string) {
  const dialog = page.getByRole('dialog', { name: 'Send feedback' });
  await dialog.getByLabel('Your feedback').fill(text);
  await dialog.getByRole('button', { name: 'Send' }).click();
  await expect(dialog.getByText('Your feedback was sent.')).toBeVisible();
  expect(sent).toHaveLength(1);
  expect(sent[0]).toContain(text);
  await dialog.getByRole('button', { name: 'Done' }).click();
  await expect(dialog).toHaveCount(0);
}

test('no Feedback button while the server has none set up', async ({ page }) => {
  await page.setViewportSize(DESKTOP);
  await signIn(page);
  await expect(page.getByRole('navigation', { name: 'Primary' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Feedback' })).toHaveCount(0);
});

test('sends feedback from the sidebar', async ({ page }) => {
  await page.setViewportSize(DESKTOP);
  const sent: string[] = [];
  await feedbackOn(page, sent);
  await signIn(page);
  await page.getByRole('button', { name: 'Feedback' }).click();
  await send(page, sent, 'The quiz never ends');
});

test('sends feedback from Settings on a phone', async ({ page }) => {
  await page.setViewportSize(PHONE);
  const sent: string[] = [];
  await feedbackOn(page, sent);
  await signIn(page);
  await page.goto('/settings');
  await page.getByRole('button', { name: 'Send feedback' }).click();
  await send(page, sent, 'Too small on a phone');
});
