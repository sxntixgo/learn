import { expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient } from './lib/client.ts';

// GET /api/v1/health — the operator's liveness probe — plus the shape of an
// unknown route, which every port must answer identically.

const url = () => inject('CONTRACT_API_URL');

it('GET /api/v1/health is 200 {"status":"ok"} for anonymous callers', async () => {
  const res = await createClient(url()).get('/api/v1/health');

  expect(res.status).toBe(200);
  expect(res.headers.get('content-type')).toContain('application/json');
  expect(res.json).toEqual({ status: 'ok' });
});

it('GET /api/v1/setup is {"bootstrapped": <boolean>} with no session', async () => {
  const res = await createClient(url()).get('/api/v1/setup');

  expect(res.status).toBe(200);
  // Nothing in this suite bootstraps the shared database (the setup lifecycle
  // runs against a scratch instance), so the pin is exact — and its keys are
  // asserted separately so a drift reports as an extra/missing key, not just
  // a wrong value.
  expect(Object.keys(res.json as object)).toEqual(['bootstrapped']);
  expect(res.json).toEqual({ bootstrapped: false });
});

it("an unknown /api/v1 route answers Fastify's default 404 envelope", async () => {
  const res = await createClient(url()).get('/api/v1/definitely-not-a-route');

  expect(res.status).toBe(404);
  expect(res.json).toEqual({
    message: 'Route GET:/api/v1/definitely-not-a-route not found',
    error: 'Not Found',
    statusCode: 404,
  });
});
