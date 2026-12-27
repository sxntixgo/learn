/**
 * The app shell at its three shapes: a sidebar that is always open from 1000 px, a sidebar behind
 * a button between 720 and 1000 px, and a floating bar at the bottom of a phone.
 */
import { readFileSync } from 'node:fs';
import { test, expect, type Browser, type BrowserContext, type Page } from '@playwright/test';
import type { E2eFixtures } from '../fixtures.ts';

const fixtures: E2eFixtures = JSON.parse(
  readFileSync(new URL('../.fixtures.json', import.meta.url), 'utf8')
);

const PHONE = { width: 375, height: 812 };
const TABLET = { width: 834, height: 1194 };
const IPAD_LANDSCAPE = { width: 1194, height: 834 };
const DESKTOP = { width: 1440, height: 900 };

test.describe.configure({ mode: 'serial' });

type State = Awaited<ReturnType<BrowserContext['storageState']>>;
let user: State;
let feed: State;
let admin: State;

test.beforeAll(async ({ browser, baseURL }) => {
  const signIn = async (user: { email: string; password: string }) => {
    const context = await browser.newContext({ baseURL });
    const page = await context.newPage();
    await page.goto('/login?next=%2F');
    await page.getByLabel('Username').fill(user.email);
    await page.getByLabel('Password').fill(user.password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await page.waitForURL(/^(?!.*\/login).*$/);
    const state = await context.storageState();
    await context.close();
    return state;
  };
  user = await signIn(fixtures.viewportUser);
  feed = await signIn(fixtures.feedUser);
  admin = await signIn(fixtures.adminUser);
});

async function open(
  browser: Browser,
  viewport: { width: number; height: number },
  path: string,
  run: (page: Page) => Promise<void>,
  state: State = user
) {
  const context = await browser.newContext({ viewport, storageState: state });
  try {
    const page = await context.newPage();
    await page.goto(path);
    await page.getByRole('heading', { level: 1 }).waitFor();
    await run(page);
  } finally {
    await context.close();
  }
}

const primary = (page: Page) => page.getByRole('navigation', { name: 'Primary' });

for (const viewport of [IPAD_LANDSCAPE, DESKTOP]) {
  test(`${viewport.width}: the sidebar is always open, and stays while the page scrolls`, async ({
    browser,
  }) => {
    await open(browser, viewport, '/me', async (page) => {
      const nav = primary(page);
      await expect(nav).toBeVisible();
      await expect(page.getByRole('button', { name: 'Open sidebar' })).toHaveCount(0);
      expect((await nav.boundingBox())!.width).toBe(248);

      const before = (await nav.boundingBox())!;
      const main = (await page.locator('main').boundingBox())!;
      expect(main.x, 'the page runs under the sidebar').toBeGreaterThanOrEqual(
        before.x + before.width
      );
      await page.evaluate(() => {
        const spacer = document.createElement('div');
        spacer.style.height = '3000px';
        document.querySelector('main')!.appendChild(spacer);
        window.scrollTo(0, 1200);
      });
      const after = (await nav.boundingBox())!;
      expect(after.y).toBeGreaterThanOrEqual(0);
      expect(after.y + after.height).toBeLessThanOrEqual(viewport.height);
      await expect(
        nav.getByRole('button', { name: /: profile, settings and sign out$/ })
      ).toBeInViewport();
    });
  });
}

test('the sidebar lists the enrolled courses with their progress', async ({ browser }) => {
  await open(
    browser,
    DESKTOP,
    '/me',
    async (page) => {
      const courses = primary(page).getByRole('group', { name: 'Your courses' });
      await expect(courses.getByRole('link').first()).toContainText(/%\s*complete/);
    },
    feed
  );
});

test('834: the sidebar opens over the page, holds focus, and closes on Escape', async ({
  browser,
}) => {
  await open(browser, TABLET, '/me', async (page) => {
    await expect(primary(page)).toHaveCount(0);
    const button = page.getByRole('button', { name: 'Open sidebar' });
    const width = (await page.locator('main').boundingBox())!.width;
    await button.click();
    const sidebar = page.getByRole('dialog', { name: 'Primary' });
    await expect(sidebar).toBeVisible();
    expect((await page.locator('main').boundingBox())!.width).toBe(width);

    for (let i = 0; i < 25; i += 1) {
      await page.keyboard.press('Tab');
      expect(
        // The browser's own chrome gets a turn between the last item and the first.
        await sidebar.evaluate(
          (el) => document.activeElement === document.body || el.contains(document.activeElement)
        ),
        `focus left the sidebar after ${i + 1} tabs`
      ).toBe(true);
    }

    await page.keyboard.press('Escape');
    await expect(sidebar).toHaveCount(0);
    await expect(button).toBeFocused();
  });
});

test('834: following a link closes the sidebar', async ({ browser }) => {
  await open(browser, TABLET, '/me', async (page) => {
    await page.getByRole('button', { name: 'Open sidebar' }).click();
    const sidebar = page.getByRole('dialog', { name: 'Primary' });
    await sidebar.getByRole('link', { name: 'Search' }).click();
    await page.waitForURL(/\/search$/);
    await expect(sidebar).toHaveCount(0);
  });
});

test('375: the bar floats at the bottom and never covers the end of the page', async ({
  browser,
}) => {
  await open(browser, PHONE, '/me', async (page) => {
    const bar = primary(page);
    await expect(bar.getByRole('link')).toHaveText(['Home', 'Courses', 'Search', 'Settings']);
    await expect(page.getByRole('button', { name: 'Open sidebar' })).toHaveCount(0);

    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
    const barTop = (await bar.boundingBox())!.y;
    const last = await page
      .locator('main > *')
      .last()
      .evaluate((el) => el.getBoundingClientRect().bottom);
    expect(last, 'the last block ends behind the bar').toBeLessThanOrEqual(barTop + 1);

    await bar.getByRole('link', { name: 'Search' }).click();
    await page.waitForURL(/\/search$/);
    await expect(bar.getByRole('link', { name: 'Search' })).toHaveAttribute('aria-current', 'page');
  });
});

for (const viewport of [PHONE, DESKTOP]) {
  test(`${viewport.width}: the app's name leads to no other app`, async ({ browser }) => {
    await open(browser, viewport, '/me', async (page) => {
      await expect(page.getByRole('button', { name: /switch app/ })).toHaveCount(0);
      await expect(page.getByText('Better News')).toHaveCount(0);
    });
  });
}

test.describe('settings hold what the account menu used to', () => {
  test('375: a list, where each section opens its own page', async ({ browser }) => {
    await open(browser, PHONE, '/settings', async (page) => {
      // Yours, then the app's: the groups of the sidebar's account menu and Settings.
      await expect(page.getByRole('region', { name: 'You' }).getByRole('button')).toHaveText([
        'Profile',
      ]);
      await expect(page.getByRole('region', { name: 'App' }).getByRole('button')).toHaveText([
        'View',
      ]);
      await page.getByRole('button', { name: 'Profile' }).click();
      await expect(page).toHaveURL(/\/settings\/profile$/);
      await expect(page.getByRole('button', { name: 'Sign out' })).toBeVisible();
    });
  });

  test('1440: the theme applies right away and survives a reload', async ({ browser }) => {
    await open(browser, DESKTOP, '/settings/view', async (page) => {
      const background = () => page.evaluate(() => getComputedStyle(document.body).backgroundColor);
      const light = await background();
      await page.getByRole('group', { name: 'Theme' }).getByText('Dark').click();
      await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
      expect(await background()).not.toBe(light);
      await page.reload();
      await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
    });
  });

  test('an admin has users and sign-on, and a profile like everybody else', async ({ browser }) => {
    await open(
      browser,
      DESKTOP,
      '/settings',
      async (page) => {
        // Settings opens on the app's first tab; Profile is under Your account.
        await expect(page).toHaveURL(/\/settings\/view$/);
        await expect(page.getByRole('heading', { level: 1 })).toHaveText('Settings');
        await expect(page.getByRole('tab')).toHaveText([
          'View',
          'Users',
          'Feedback',
          'Single sign-on',
          'Activity',
        ]);
        await page.goto('/settings/profile');
        await expect(page.getByRole('heading', { level: 1 })).toHaveText('Your account');
        await expect(page.getByRole('link', { name: 'View your profile' })).toBeVisible();
        await expect(
          page.getByRole('main').getByRole('button', { name: 'Sign out' })
        ).toBeVisible();
      },
      admin
    );
  });

  test('addresses from before still lead to the right section', async ({ browser }) => {
    await open(
      browser,
      DESKTOP,
      '/settings/account',
      async (page) => {
        for (const [from, to] of [
          ['/settings/account', '/settings/profile'],
          ['/settings/appearance', '/settings/view'],
          ['/admin/people', '/settings/users'],
          ['/admin/imports', '/import'],
          ['/admin/sso', '/settings/sso'],
        ] as const) {
          await page.goto(from);
          await expect(page).toHaveURL(new RegExp(`${to}$`));
        }
      },
      admin
    );
  });

  test('1440: the sidebar can be hidden, stays hidden, and the page header brings it back', async ({
    browser,
  }) => {
    await open(browser, DESKTOP, '/search', async (page) => {
      const sidebar = page.locator('nav.dl-sidebar');
      await expect(sidebar).toBeVisible();
      await page.getByRole('button', { name: 'Hide sidebar' }).click();
      await expect(sidebar).toHaveCount(0);
      await page.reload();
      await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
      await expect(sidebar).toHaveCount(0);
      await page.getByRole('button', { name: 'Show sidebar' }).click();
      await expect(sidebar).toBeVisible();
    });
  });

  test('the account menu: your account, Settings, and Sign out', async ({ browser }) => {
    // Its own session: signing out ends it on the server, and the others are shared.
    const context = await browser.newContext({ viewport: DESKTOP });
    const page = await context.newPage();
    await page.goto('/login?next=%2Fsearch');
    await page.getByLabel('Username').fill(fixtures.viewportUser.email);
    await page.getByLabel('Password').fill(fixtures.viewportUser.password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    const account = page
      .getByRole('navigation', { name: 'Primary' })
      .getByRole('button', { name: /: profile, settings and sign out$/ });
    await account.click();
    await expect(page.getByRole('menuitem')).toHaveText(['Your account', 'Settings', 'Sign out']);
    await page.getByRole('menuitem', { name: 'Settings' }).click();
    await expect(page).toHaveURL(/\/settings\/view$/);
    await account.click();
    await page.getByRole('menuitem', { name: 'Sign out' }).click();
    await expect(page).toHaveURL(/\/login/);
    await context.close();
  });

  test('signing out ends at sign in', async ({ browser }) => {
    // Its own session: signing out ends it on the server, and the others are shared.
    const context = await browser.newContext();
    const page = await context.newPage();
    await page.goto('/login?next=%2Fsettings%2Fprofile');
    await page.getByLabel('Username').fill(fixtures.viewportUser.email);
    await page.getByLabel('Password').fill(fixtures.viewportUser.password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await page.getByRole('main').getByRole('button', { name: 'Sign out' }).click();
    await expect(page).toHaveURL(/\/login/);
    await context.close();
  });
});

test.describe('the theme follows the choice, then the system', () => {
  for (const [system, choice] of [
    ['light', 'dark'],
    ['dark', 'light'],
    ['dark', null],
  ] as const) {
    test(`system ${system}, chosen ${choice ?? 'nothing'}`, async ({ browser }) => {
      const context = await browser.newContext({ storageState: user, colorScheme: system });
      const page = await context.newPage();
      await page.goto('/me');
      const read = () =>
        page.evaluate(() => {
          const probe = document.createElement('div');
          probe.style.background = 'var(--ground)';
          document.body.appendChild(probe);
          const color = getComputedStyle(probe).backgroundColor;
          probe.remove();
          return color;
        });
      const set = (theme: string) =>
        page.evaluate((t) => document.documentElement.setAttribute('data-theme', t), theme);
      const initial = await read();
      await set(system);
      expect(await read(), 'no choice must equal the system theme').toBe(initial);
      if (choice) {
        await set(choice);
        expect(await read()).not.toBe(initial);
      }
      await context.close();
    });
  }
});
