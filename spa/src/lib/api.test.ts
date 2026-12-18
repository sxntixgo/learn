import { afterEach, describe, expect, it, vi } from 'vitest';
import { fetchCanInvite, fetchIsAdmin, fetchIsTeacher } from './api';

/*
 * The refused-response contract of `apiFetch`, proven through the three role
 * probes the app shell fires on every page load (a signed-out visitor or a
 * student gets 403 from all three). An e2e defect made this worth pinning:
 * apiFetch threw AuthRequiredError/ForbiddenError without consuming the
 * response body, and Chromium keeps an unread fetch response open — so a
 * plain student's every page load left three requests permanently in flight
 * and Playwright's `waitUntil: 'networkidle'` (diagram.spec.ts) never
 * settled. The probes are the path callers can observe the drain from:
 * they receive no Response, so only `bodyUsed` proves it was read.
 */

function stubStatus(status: number): Response[] {
  const responses: Response[] = [];
  vi.stubGlobal('fetch', () => {
    const res = new Response('{"message":"Forbidden"}', {
      status,
      headers: { 'content-type': 'application/json' },
    });
    responses.push(res);
    return Promise.resolve(res);
  });
  return responses;
}

afterEach(() => vi.unstubAllGlobals());

describe('role probes against a refused floor', () => {
  for (const [name, probe] of [
    ['fetchIsTeacher', fetchIsTeacher],
    ['fetchCanInvite', fetchCanInvite],
    ['fetchIsAdmin', fetchIsAdmin],
  ] as const) {
    it(`${name} answers "no" and drains the refused body on 403`, async () => {
      const responses = stubStatus(403);
      await expect(probe()).resolves.toBe(false);
      expect(responses).toHaveLength(1);
      // The assertion that fails before apiFetch reads the error body: an
      // unconsumed stream keeps the request open in Chromium forever.
      expect(responses[0]?.bodyUsed).toBe(true);
    });

    it(`${name} answers "no" and drains on 401 without a refresh path`, async () => {
      const responses = stubStatus(401);
      await expect(probe()).resolves.toBe(false);
      expect(responses[0]?.bodyUsed).toBe(true);
    });
  }

  it("a permitted floor still resolves true through the caller's own read", async () => {
    const responses = stubStatus(200);
    await expect(fetchIsTeacher()).resolves.toBe(true);
    // The fix must drain refusals inside apiFetch only: an ok response is
    // returned untouched and consumed by fetchGradingQueue's res.json().
    expect(responses[0]?.bodyUsed).toBe(true);
  });
});
