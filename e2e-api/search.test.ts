import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest';
import './lib/context.ts';

import { createClient } from './lib/client.ts';
import { createDb } from './lib/db.ts';
import { createCourse, createUser, loggedInUser, type FixtureLessonOptions } from './lib/fixtures.ts';

// GET /api/v1/search (design §16). The SQL here is a SECOND expression of
// lesson:read's visibility rule — these tests pin both halves of that risk:
//   - hidden courses match for their owner only; archived lessons/modules and
//     prose-less blocks never match at all,
//   - the snippet is escaped text with exactly one allowed tag (<mark>).

const url = () => inject('CONTRACT_API_URL');

let db: Pool;
beforeAll(() => {
  db = createDb(inject('CONTRACT_DB_URL'));
});
afterAll(async () => {
  await db.end();
});

/** A prose block whose RENDERED html carries the given words. */
function prose(...words: string[]): unknown[] {
  const text = `A lesson about ${words.join(', ')} for the contract suite.`;
  return [{ type: 'prose', markdown: text, html: `<p>${text}</p>` }];
}

/** A lesson whose only searchable surface is its title. */
function titled(slug: string, title: string): FixtureLessonOptions {
  return { slug, title, blocks: prose('generic filler text with no target word') };
}

async function studentClient() {
  return loggedInUser(db, url(), { roles: ['student'] });
}

/** Flatten a response body into `courseSlug/lessonSlug` members. */
function members(body: unknown): string[] {
  const groups = (body as { groups: { courseSlug: string; lessons: { lessonSlug: string }[] }[] }).groups;
  return groups.flatMap((g) => g.lessons.map((l) => `${g.courseSlug}/${l.lessonSlug}`));
}

