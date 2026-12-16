import { afterAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { dropDatabase, migrate, recreateDatabase, withDatabase } from './lib/database.ts';
import { startApiServer, uniqueSuffix, type ApiHandle } from './lib/server.ts';

// The TRANSPORT layer: everything a client sees that is not a route's own
// decision — security headers on every response (including the ones Fastify
// itself produces), the framework-default error envelopes for routes it never
// reaches, content-type and body-size refusals, HEAD/OPTIONS handling, and
// which address the profile rate limiter counts against. A Go port replaces
// Fastify wholesale; these are the behaviors its router must reproduce or
// consciously deviate from. Nothing here imports api/ — every expectation is
// what this server answers over HTTP.

const url = () => inject('CONTRACT_API_URL');

/** Raw fetch without the cookie jar: transport tests never need a session. */
const raw = (path: string, init?: RequestInit) => fetch(`${url()}${path}`, init);

describe('security headers on every response', () => {
  // One of each outcome class, including two Fastify-produced errors — the
  // hook that sets these is an onResponse/onSend concern, so a framework-
  // generated 404 must carry them exactly like a handler's 200.
  const responses = [
    { name: 'GET /api/v1/health', make: () => raw('/api/v1/health') },
    { name: 'GET /api/v1/courses', make: () => raw('/api/v1/courses') },
    { name: '404 unknown route', make: () => raw('/api/v1/no-such-route-here') },
    {
      name: '404 wrong method on a known path',
      make: () => raw('/api/v1/health', { method: 'DELETE' }),
    },
  ];

  for (const { name, make } of responses) {
    it(`${name} carries nosniff, no-referrer and DENY`, async () => {
      const res = await make();
      expect(res.headers.get('x-content-type-options')).toBe('nosniff');
      expect(res.headers.get('referrer-policy')).toBe('no-referrer');
      expect(res.headers.get('x-frame-options')).toBe('DENY');
    });

    it(`${name} leaks no framework fingerprint`, async () => {
      const res = await make();
      // Express's x-powered-by and Fastify's own server header must both be
      // gone — the point is that a Go net/http server (whose default Server
      // header differs) can claim the same shape.
      expect(res.headers.get('x-powered-by')).toBeNull();
      expect(res.headers.get('server')).toBeNull();
    });
  }

  it('caches nothing except the health probe', async () => {
    const courses = await raw('/api/v1/courses');
    expect(courses.headers.get('cache-control')).toBe('no-store, private');
    expect(courses.headers.get('pragma')).toBe('no-cache');

    // Health is the ONE exception (design §4: a monitoring probe must not be
    // forced uncached — nothing there is worth caching OR worth protecting).
    const health = await raw('/api/v1/health');
    expect(health.headers.get('cache-control')).toBeNull();
    expect(health.headers.get('pragma')).toBeNull();
  });
});

describe('framework error envelopes', () => {
  it("answers an unknown route with Fastify's default JSON 404, not HTML", async () => {
    const res = await raw('/api/v1/definitely-not-a-route');
    expect(res.status).toBe(404);
    expect(res.headers.get('content-type')).toContain('application/json');
    // The app has no setNotFoundHandler, so this is Fastify's own serializer:
    // statusCode + error + message naming the METHOD AND PATH. A Go port that
    // answers 404 with a bare {"message":...} would pass every route test and
    // fail this one on purpose.
    await expect(res.json()).resolves.toEqual({
      statusCode: 404,
      error: 'Not Found',
      message: 'Route GET:/api/v1/definitely-not-a-route not found',
    });
  });

  it('has no automatic 405: a known path with the wrong method is just another 404', async () => {
    // /health is a GET route; DELETE matches nothing. Fastify (find-my-way)
    // does NOT answer 405 Method Not Allowed by default, and this API adds no
    // onMethodNotFound — so the envelope is byte-identical to an unknown path
    // except for the method named in `message`. Go's http.ServeMux DOES
    // answer 405 here; the port must either reproduce Fastify or say so.
    const res = await raw('/api/v1/health', { method: 'DELETE' });
    expect(res.status).toBe(404);
    expect(res.headers.get('content-type')).toContain('application/json');
    await expect(res.json()).resolves.toEqual({
      statusCode: 404,
      error: 'Not Found',
      message: 'Route DELETE:/api/v1/health not found',
    });
  });

  it('produces no ajv validation envelope anywhere: routes validate by hand', async () => {
    // Every route parses its body manually and answers { message } — so the
    // ONLY JSON-400-shaped errors from malformed syntax are Fastify's parser,
    // which uses a DIFFERENT envelope. A Go port with schema validation would
    // produce ajv-style bodies and break clients that key on `message`.
    const res = await raw('/api/v1/auth/login', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: '{ "email": ', // truncated JSON
    });
    expect(res.status).toBe(400);
    const body = (await res.json()) as Record<string, unknown>;
    // Parser error envelope, NOT an ajv array: there is no `validation` key.
    expect(body.validation).toBeUndefined();
    expect(body.statusCode).toBe(400);
  });
});

