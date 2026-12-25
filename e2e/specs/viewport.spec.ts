import { readFileSync } from 'node:fs';
import { test, expect, type Browser, type BrowserContext, type Page } from '@playwright/test';
import type { E2eFixtures } from '../fixtures.ts';
import { E2E_VIEWPORT_HANDLE } from '../fixtures.ts';

// Phase 15 task 3: viewport specs at 375 / 834 / 1440 (plan's Phase 15,
// third bullet). Tasks 1 (harness) and 2 (core journeys) are done; this
// file adds the one kind of assertion nothing before it could make —
// computed layout, measured in a real browser, never markup or CSS source.
//
// Every UI claim through Phase 14 was verified by reading served markup,
// which is structurally blind to layout (plan, Phase 15 preamble). This
// file exists to be the check that catches what that could not — and it
// found something. See "the visible window matches..." below.
//
// AUTH, two decisions:
//
// 1. task 2's core-journeys.spec.ts consumes the one seeded platform invite
//    (single-use by design, §13) to prove registration itself works. These
//    specs don't need to exercise registration — they need a signed-in
//    session to reach the heatmap/feed (behind auth, design §10) and the
//    lesson reader — so they sign in as api-go/internal/e2eseed's separate
//    `viewportUser` fixture (an already-registered account with a known
//    password) instead of racing task 2 for the invite.
//
// 2. Signing in for real goes through Argon2id (api-go/internal/auth/password.go),
//    deliberately expensive (design §13). Measured empirically while
//    building this file: five independent `page.goto('/login')` round trips
//    here, running concurrently with core-journeys.spec.ts's own
//    registration (also an Argon2id hash) under this harness's
//    `fullyParallel` config, pushed that OTHER spec's 5s default assertion
//    timeout into a genuine, reproducible flake (`await expect(page).
//    toHaveURL(/\/me$/)` timing out while its "Accepting…" button was still
//    pending) — reproduced twice, gone once this file logs in only once.
//    So: sign in ONE time in `beforeAll`, capture the resulting cookies via
//    `context.storageState()`, and hand every test a fresh context seeded
//    from that captured state instead of a fresh login. No production code
//    or other spec file changes; the fix stays inside this file.

const fixturesPath = new URL('../.fixtures.json', import.meta.url);
const fixtures: E2eFixtures = JSON.parse(readFileSync(fixturesPath, 'utf8'));

const PHONE = { width: 375, height: 812 };
const TABLET = { width: 834, height: 1194 };
const IPAD_LANDSCAPE = { width: 1194, height: 834 };
const DESKTOP = { width: 1440, height: 900 };

// Forces this whole file onto one worker, running serially. Two reasons,
// both about shared load rather than correctness:
//   1. Guarantees `beforeAll` below signs in exactly once (per-worker
//      `beforeAll` would otherwise re-run — and re-hash — once per worker
//      this file's tests happened to land on).
//   2. Caps this file's OWN peak concurrency at one headless-Chromium
//      context at a time, on top of `beforeAll` already cutting its total
//      Argon2id logins from five to one — see the "AUTH, two decisions"
//      comment above for the concurrency flake this combination was
//      written to stop causing. It does not (and can't) control what other
//      spec files do in their own workers.
test.describe.configure({ mode: 'serial' });

/*
 * THE HEATMAP MOVED. It used to be on /me, which was the profile in disguise
 * — the same grid, badges and degrees rendered on both pages from the same
 * data. /me is the activity feed now and the grid lives only on the profile,
 * so this file drives it there. Nothing about the window policy it measures
 * changed.
 */
const HEATMAP_PAGE = `/u/${E2E_VIEWPORT_HANDLE}`;

let authState: Awaited<ReturnType<BrowserContext['storageState']>>;