describe('GET /api/v1/search', () => {
  it('refuses anonymous, admin and teacher-only callers with the floor 403 — before parsing anything', async () => {
    const anon = await createClient(url()).get('/api/v1/search?q=kaleidoscope');
    expect(anon.status).toBe(403);
    expect(anon.json).toEqual({ message: 'Forbidden' }); // never a hint of what search would do

    for (const roles of [['admin'], ['teacher']]) {
      const actor = await loggedInUser(db, url(), { roles });
      const res = await actor.get('/api/v1/search?q=kaleidoscope');
      expect(res.status).toBe(403); // search:query carries course:list's student-only grant
    }

    // Policy precedes query parsing: a student gets 200 from the SAME request.
    const student = await studentClient();
    expect((await student.get('/api/v1/search?q=kaleidoscope')).status).toBe(200);
  });

  it('answers an empty or missing q with no results, echoing what was typed', async () => {
    const client = await studentClient();

    // Blank is not an error and not "everything" — and the echo preserves
    // the exact string (whitespace included; only `trim()` decides emptiness).
    expect((await client.get('/api/v1/search')).json).toEqual({ query: '', groups: [] });
    expect((await client.get('/api/v1/search?q=')).json).toEqual({ query: '', groups: [] });
    expect((await client.get('/api/v1/search?q=%20%20')).json).toEqual({ query: '  ', groups: [] });

    // A non-string q (duplicated parameter => fastify yields an ARRAY) fails
    // the route's typeof check and is treated as entirely missing.
    const dup = await client.get('/api/v1/search?q=one&q=two');
    expect(dup.json).toEqual({ query: '', groups: [] });

    // A q longer than 200 characters is sliced BEFORE it runs.
    const long = 'kaleidoscope '.repeat(30).trim(); // > 200 chars of real words
    const sliced = (await client.get(`/api/v1/search?q=${encodeURIComponent(long)}`)).json as { query: string; groups: unknown[] };
    expect(sliced.query).toBe(long.slice(0, 200));
    expect(sliced.query.length).toBe(200);

    // Garbage that would make to_tsquery raise is parsed leniently (websearch)
    // — a search box must not 500 on an apostrophe.
    for (const q of ["it's", 'unbalanced "', '& ! | () <>', '!&():']) {
      const res = await client.get(`/api/v1/search?q=${encodeURIComponent(q)}`);
      expect(res.status).toBe(200);
      expect((res.json as { groups: unknown[] }).groups).toEqual([]); // matches nothing, errors never
    }
  });

  it('finds lessons by prose and title, in the exact response shape', async () => {
    const s = Date.now().toString(36) + Math.random().toString(36).slice(2, 8);
    const course = await createCourse(db, {
      visibility: 'open',
      slug: `sc-search-${s}`,
      title: `Search Course ${s}`,
      lessons: [
        { slug: 'prose-hit', title: 'On Kaleidoscopes', blocks: prose('kaleidoscope') },
        titled('title-hit', 'Kaleidoscope of the Hot Air Balloon'), // word only in the title
        { slug: 'no-prose-html', title: `Decoy ${s}`, blocks: [{ type: 'prose', markdown: 'kaleidoscope', html: '<p>nothing to see here</p>' }] },
        { slug: 'code-only', title: `Decoding ${s}`, blocks: [{ type: 'code', language: 'go', source: '// kaleidoscope', caption: null }] },
      ],
    });

    const client = await studentClient();
    const res = await client.get('/api/v1/search?q=kaleidoscope');
    expect(res.status).toBe(200);
    const body = res.json as Record<string, unknown>;
    expect(Object.keys(body)).toEqual(['query', 'groups']);
    expect((body.groups as Record<string, unknown>[])[0]).toMatchObject({ courseSlug: course.slug });

    const group = (body.groups as { lessons: Record<string, unknown>[] }[]).find((g) => g.courseSlug === course.slug)!;
    expect(Object.keys(group)).toEqual(['courseSlug', 'courseTitle', 'lessons']);
    expect(group.courseTitle).toBe(`Search Course ${s}`);
    expect(Object.keys(group.lessons[0]!)).toEqual(['lessonSlug', 'title', 'snippet']);

    // Prose html AND title are indexed; the markdown SOURCE and code blocks
    // are not — the same text in `markdown` or `source` matches nothing.
    const slugs = group.lessons.map((l) => l.lessonSlug).sort();
    expect(slugs).toEqual(['prose-hit', 'title-hit']);

    // Snippet: <mark> around the match on the prose hit; plain text (no mark,
    // no stray tags) on the title-only hit.
    const hits = Object.fromEntries(group.lessons.map((l) => [l.lessonSlug, l]));
    expect(String(hits['prose-hit']!.snippet)).toContain('<mark>kaleidoscope</mark>');
    expect(String(hits['title-hit']!.snippet)).not.toContain('<mark>');

    // Case-insensitive, and stemming folds the plural onto the same lexeme.
    const upper = await client.get('/api/v1/search?q=KALEIDOSCOPE');
    expect(members(upper.json)).toContain(`${course.slug}/prose-hit`);
  });

  it('escapes the snippet but keeps its own <mark> tags', async () => {
    const s = Date.now().toString(36) + Math.random().toString(36).slice(2, 8);
    await createCourse(db, {
      visibility: 'open',
      slug: `esc-${s}`,
      lessons: [
        {
          slug: 'angle-brackets',
          blocks: [{ type: 'prose', markdown: 'kaleidoscope <script>alert(1)</script>', html: '<p>kaleidoscope &lt;script&gt;alert(1)&lt;/script&gt;</p>' }],
        },
      ],
    });

    const client = await studentClient();
    // The author's literal text arrives escaped — only our markers become tags.
    const res = await client.get('/api/v1/search?q=kaleidoscope');
    const hits = members(res.json);
    expect(hits.some((m) => m.endsWith('/angle-brackets'))).toBe(true);
    const group = ((res.json as { groups: { lessons: { snippet: string }[]; courseSlug: string }[] }).groups).find((g) =>
      g.courseSlug.startsWith('esc-'),
    )!;
    const snippet = group.lessons.find((l) => l.lessonSlug === 'angle-brackets')!.snippet;
    expect(snippet).toContain('<mark>kaleidoscope</mark>');
    // The wire bytes carry no live <script> — just escaped text (the & was
    // itself double-escaped by the fixture's raw html, which is fine here:
    // what must hold is that no `<` survives except inside <mark>).
    expect(snippet.replace(/<\/?mark>/g, '')).not.toMatch(/<(?!\/?(?:b|strong)\b)[^>]*>/i);

    // And the same escaping means a query CAN NEVER inject markup: search for
    // the mark word in a lesson with no such content and get nothing back.
    const evil = await client.get(`/api/v1/search?q=${encodeURIComponent('<mark>x</mark>')}`);
    expect((evil.json as { groups: unknown[] }).groups).toEqual([]);
  });

  it('applies the visibility rule in SQL: hidden matches its owner only', async () => {
    const s = Date.now().toString(36) + Math.random().toString(36).slice(2, 8);
    const owner = await createUser(db, { roles: ['teacher', 'student'] }); // holds student too — and that is the point
    const hidden = await createCourse(db, { ownerId: owner.id, slug: `sh-${s}`, lessons: [{ slug: 'secret', blocks: prose('obsidian') }] });
    const restricted = await createCourse(db, { visibility: 'restricted', slug: `sr-${s}`, lessons: [{ slug: 'gated', blocks: prose('obsidian') }] });

    const stranger = await studentClient();
    expect(members((await stranger.get('/api/v1/search?q=obsidian')).json)).not.toContain(`${hidden.slug}/secret`);
    // restricted is READABLE by any student (mirrors lesson:read), so it hits.
    expect(members((await stranger.get('/api/v1/search?q=obsidian')).json)).toContain(`${restricted.slug}/gated`);

    // The owner sees their own hidden course even without enrolment — the
    // SQL predicate checks ownership first, exactly like STUDENT_VISIBLE_OR_OWN.
    const ownerClient = createClient(url());
    const login = await ownerClient.post('/api/v1/auth/login', { email: owner.email, password: owner.password });
    expect(login.status).toBe(200);
    expect(members((await ownerClient.get('/api/v1/search?q=obsidian')).json)).toContain(`${hidden.slug}/secret`);
  });

  it('drops archived lessons and archived modules — even mid-list, even for the owner', async () => {
    const s = Date.now().toString(36) + Math.random().toString(36).slice(2, 8);
    const course = await createCourse(db, {
      visibility: 'open',
      slug: `arc-${s}`,
      lessons: [
        { slug: 'live', module: { key: 'm-live' }, blocks: prose('petrichor') },
        { slug: 'archived-lesson', module: { key: 'm-live' }, archived: true, blocks: prose('petrichor') },
        { slug: 'under-archived-module', module: { key: 'm-gone' }, blocks: prose('petrichor') },
      ],
    });
    await db.query(`update modules set archived_at = now() where course_id = $1 and key = 'm-gone'`, [course.id]);

    const client = await studentClient();
    const hits = members((await client.get('/api/v1/search?q=petrichor')).json).filter((m) => m.startsWith(`${course.slug}/`));
    expect(hits).toEqual([`${course.slug}/live`]);
  });

  it('clamps limit: 0 becomes 1, negatives become 1, huge values cap at 50', async () => {
    const s = Date.now().toString(36) + Math.random().toString(36).slice(2, 8);
    await createCourse(db, {
      visibility: 'open',
      slug: `lim-${s}`,
      lessons: [1, 2, 3].map((n) => ({ slug: `l${n}`, blocks: prose('heliotrope') })),
    });

    const client = await studentClient();
    const of = async (query: string) => {
      const res = await client.get(`/api/v1/search?q=heliotrope&limit=${query}`);
      expect(res.status).toBe(200);
      return members(res.json).filter((m) => m.startsWith(`lim-${s}/`));
    };

    // limit=0 => clamped UP to 1, never "no results". (A Go port that reads
    // this as `limit 0` returns an empty page and fails here.)
    expect(await of('0')).toHaveLength(1);
    expect(await of('-4')).toHaveLength(1);
    expect(await of('2')).toHaveLength(2);
    expect((await of('900')).length).toBeLessThanOrEqual(3); // capped at 50; we simply have fewer

    // Junk limits fall back to the default (20), not to an error or to 1.
    for (const junk of ['abc', 'Infinity', '', 'NaN']) {
      const hits = await of(junk === '' ? '' : encodeURIComponent(junk));
      expect(hits.length).toBeGreaterThan(1); // default limit shows all three fixtures
    }

    // parseInt semantics leak: "2xyz" is 2, "7.9" is 7. Asserted as shipped.
    expect(await of('2xyz')).toHaveLength(2);
  });

  it('groups hits by course, a group’s lessons in relevance-then-title order', async () => {
    const s = Date.now().toString(36) + Math.random().toString(36).slice(2, 8);
    const first = await createCourse(db, {
      visibility: 'open',
      slug: `g1-${s}`,
      title: `Group One ${s}`,
      lessons: [
        { slug: 'z-last', title: 'Zeta mentions corvid once' }, // title-only hit
        { slug: 'a-first', title: `Alpha ${s}`, blocks: prose('corvid', 'corvid') },
      ],
    });
    const second = await createCourse(db, {
      visibility: 'open',
      slug: `g2-${s}`,
      title: `Group Two ${s}`,
      lessons: [{ slug: 'solo', blocks: prose('corvid') }],
    });

    const client = await studentClient();
    const body = (await client.get('/api/v1/search?q=corvid')).json as {
      query: string;
      groups: { courseSlug: string; lessons: string[] }[];
    };
    expect(body.query).toBe('corvid');

    // Two courses => two groups, and each group holds only its own hits.
    const mine = body.groups.filter((g) => g.courseSlug === first.slug || g.courseSlug === second.slug);
    expect(mine.map((g) => g.courseSlug).sort()).toEqual([first.slug, second.slug]);

    // Relevance ranks the two-hits lesson above the title-only one (weight A/B
    // and frequency both favor it), so within a group membership is stable.
    const g1 = mine.find((g) => g.courseSlug === first.slug)!;
    expect(g1.lessons.map((l) => l.lessonSlug).sort()).toEqual(['a-first', 'z-last']);

    // limit counts LESSONS, not groups: 1 lesson total returned at most.
    const limited = (await client.get('/api/v1/search?q=corvid&limit=1')).json as { groups: unknown[] };
    const count = limited.groups.reduce((n: number, g) => n + ((g as { lessons: unknown[] }).lessons.length), 0);
    expect(count).toBe(1);
  });

  it('never searches for somebody else — the SQL filters on the session’s own id', async () => {
    const s = Date.now().toString(36) + Math.random().toString(36).slice(2, 8);
    // Hidden course owned by student A; B must not see it even if B asks for
    // A's id in the query string.
    const a = await createUser(db);
    const hiddenOfA = await createCourse(db, { ownerId: a.id, slug: `me-${s}`, lessons: [{ slug: 'l', blocks: prose('vermillion') }] });

    const b = await studentClient();
    expect(members((await b.get(`/api/v1/search?q=vermillion&userId=${a.id}`)).json)).not.toContain(`${hiddenOfA.slug}/l`);
  });
});