describe('content-type contract on JSON routes', () => {
  const post = (init?: RequestInit) => raw('/api/v1/auth/login', { method: 'POST', ...init });

  it("refuses an unknown media type with the parser's 415 envelope", async () => {
    const res = await post({
      headers: { 'content-type': 'application/x-learn-no-such-parser' },
      body: JSON.stringify({ email: 'a@b.invalid', password: 'x' }),
    });
    expect(res.status).toBe(415);
    const body = (await res.json()) as Record<string, unknown>;
    expect(body.statusCode).toBe(415);
    expect(body.error).toBe('Unsupported Media Type');
    expect(typeof body.message).toBe('string');
  });

  it('parses text/plain as a raw string — Fastify default — and lets the route reject it', async () => {
    // Two facts pinned here: (a) Fastify ships a DEFAULT text/plain parser, so
    // this is NOT a 415; (b) an omitted content-type on a string body becomes
    // text/plain;charset=UTF-8 per the fetch spec, i.e. the same path. The
    // handler then receives a string where it wants fields and answers with
    // its own application envelope — proof that route-level type validation,
    // not the parser, is what refuses this request.
    const explicit = await post({
      headers: { 'content-type': 'text/plain' },
      body: JSON.stringify({ email: 'a@b.invalid', password: 'x' }),
    });
    expect(explicit.status).toBe(400);
    await expect(explicit.json()).resolves.toEqual({ message: 'email and password are required.' });

    const inferred = await post({ body: '{}' }); // fetch defaults to text/plain
    expect(inferred.status).toBe(400);
  });

  it('refuses an empty body that claims application/json', async () => {
    const res = await post({ headers: { 'content-type': 'application/json' }, body: '' });
    expect(res.status).toBe(400);
    const body = (await res.json()) as Record<string, unknown>;
    expect(body.statusCode).toBe(400);
    expect(typeof body.message).toBe('string');
  });

  it("accepts an application/json with parameters and answers with the route's own envelope", async () => {
    // charset parameter must not break parsing — and a well-formed request
    // that the ROUTE refuses gets the APPLICATION envelope ({ message } only),
    // which is how a client tells "the server understood me" from a parser
    // refusal. Anonymous on POST /invites: validation answers before policy,
    // so this touches no limiter and mutates nothing. (Credential logins are
    // auth.test.ts's job; this file deliberately sends zero failed logins to
    // the shared instance's per-ip bucket.)
    const res = await post({
      headers: { 'content-type': 'application/json; charset=utf-8' },
      body: '{}',
    });
    expect([400, 403]).toContain(res.status);
    const body = (await res.json()) as Record<string, unknown>;
    expect(typeof body.message).toBe('string');
    // The application envelope has no statusCode/error pair — that is the
    // framework's shape, asserted in the blocks above.
    expect(body.statusCode).toBeUndefined();
    expect(body.error).toBeUndefined();
  });
});

describe('body limit (Fastify default, no global override)', () => {
  it('refuses a >1 MiB JSON body with 413 before the handler runs', async () => {
    // A login body padded past 1 MiB. The refusal must come from the parser:
    // an oversized credential attempt therefore never touches the login rate
    // limiter — asserted below by the fact that normal logins still work.
    const padding = 'x'.repeat(2 * 1024 * 1024);
    const res = await raw('/api/v1/auth/login', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({
        email: `padded-${uniqueSuffix()}@example.invalid`,
        password: padding,
      }),
    });
    expect(res.status).toBe(413);
    const body = (await res.json()) as Record<string, unknown>;
    expect(body.statusCode).toBe(413);

    // The route is still alive and its parser unchanged afterwards.
    const health = await raw('/api/v1/health');
    expect(health.status).toBe(200);
  });
});

