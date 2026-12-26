import { readFileSync } from 'node:fs';
import {
  test,
  expect,
  type Browser,
  type BrowserContext,
  type Locator,
  type Page,
} from '@playwright/test';
import type { E2eFixtures } from '../fixtures.ts';
import { E2E_COURSE_TAG } from '../fixtures.ts';
import { NAV_SIDEBAR_FROM_PX } from '../../spa/src/lib/heatmap.ts';

test('an anonymous visit redirects to sign in', async ({ page }) => {
  await page.goto('/');

  await expect(page).toHaveURL(/\/login(\?|$)/);
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
});

/*
 * The list of courses, measured at four widths. What it lists for whom is in
 * core-journeys.spec.ts and the API's own tests.
 */

const fixturesPath = new URL('../.fixtures.json', import.meta.url);
const fixtures: E2eFixtures = JSON.parse(readFileSync(fixturesPath, 'utf8'));

const WIDTHS = [
  { name: 'iPhone', width: 375, height: 812 },
  { name: 'iPad portrait', width: 834, height: 1194 },
  { name: 'iPad landscape', width: 1194, height: 834 },
  { name: 'Desktop', width: 1440, height: 900 },
] as const;

function tierOf(width: number): 'narrow' | 'wide' {
  return width >= NAV_SIDEBAR_FROM_PX ? 'wide' : 'narrow';
}

// Serial, and signed in exactly once — the same reason home.spec.ts and
// viewport.spec.ts give: five concurrent Argon2id logins reproduced a flake
// in another spec twice.
test.describe.configure({ mode: 'serial' });

let coursesState: Awaited<ReturnType<BrowserContext['storageState']>>;

test.beforeAll(async ({ browser, baseURL }) => {
  const context = await browser.newContext({ baseURL });
  const page = await context.newPage();
  await page.goto(`/login?next=${encodeURIComponent('/')}`);
  await page.getByLabel('Username').fill(fixtures.viewportUser.email);
  await page.getByLabel('Password').fill(fixtures.viewportUser.password);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(/\/$/);
  coursesState = await context.storageState();
  await context.close();
});

async function withCourses<T>(
  browser: Browser,
  baseURL: string | undefined,
  viewport: { width: number; height: number },
  run: (page: Page) => Promise<T>,
  path = '/'
): Promise<T> {
  const context = await browser.newContext({ baseURL, storageState: coursesState, viewport });
  try {
    const page = await context.newPage();
    await page.goto(path);
    await expect(page.getByRole('heading', { name: 'Courses', level: 1 })).toBeVisible();
    return await run(page);
  } finally {
    await context.close();
  }
}

/**
 * "Present" means it occupies pixels, not that it is in the DOM.
 *
 * `toBeVisible()` alone would pass for an element the layout has collapsed to
 * zero width — precisely what a mis-specified grid column does. So both:
 * visible AND a real box.
 */
async function expectRendered(
  locator: Locator,
  label: string
): Promise<{ x: number; y: number; width: number; height: number }> {
  await expect(locator, `${label} is not visible`).toBeVisible();
  const box = await locator.boundingBox();
  expect(box, `${label} has no bounding box`).not.toBeNull();
  expect(box!.width, `${label} rendered ${box!.width}px wide`).toBeGreaterThan(0);
  expect(box!.height, `${label} rendered ${box!.height}px tall`).toBeGreaterThan(0);
  return box!;
}

for (const { name, width, height } of WIDTHS) {
  const tier = tierOf(width);

  test(`every M2 element renders at ${width} (${name}, ${tier} tier)`, async ({
    browser,
    baseURL,
  }) => {
    await withCourses(browser, baseURL, { width, height }, async (page) => {
      // ---- THE DELIVERABLE: no progress banner, at this width, in this
      // theme's default. "Where you left off" is Home's region name
      // (ResumeBanner.tsx) and must not exist here at all — not zero-sized,
      // not visually hidden, ABSENT.
      await expect(page.getByRole('region', { name: 'Where you left off' })).toHaveCount(0);
      await expect(page.getByText('Where you left off')).toHaveCount(0);
      // And no stats tiles either — Streak / This week were the banner's,
      // and nothing else on this page has a reason to say either word.
      await expect(page.getByText('Streak', { exact: false })).toHaveCount(0);
      await expect(page.getByText('This week', { exact: false })).toHaveCount(0);

      // ---- The filter row (src/lib/catalog.ts): "All courses" plus one
      // chip per tag actually present on the returned courses.
      const filters = page.getByRole('navigation', { name: 'Filter by tag' });
      await expectRendered(filters, 'the filter row');
      await expectRendered(
        filters.getByRole('link', { name: 'All courses' }),
        'the "All courses" filter'
      );
      await expectRendered(
        filters.getByRole('link', { name: E2E_COURSE_TAG, exact: true }),
        'the seeded tag filter'
      );

      // ---- The course list itself: at least the seeded course, rendered
      // exactly once (a CSS-hidden per-tier duplicate would satisfy a bare
      // toBeVisible() but put the title in the page twice for a screen
      // reader).
      await expect(page.getByRole('heading', { name: 'E2E Course', level: 2 })).toHaveCount(1);
      await expectRendered(
        page.getByRole('link', { name: /E2E Course/ }).first(),
        'the seeded course card'
      );

      // ---- And the page fits its viewport. 375 is where this fails first.
      const overflow = await page.evaluate(
        () => document.documentElement.scrollWidth - document.documentElement.clientWidth
      );
      expect(overflow, 'the page scrolls horizontally').toBeLessThanOrEqual(1);
    });
  });
}

test('selecting a tag keeps the courses that carry it', async ({ browser, baseURL }) => {
  await withCourses(
    browser,
    baseURL,
    { width: 1440, height: 900 },
    async (page) => {
      const filters = page.getByRole('navigation', { name: 'Filter by tag' });
      const chip = filters.getByRole('link', { name: E2E_COURSE_TAG, exact: true });
      await expect(chip).toHaveAttribute('data-active', 'false');

      await chip.click();
      await expect(page).toHaveURL(new RegExp(`\\?tag=${E2E_COURSE_TAG}$`));
      await expect(page.getByRole('heading', { name: 'Courses', level: 1 })).toBeVisible();

      // Still there — it carries the tag we just selected.
      await expect(page.getByRole('heading', { name: 'E2E Course', level: 2 })).toBeVisible();
      // And the chip now marks itself the active one (border + weight, design
      // §14.2's "gold is structural only, never a fill" — data-active carries
      // the state, not a colour alone).
      await expect(
        filters.getByRole('link', { name: E2E_COURSE_TAG, exact: true })
      ).toHaveAttribute('data-active', 'true');
    },
    '/'
  );
});

test('a tag no course carries narrows the list to a dedicated empty state', async ({
  browser,
  baseURL,
}) => {
  await withCourses(
    browser,
    baseURL,
    { width: 375, height: 812 },
    async (page) => {
      await expect(page.getByRole('heading', { name: 'E2E Course', level: 2 })).toHaveCount(0);
      // Distinct from "No courses yet." (courses.length === 0) — this is
      // "courses exist, none carry THIS tag", and the two must not read the
      // same to someone who cannot see which one is true.
      await expect(page.getByText('No courses with this tag')).toBeVisible();
      await expect(page.getByText('No courses yet')).toHaveCount(0);
    },
    '/?tag=not-a-real-tag-e2e'
  );
});
