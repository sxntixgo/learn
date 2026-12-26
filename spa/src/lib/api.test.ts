import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  AuthRequiredError,
  fetchMe,
  fetchMyCourses,
  fetchRegistrationOpen,
  ForbiddenError,
  leaveCourse,
  setCourseOwner,
  shareCourse,
} from './api';

const requests: { url: string; init: RequestInit }[] = [];
const responses: Response[] = [];

function answer(status: number, body: unknown) {
  vi.stubGlobal('fetch', (url: string, init: RequestInit) => {
    requests.push({ url, init });
    const res = new Response(typeof body === 'string' ? body : JSON.stringify(body), { status });
    responses.push(res);
    return Promise.resolve(res);
  });
}

afterEach(() => {
  vi.unstubAllGlobals();
  requests.length = 0;
  responses.length = 0;
});

/*
 * Chromium keeps an unread fetch response open for the life of the page, so
 * apiFetch has to read a refusal's body before it throws. The thrown error
 * carries no Response: only `bodyUsed` proves it.
 */
describe('a refused request', () => {
  it.each([
    [401, AuthRequiredError],
    [403, ForbiddenError],
  ])('%i throws, with the body read', async (status, error) => {
    answer(status, { message: 'Forbidden' });
    await expect(fetchMe()).rejects.toBeInstanceOf(error);
    expect(responses[0]?.bodyUsed).toBe(true);
  });

  it('leaves the sidebar without courses instead of breaking the shell', async () => {
    answer(403, { message: 'Forbidden' });
    await expect(fetchMyCourses()).resolves.toEqual([]);
  });
});

describe('changes to a course', () => {
  it('share it with a username', async () => {
    answer(200, []);
    await expect(shareCourse('a b', 'sam')).resolves.toEqual({ ok: true, value: [] });
    expect(requests[0]).toMatchObject({
      url: '/api/v1/courses/a%20b/people',
      init: { method: 'POST', body: '{"username":"sam"}' },
    });
  });

  it('leave it without a body: the API refuses an empty one that claims to be JSON', async () => {
    answer(200, { enrolled: false });
    await leaveCourse('a');
    expect(requests[0]!.init.headers).toBeUndefined();
  });

  it("answer the API's own words when it refuses, and ours when it has none", async () => {
    answer(404, { message: 'Nobody here has that username.' });
    await expect(setCourseOwner('a', 'x')).resolves.toEqual({
      ok: false,
      message: 'Nobody here has that username.',
    });
    answer(502, '<html>');
    await expect(setCourseOwner('a', 'x')).resolves.toEqual({
      ok: false,
      message: 'Could not change the owner.',
    });
  });
});

describe('fetchRegistrationOpen', () => {
  it('is what the API says, and no when it cannot say', async () => {
    answer(200, { open: true });
    await expect(fetchRegistrationOpen()).resolves.toBe(true);
    answer(500, {});
    await expect(fetchRegistrationOpen()).resolves.toBe(false);
  });
});
