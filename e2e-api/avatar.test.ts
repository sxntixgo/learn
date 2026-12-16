import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient, type ApiClient } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import { startApiServer, type ApiHandle } from './lib/server.ts';
import { createUser, type FixtureUser } from './lib/fixtures.ts';
import { jpegGreen, oversizedPng, pngBytes } from './lib/images.ts';

// Avatars (§11.1): raw-bytes PUT, one output size and format whatever you
// send, a public GET whose etag is the stored image's own sha256. This file
// boots its OWN server instance: every public avatar/profile hit spends the
// per-IP profile budget, and these tests make many of them.

const dbUrl = () => inject('CONTRACT_DB_URL');

let api: ApiHandle;
let url: string;
let db: Pool;

beforeAll(async () => {
  api = await startApiServer({ databaseUrl: dbUrl(), env: { API_PROFILE_RATE_LIMIT: '2000' } });
  url = api.baseUrl;
  db = createDb(dbUrl());
});
afterAll(async () => {
  await api.stop();
  await db.end();
});

async function session(): Promise<{ user: FixtureUser; client: ApiClient }> {
  const user = await createUser(db);
  const client = createClient(url);
  expect((await client.post('/api/v1/auth/login', { email: user.email, password: user.password })).status).toBe(200);
  return { user, client };
}

function upload(client: ApiClient, bytes: Buffer, contentType = 'image/png') {
  return client.put('/api/v1/me/avatar', undefined, { body: bytes as unknown as BodyInit, headers: { 'content-type': contentType } });
}

interface AvatarRow {
  content_type: string;
  width: number;
  height: number;
  sha256: string;
  bytes: Buffer;
}

async function avatarRow(userId: string): Promise<AvatarRow | undefined> {
  const { rows } = await db.query<AvatarRow>(
    `select content_type, width::int as width, height::int as height, sha256, bytes from user_avatars where user_id = $1`,
    [userId],
  );
  return rows[0];
}

describe('PUT /api/v1/me/avatar', () => {
  it('is refused for anonymous callers with the policy 403 — not a 401', async () => {
    const put = await upload(createClient(url), pngBytes(8, 8));
    expect(put.status).toBe(403);
    expect(put.json).toEqual({ message: 'Forbidden' });

    const del = await createClient(url).del('/api/v1/me/avatar');
    expect(del.status).toBe(403);
    expect(del.json).toEqual({ message: 'Forbidden' });
  });

  it('re-encodes any accepted image to one webp square and returns the descriptor', async () => {
    const { user, client } = await session();

    const res = await upload(client, pngBytes(40, 24));
    expect(res.status).toBe(200);

    // The response is exactly the avatar descriptor — same object as /me/profile's.
    expect(Object.keys(res.json as object)).toEqual(['kind', 'seed', 'url']);
    const first = res.json as { kind: string; seed: string; url: string };
    expect(first.kind).toBe('upload');

    // Whatever you send, the stored row is webp at one size.
    const row = await avatarRow(user.id);
    expect(row).toBeDefined();
    expect(row?.content_type).toBe('image/webp');
    expect([row?.width, row?.height]).toEqual([256, 256]);
    // RIFF....WEBP — a real webp container, not the png we sent.
    expect(row?.bytes.subarray(0, 4).toString()).toBe('RIFF');
    expect(row?.bytes.subarray(8, 12).toString()).toBe('WEBP');

    // The url cache-busts on content: ?v= is the stored image's sha256 prefix.
    expect(first.url).toBe(`/api/v1/profiles/${user.handle}/avatar?v=${row?.sha256.slice(0, 16)}`);
  });

  it('keeps one stable seed per user and a different url per upload', async () => {
    const { client } = await session();
    // An 8×8 source is UPSCALED to the one size — it is never rejected.
    const first = (await upload(client, pngBytes(8, 8))).json as { seed: string; url: string };

    const second = (await upload(client, jpegGreen, 'image/jpeg')).json as { seed: string; url: string };

    expect(second.seed).toBe(first.seed); // the seed identifies the person, not the image
    expect(second.url).not.toBe(first.url); // while the url tracks the bytes
  });

  it('refuses a content type with no parser with Fastify’s 415', async () => {
    const { client } = await session();
    const res = await upload(client, Buffer.from('GIF89a....'), 'image/gif');
    expect(res.status).toBe(415);
    expect(res.json).toEqual({
      statusCode: 415,
      code: 'FST_ERR_CTP_INVALID_MEDIA_TYPE',
      error: 'Unsupported Media Type',
      message: 'Unsupported Media Type',
    });
  });

  it('refuses an empty body and undecodable bytes with the right status split', async () => {
    const { client } = await session();

    const empty = await upload(client, Buffer.alloc(0));
    expect(empty.status).toBe(400);
    expect(empty.json).toEqual({ message: 'Send the image bytes as the request body.' });

    // Accepted content type, garbage payload: the API's own format allowlist
    // refuses it as a FORMAT problem — sharp's header-parser detail never
    // reaches the wire.
    const garbage = await upload(client, Buffer.from('definitely not an image'));
    expect(garbage.status).toBe(400);
    expect(garbage.json).toEqual({ message: 'Only image/jpeg, image/png, image/webp are accepted.' });
  });

  it('refuses a decompression bomb with 413 and the exact pixel arithmetic', async () => {
    const { client } = await session();
    // 9000×6000 is 54 MP — over the 50 MP ceiling. The file itself stays tiny:
    // only the PNG header declares those dimensions, and the guard reads the
    // header before it decodes anything.
    const bomb = oversizedPng(9000, 6000);
    expect(bomb.length).toBeLessThan(2 * 1024 * 1024);

    const res = await upload(client, bomb);
    expect(res.status).toBe(413);
    expect(res.json).toEqual({ message: 'Image is 9000×6000 (54000000 pixels); the limit is 50000000.' });
  });
});

