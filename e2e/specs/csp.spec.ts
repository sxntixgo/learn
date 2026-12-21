import { test, expect, type Page } from '@playwright/test';

/**
 * Gate 6's outstanding item: **open the app in a real browser with the CSP
 * on.** Until now the policy was verified structurally only —
 * `api-go/internal/webui` asserts which directives the string contains,
 * which is a statement about a string, not about a browser. A policy can be
 * word-perfect and still break the app, or be silently inert, and neither
 * shows up in a unit test.
 *
 * The served document now comes from the Go binary (the SPA plus its own
 * static assets on one origin), so `script-src` is exactly `'self'`: no
 * inline scripts to authorise, nothing for a per-request nonce to protect.
 * That makes this file's job narrower than it was under server rendering,
 * not smaller — a blank page or a blocked subresource still only shows up
 * here.
 *
 * WHY EACH ASSERTION IS HERE, rather than just "no violations":
 *
 *  - "No violations" alone is satisfiable by a page that loaded nothing.
 *    `hydrated()` proves the bundle actually EXECUTED and rendered into
 *    #root, so a green run means the policy is both enforced and survivable.
 *  - The policy itself is pinned: `script-src 'self'` with zero inline
 *    scripts in the document. If an inline script or a foreign origin creeps
 *    back in, either this assertion or the violation collector catches it.
 */

// Routes chosen for the distinct things they make the browser load: the
// dashboard (heatmap SVG + client components), a lesson (Shiki's inline
// style attributes, the annotatable code block), and the manifest link that
// `manifest-src` governs. Anonymous routes are included because an
// unauthenticated visitor is the one whose browser an injected script would
// most like to reach.
const ROUTES = ['/', '/login', '/search?q=lesson'] as const;

interface Violation {
  directive: string;
  blocked: string;
}

/**
 * Collects CSP violations the way the BROWSER reports them, not the way we
 * imagine it would. `securitypolicyviolation` is a DOM event, so it catches
 * blocked subresources and inline handlers that never reach the console in a
 * form we could match on reliably.
 */
async function collectViolations(page: Page): Promise<Violation[]> {
  const violations: Violation[] = [];
  await page.exposeFunction('__reportCspViolation', (v: Violation) => {
    violations.push(v);
  });
  await page.addInitScript(() => {
    document.addEventListener('securitypolicyviolation', (event) => {
      const e = event as SecurityPolicyViolationEvent;
      void (
        window as unknown as { __reportCspViolation: (v: Violation) => void }
      ).__reportCspViolation({
        directive: e.effectiveDirective || e.violatedDirective,
        blocked: e.blockedURI,
      });
    });
  });
  return violations;
}

/**
 * True once the app's own scripts have run: React rendered into #root
 * (script-src 'self' let the bundle run; there is no inline script and no
 * nonce to hand out).
 */
async function hydrated(page: Page): Promise<boolean> {
  return page
    .waitForFunction(
      () => (document.getElementById('root')?.childElementCount ?? 0) > 0,
      undefined,
      { timeout: 10_000 }
    )
    .then(
      () => true,
      () => false
    );
}

test.describe('the CSP, as a browser actually applies it', () => {
  for (const route of ROUTES) {
    test(`${route} loads and runs with zero CSP violations`, async ({ page }) => {
      const violations = await collectViolations(page);

      const response = await page.goto(route);
      expect(response, `no response for ${route}`).not.toBeNull();
      expect(response!.status(), `${route} should render, not error`).toBeLessThan(400);

      const csp = response!.headers()['content-security-policy'];
      expect(csp, `${route} served without a CSP — the proxy matcher missed it`).toBeTruthy();

      expect(
        await hydrated(page),
        `${route}: the app's own scripts never ran — script-src blocked ` +
          `the bundle it is supposed to allow.`
      ).toBe(true);

      expect(violations, `${route} reported CSP violations`).toEqual([]);
    });
  }

  test('the policy allows no inline or foreign script at all', async ({ page }) => {
    const response = await page.goto('/');
    const csp = response!.headers()['content-security-policy']!;
    const scriptSrc = csp
      .split(';')
      .map((d) => d.trim())
      .find((d) => d.startsWith('script-src'));
    expect(scriptSrc).toBe("script-src 'self'");
    const inline = await page.evaluate(
      () => [...document.querySelectorAll('script:not([src])')].length
    );
    expect(inline, 'the served document carries an inline script').toBe(0);
  });

  test('the web app manifest is fetchable under the policy (Phase 14)', async ({
    page,
    context,
  }) => {
    // The regression this guards: without `manifest-src 'self'` the browser's
    // fetch of the manifest falls through to `default-src 'none'` and is
    // blocked even though the server 200s it — so Add to Home Screen silently
    // gets nothing.
    //
    // THE FETCH HAS TO BE PROVOKED. Chromium does not download the manifest
    // on page load; it does it when something asks — the install prompt, or
    // `Page.getAppManifest` over CDP, which is the same code path. An earlier
    // version of this test called `page.request.get(href)` instead and passed
    // with `manifest-src` DELETED from the policy, because Playwright's
    // request API is not a browser fetch and no CSP applies to it. It
    // asserted that a file was served, which was never in doubt.
    //
    // Verified by mutation: with `manifest-src 'self'` removed from
    // web/proxy.ts, the request fails with errorText `csp`, the browser fires
    // `securitypolicyviolation` naming manifest-src, and `data` comes back
    // empty with a synthesized default manifest in its place.
    const violations = await collectViolations(page);
    await page.goto('/', { waitUntil: 'networkidle' });

    const href = await page.getAttribute('link[rel="manifest"]', 'href');
    expect(href, 'no <link rel="manifest"> in the document').toBeTruthy();

    const cdp = await context.newCDPSession(page);
    const result = (await cdp.send('Page.getAppManifest')) as { url?: string; data?: string };

    expect(violations.filter((v) => v.directive.includes('manifest'))).toEqual([]);
    expect(result.url, 'the browser resolved no manifest URL').toContain('manifest.webmanifest');
    expect(result.data, 'the browser fetched no manifest body').toBeTruthy();
    expect(JSON.parse(result.data!)).toMatchObject({ display: 'standalone' });
  });

  test('the other security headers are on the response, and HSTS is not (plain HTTP)', async ({
    page,
  }) => {
    const headers = (await page.goto('/'))!.headers();

    expect(headers['x-content-type-options']).toBe('nosniff');
    expect(headers['referrer-policy']).toBe('strict-origin-when-cross-origin');
    expect(headers['x-frame-options']).toBe('DENY');
    expect(headers['permissions-policy']).toContain('geolocation=()');

    // Deliberate: pinning a developer's browser to https://localhost for two
    // years is a self-inflicted outage that is tedious to undo.
    expect(headers['strict-transport-security']).toBeUndefined();
  });
});