test.beforeAll(async ({ browser, baseURL }) => {
  const context = await browser.newContext({ baseURL });
  const page = await context.newPage();
  await page.goto(`/login?next=${encodeURIComponent(HEATMAP_PAGE)}`);
  await page.getByLabel('Username').fill(fixtures.viewportUser.email);
  await page.getByLabel('Password').fill(fixtures.viewportUser.password);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(new RegExp(`${HEATMAP_PAGE}$`));
  authState = await context.storageState();
  await context.close();
});

/** A fresh context/page carrying the one captured signed-in session — no per-test login. */
/**
 * The SPA paints the shell after its first fetches (Next sent it in the HTML),
 * so `goto` resolving at `load` does not yet mean there is a <main> to
 * measure. Raw `page.evaluate` measurements wait for it first.
 */
async function shellPainted(page: Page): Promise<void> {
  await page.locator('main').first().waitFor();
}

async function withAuthedPage<T>(
  browser: Browser,
  baseURL: string | undefined,
  viewport: { width: number; height: number },
  run: (page: Page) => Promise<T>
): Promise<T> {
  const context = await browser.newContext({ baseURL, storageState: authState, viewport });
  try {
    const page = await context.newPage();
    return await run(page);
  } finally {
    await context.close();
  }
}

test.describe('the contribution heatmap window (design §10)', () => {
  /**
   * Counts week columns whose entire column sits inside the scroller's own
   * unclipped box — i.e. genuinely visible without scrolling, not merely
   * present somewhere in the DOM. Every viewport renders the SAME roughly-53
   * week columns in the DOM at all times (Heatmap.tsx: "the server renders
   * all 53 weeks... reached by scrolling, with no second request"), so a
   * plain DOM node count could never tell 375px apart from 1440px — only
   * this kind of geometry check, done in a real browser, can.
   */
  async function visibleWeekColumns(page: Page): Promise<number> {
    const grid = page.getByRole('grid', { name: /Activity heatmap/ });
    return grid.evaluate((table) => {
      // table -> .rail -> .scroller (heatmap.module.css's structure).
      const scroller = table.parentElement!.parentElement as HTMLElement;
      const scrollerRect = scroller.getBoundingClientRect();
      const row = table.querySelector('tbody tr');
      if (!row) return 0;

      // The weekday label is STICKY: it stays pinned at the left edge while
      // the grid scrolls (it is scrolled to the current week by default), so
      // cells slide UNDERNEATH it. A cell behind the label is not visible,
      // however much of it is inside the scroller's box — counting from the
      // scroller's left edge instead of the label's right edge overstates the
      // window by exactly the one column the label covers.
      const label = row.querySelector('th');
      const leftEdge = label ? label.getBoundingClientRect().right : scrollerRect.left;

      const EPS = 1; // px, for sub-pixel layout rounding
      let visible = 0;
      for (const cell of Array.from(row.querySelectorAll('td'))) {
        const r = cell.getBoundingClientRect();
        if (r.left >= leftEdge - EPS && r.right <= scrollerRect.right + EPS) {
          visible += 1;
        }
      }
      return visible;
    });
  }

  test('genuinely shows more weeks without scrolling as the viewport widens', async ({
    browser,
    baseURL,
  }) => {
    await withAuthedPage(browser, baseURL, PHONE, async (page) => {
      await page.goto(HEATMAP_PAGE);
      await shellPainted(page);
      const phone = await visibleWeekColumns(page);

      await page.setViewportSize(TABLET);
      const tablet = await visibleWeekColumns(page);

      await page.setViewportSize(DESKTOP);
      const desktop = await visibleWeekColumns(page);

      // Design §10: "roughly 13 weeks on phone, 26 on tablet, 53 on
      // desktop" — a genuinely different column count at each width, not
      // one fixed count wearing three different cell sizes.
      expect(phone).toBeGreaterThanOrEqual(8);
      expect(tablet).toBeGreaterThan(phone);
      expect(desktop).toBeGreaterThan(tablet);
      expect(desktop).toBeGreaterThanOrEqual(45);
    });
  });
});