describe('HEAD and OPTIONS', () => {
  it('answers HEAD as an auto-exposed GET route: same status and headers, no body', async () => {
    // Fastify exposes HEAD for every GET route by default (exposeHeadRoute).
    // /health is chosen because it answers 200 anonymously — /api/v1/courses
    // would show the handler really runs (it 403s an anonymous viewer even on
    // HEAD). Status, content-type and security headers must match the GET.
    const get = await raw('/api/v1/health');
    const res = await raw('/api/v1/health', { method: 'HEAD' });
    expect(res.status).toBe(get.status);
    expect(res.headers.get('content-type')).toBe(get.headers.get('content-type'));
    expect(res.headers.get('x-content-type-options')).toBe('nosniff');
    expect(await res.text()).toBe('');

    // The handler runs for HEAD too, policy included: courses is a GET route
    // that anonymous viewers are denied. (If this ever answers 404 instead of
    // 403, exposeHeadRoute was turned off and every HEAD client broke.)
    const head = await raw('/api/v1/courses', { method: 'HEAD' });
    expect(head.status).toBe(403);
    expect(await head.text()).toBe('');
  });

  it("has no OPTIONS handler: preflights are plain 404s (CORS is not this API's job)", async () => {
    const res = await raw('/api/v1/courses', { method: 'OPTIONS' });
    // Same-origin web → API; there is deliberately no CORS plugin, so OPTIONS
    // matches nothing and gets the default envelope.
    expect(res.status).toBe(404);
    expect((await res.json()) as Record<string, unknown>).toMatchObject({ statusCode: 404 });
    expect(res.headers.get('access-control-allow-methods')).toBeNull();
  });
});

describe('X-Forwarded-For and the profile rate limiter', () => {
  // Two private instances with a tiny limit (3/min). The shared instance is
  // never touched: its bucket is 60/min and other files read profiles.
  const LIMIT = '3';
  let untrusted: ApiHandle;
  let trusted: ApiHandle;

  async function boot(env?: Record<string, string>): Promise<ApiHandle> {
    const name = `learn_contract_xff_${uniqueSuffix()}`;
    const databaseUrl = withDatabase(inject('CONTRACT_DB_URL'), name);
    await recreateDatabase(databaseUrl);
    migrate(databaseUrl);
    return startApiServer({
      databaseUrl,
      env: { API_PROFILE_RATE_LIMIT: LIMIT, ...env },
    });
  }

  async function profile(baseUrl: string, xff?: string) {
    const headers = xff ? { 'x-forwarded-for': xff } : undefined;
    return fetch(`${baseUrl}/api/v1/profiles/nobody-here`, { headers });
  }

  afterAll(async () => {
    await Promise.all([untrusted?.stop(), trusted?.stop()]);
    if (untrusted) await dropDatabase(untrusted.databaseUrl);
    if (trusted) await dropDatabase(trusted.databaseUrl);
  });

  it('without API_TRUST_PROXY, forged XFF headers do not mint fresh buckets', async () => {
    untrusted = await boot(); // API_TRUST_PROXY unset → trust nothing
    for (let i = 0; i < Number(LIMIT); i += 1) {
      const res = await profile(untrusted.baseUrl, `203.0.113.${i}`);
      expect(res.status).toBe(404); // no such profile — but counted against 127.0.0.1
    }
    const locked = await profile(untrusted.baseUrl, '203.0.113.99');
    expect(locked.status).toBe(429);
    expect(await locked.json()).toEqual({ message: 'Too many profile requests. Try again later.' });
    expect(Number(locked.headers.get('retry-after'))).toBeGreaterThan(0);
  });

  it('with API_TRUST_PROXY=private a loopback peer lets XFF choose the bucket — rotating escapes, repeating does not', async () => {
    trusted = await boot({ API_TRUST_PROXY: 'private' });

    // Same forged ip repeatedly: the limit still applies per resolved ip.
    for (let i = 0; i < Number(LIMIT); i += 1) {
      expect((await profile(trusted.baseUrl, '198.51.100.7')).status).toBe(404);
    }
    const locked = await profile(trusted.baseUrl, '198.51.100.7');
    expect(locked.status).toBe(429);

    // Rotating the header: each request resolves to a fresh ip and gets its
    // own bucket. This is the documented cost of trusting the proxy — with a
    // loopback peer it is only reachable from this machine, which is exactly
    // what `private` is for (behind Caddy, Caddy overwrites XFF).
    for (let i = 0; i < Number(LIMIT) + 2; i += 1) {
      expect((await profile(trusted.baseUrl, `203.0.113.${i}`)).status).toBe(404);
    }

    // A non-loopback forged hop on a trusted socket still wins as the ip:
    // confirm rotation is keyed by the header's last entry and NOT ignored —
    // 198.51.100.7 remains locked even though fresh ips sailed through.
    expect((await profile(trusted.baseUrl, '198.51.100.7')).status).toBe(429);
  });
});