describe('GET /api/v1/profiles/:handle/avatar', () => {
  it('serves the stored webp with no-store caching and a sha256 etag, honouring If-None-Match', async () => {
    const { user, client } = await session();
    expect((await upload(client, pngBytes(16, 16))).status).toBe(200);

    const res = await createClient(url).get(`/api/v1/profiles/${user.handle}/avatar`);
    expect(res.status).toBe(200);
    expect(res.headers.get('content-type')).toBe('image/webp');
    expect(res.headers.get('cache-control')).toBe('no-store, private'); // §11: never publicly cacheable
    expect(res.headers.get('x-content-type-options')).toBe('nosniff');
    expect(res.headers.get('content-disposition')).toContain('inline');

    const row = await avatarRow(user.id);
    const etag = res.headers.get('etag');
    expect(etag).toBe(`"${row?.sha256}"`); // the FULL digest, quoted

    const cached = await createClient(url).get(`/api/v1/profiles/${user.handle}/avatar`, {
      headers: { 'if-none-match': etag ?? '' },
    });
    expect(cached.status).toBe(304);
  });

  it('404s for a handle with no profile — unknown, malformed, or avatar-less', async () => {
    const { user } = await session(); // exists, but never uploaded
    const anon = createClient(url);

    for (const path of ['/api/v1/profiles/no-such-handle/avatar', `/api/v1/profiles/${encodeURIComponent('bad handle!')}/avatar`]) {
      const res = await anon.get(path);
      expect(res.status).toBe(404);
      expect(res.json).toEqual({ message: 'No such profile.' });
    }

    // A real profile without an uploaded avatar has no file to serve either.
    const bare = await anon.get(`/api/v1/profiles/${user.handle}/avatar`);
    expect(bare.status).toBe(404);
    expect(bare.json).toEqual({ message: 'No such profile.' });
  });

  it('DELETE removes the row, is idempotent, and reverts the descriptor to the identicon', async () => {
    const { user, client } = await session();
    expect((await upload(client, pngBytes(16, 16))).status).toBe(200);

    expect((await client.del('/api/v1/me/avatar')).status).toBe(204);
    expect((await client.del('/api/v1/me/avatar')).status).toBe(204); // idempotent: nothing left to delete is not an error

    const row = await avatarRow(user.id);
    expect(row).toBeUndefined();

    const gone = await createClient(url).get(`/api/v1/profiles/${user.handle}/avatar`);
    expect(gone.status).toBe(404);
    expect(gone.json).toEqual({ message: 'No such profile.' });

    // The settings descriptor falls back to the identicon — same seed as ever.
    const settings = (await client.get('/api/v1/me/profile')).json as { avatar: { kind: string; seed: string } };
    expect(settings.avatar.kind).toBe('identicon');
  });
});