test.describe('the lesson prose column holds its measure (design §14.1/§14.2: "52ch")', () => {
  test('never exceeds its resolved 52ch max-width, which itself stays constant across all four widths', async ({
    browser,
    baseURL,
  }) => {
    await withAuthedPage(browser, baseURL, PHONE, async (page) => {
      await page.goto(`/courses/${fixtures.courseSlug}/lessons/${fixtures.lessonSlug}`);

      const resolvedMeasures: number[] = [];
      // All four widths this design is checked at (artboard-spec §14.3):
      // 375 (iPhone), 834 (iPad portrait), 1194 (iPad landscape), 1440
      // (Desktop) — not just three, since the wide tier's contents panel
      // (Contents.tsx) changes how much room is available beside the
      // reading column, and the acceptance criterion is that prose does
      // not move even though the layout around it does.
      for (const viewport of [PHONE, TABLET, IPAD_LANDSCAPE, DESKTOP]) {
        await page.setViewportSize(viewport);

        // The seeded lesson's closing prose block (api-go/internal/e2eseed)
        // — rendered inside `<div className={styles.prose}>` (lesson
        // page.tsx), the element `--measure-prose: 52ch` actually
        // constrains.
        const closingParagraph = page.getByText(/closing paragraph/);
        await expect(closingParagraph).toBeVisible();

        const metrics = await closingParagraph.evaluate((p) => {
          const prose = p.parentElement as HTMLElement;
          // getComputedStyle resolves `max-width: 52ch` against the real,
          // rendered font (Figtree at the reader's 17px reading
          // size, per app.css) into an actual px value — exactly the
          // "measure it in the browser, not by hand" the task calls for,
          // since `ch` has no fixed px conversion.
          const resolvedMaxWidthPx = Number.parseFloat(getComputedStyle(prose).maxWidth);
          const renderedWidthPx = prose.getBoundingClientRect().width;
          return { resolvedMaxWidthPx, renderedWidthPx };
        });

        expect(metrics.renderedWidthPx).toBeLessThanOrEqual(metrics.resolvedMaxWidthPx + 1);
        resolvedMeasures.push(metrics.resolvedMaxWidthPx);
      }

      // Design §14.2: "Prose measure stays constant across breakpoints" —
      // the resolved 52ch value itself must not move as the viewport
      // widens, whether or not the wide-tier contents panel happens to be
      // open next to it.
      for (const measure of resolvedMeasures) {
        expect(measure).toBeCloseTo(resolvedMeasures[0]!, 0);
      }

      // Sanity against the reader artboards' own drawn value: 52ch at
      // `font: 400 19px 'Source Serif 4'` resolves to exactly 600px
      // (tokens.css's own comment on --measure-prose records how that was
      // measured) — not some unrelated cascade value.
      expect(resolvedMeasures[0]!).toBeGreaterThan(500);
      expect(resolvedMeasures[0]!).toBeLessThan(620);
    });
  });

  test('a code block escapes to --measure-breakout and is wider at 1440 than at 375', async ({
    browser,
    baseURL,
  }) => {
    await withAuthedPage(browser, baseURL, PHONE, async (page) => {
      await page.goto(`/courses/${fixtures.courseSlug}/lessons/${fixtures.lessonSlug}`);

      // The seeded lesson's one code block (api-go/internal/e2eseed),
      // rendered inside `<div className={styles.code}>` (lesson
      // page.tsx) — the breakout container `--measure-breakout` widens at
      // 834/1440 (tokens.css) while `.prose` above does not.
      const codeBlock = page.locator('.shiki').first();

      await page.setViewportSize(PHONE);
      await expect(codeBlock).toBeVisible();
      const widthAtPhone = await codeBlock.evaluate((el) => el.getBoundingClientRect().width);

      await page.setViewportSize(DESKTOP);
      const widthAtDesktop = await codeBlock.evaluate((el) => el.getBoundingClientRect().width);

      expect(widthAtDesktop).toBeGreaterThan(widthAtPhone);
    });
  });
});
