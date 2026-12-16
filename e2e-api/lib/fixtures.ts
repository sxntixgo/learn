import { hash } from '@node-rs/argon2';
import type { Pool } from 'pg';

import { createClient, type ApiClient, type ApiResponse } from './client.ts';
import { uniqueSuffix } from './server.ts';

// Test data is inserted with plain SQL and hashed with the SAME argon2 module
// the Node API uses — nothing imported from api/, and a Go-written API has to
// pass these same fixtures on its own terms.

export interface FixtureUser {
  id: string;
  email: string;
  handle: string;
  password: string;
}

const PASSWORD = 'contract-suite-pw-1';

/**
 * Create an account directly in the database (the API has no registration
 * endpoint — invites and bootstrap are the only doors, neither useful for
 * per-test data). Every test gets unique email/handle values.
 */
export async function createUser(
  db: Pool,
  options: {
    roles?: string[];
    password?: string;
    displayName?: string | null;
    /** Bind the account to a chosen address or handle instead of fresh ones. */
    email?: string;
    handle?: string;
  } = {},
): Promise<FixtureUser> {
  const suffix = uniqueSuffix();
  // Invite tests need an account AT A GIVEN ADDRESS (an invite is bound to one)
  // and occasionally WITH A GIVEN HANDLE (one test needs a known taken handle);
  // everything else wants fresh values and takes the defaults.
  const email = options.email ?? `contract-${suffix}@example.invalid`;
  const handle = options.handle ?? `c-${suffix}`.slice(0, 31);
  const password = options.password ?? PASSWORD;

  // Argon2id, default parameters: the API verifies with argon2's own verify,
  // which reads the cost from the hash string itself.
  const passwordHash = await hash(password);
  const inserted = await db.query(
    `insert into users (email, handle, password_hash, display_name)
     values ($1, $2, $3, $4)
     returning id`,
    [email, handle, passwordHash, options.displayName ?? null],
  );
  const id = inserted.rows[0].id as string;

  for (const role of options.roles ?? ['student']) {
    await db.query('insert into user_roles (user_id, role) values ($1, $2)', [id, role]);
  }
  return { id, email, handle, password };
}

/** POST /api/v1/auth/login with a fresh anonymous client unless one is given. */
export async function login(client: ApiClient, email: string, password: string): Promise<ApiResponse> {
  return client.post('/api/v1/auth/login', { email, password });
}

/** createUser + login, returning an authenticated client (throws on failure). */
export async function loggedInUser(
  db: Pool,
  baseUrl: string,
  options: { roles?: string[]; displayName?: string | null } = {},
): Promise<ApiClient> {
  const user = await createUser(db, options);
  const client = createClient(baseUrl);
  const res = await login(client, user.email, user.password);
  if (res.status !== 200) {
    throw new Error(`loggedInUser: login failed with ${res.status}: ${res.text}`);
  }
  return client;
}

/** Replace a user's roles wholesale (user_roles is the whole story). */
export async function setRoles(db: Pool, userId: string, roles: string[]): Promise<void> {
  await db.query('delete from user_roles where user_id = $1', [userId]);
  for (const role of roles) {
    await db.query('insert into user_roles (user_id, role) values ($1, $2)', [userId, role]);
  }
}

export interface FixtureCourseOptions {
  ownerId?: string;
  slug?: string;
  title?: string;
  subtitle?: string | null;
  description?: string | null;
  visibility?: 'open' | 'restricted' | 'hidden';
  /** Convenience for the open/hidden split: true → open, false → hidden. */
  published?: boolean;
  tags?: string[];
  lessons?: FixtureLessonOptions[];
}

export interface FixtureLessonOptions {
  slug: string;
  title?: string;
  kind?: 'lesson' | 'exercise' | 'quiz';
  /** Explicit position; defaults to a per-module counter starting at 1. */
  position?: number;
  estimateMinutes?: number | null;
  module?: { key: string; title?: string; position?: number };
  track?: { key: string; name?: string; hue?: 'blue' | 'teal' | 'ochre' | 'maroon' | 'slate'; blurb?: string };
  /** Block array stored verbatim (jsonb). Defaults to one prose block. */
  blocks?: unknown[];
  archived?: boolean;
}

export interface FixtureCourse {
  id: string;
  slug: string;
  lessons: { id: string; slug: string }[];
}

// A prose block with rendered html, because the search index (migration 0016)
// reads jsonb_path_query(blocks, '$[*] ? (@.type == "prose").html') — a block
// without `html` is invisible to GET /search. Shapes are written literally on
// purpose: the API serves blocks verbatim and must not be trusted via its own
// parser here.
const DEFAULT_LESSON_BLOCKS = (text: string): unknown[] => [
  { type: 'prose', markdown: text, html: `<p>${text}</p>` },
];

/**
 * Insert a course — with tracks/modules/lessons created on demand from the
 * lesson list — directly by SQL, mirroring tools/e2e-seed.ts. Module and track
 * positions default to their first-appearance order; module keys are unique
 * per course (as is enforced in the schema).
 */
export async function createCourse(db: Pool, options: FixtureCourseOptions = {}): Promise<FixtureCourse> {
  const suffix = uniqueSuffix();
  const slug = options.slug ?? `course-${suffix}`;
  const title = options.title ?? `Contract Course ${suffix}`;
  const visibility =
    options.visibility ?? (options.published === false ? 'hidden' : options.published === true ? 'open' : 'hidden');

  // The courses id sequence is shared with real rows and the api's own tests
  // reset it freely; nextval keeps every insert distinct regardless.
  const inserted = await db.query(
    `insert into courses (slug, title, subtitle, description, tags, owner_id, visibility)
     values ($1, $2, $3, $4, $5::text[], $6, $7)
     returning id`,
    [
      slug,
      title,
      options.subtitle ?? null,
      options.description ?? null,
      options.tags ?? [],
      options.ownerId ?? null,
      visibility,
    ],
  );
  const courseId = inserted.rows[0].id as string;

  const trackIds = new Map<string, string>();
  const moduleIds = new Map<string, string>();
  const lessons: { id: string; slug: string }[] = [];
  let lessonOrdinal = 0;

  for (const group of groupLessonsByModule(options.lessons ?? [])) {
    if (!moduleIds.has(group.moduleKey)) {
      const mod = await db.query(
        `insert into modules (course_id, key, title, position)
         values ($1, $2, $3, $4) returning id`,
        [
          courseId,
          group.moduleKey,
          group.title ?? titleCase(group.moduleKey),
          group.position ?? moduleIds.size + 1,
        ],
      );
      moduleIds.set(group.moduleKey, mod.rows[0].id as string);
    }
    const moduleId = moduleIds.get(group.moduleKey) as string;

    let positionInModule = 0;
    for (const lesson of group.lessons) {
      lessonOrdinal += 1;
      positionInModule += 1;

      let trackId: string | null = null;
      if (lesson.track) {
        if (!trackIds.has(lesson.track.key)) {
          const track = await db.query(
            `insert into tracks (course_id, key, name, hue, blurb, position)
             values ($1, $2, $3, $4, $5, $6) returning id`,
            [
              courseId,
              lesson.track.key,
              lesson.track.name ?? titleCase(lesson.track.key),
              lesson.track.hue ?? 'slate',
              lesson.track.blurb ?? null,
              trackIds.size + 1,
            ],
          );
          trackIds.set(lesson.track.key, track.rows[0].id as string);
        }
        trackId = trackIds.get(lesson.track.key) as string;
      }

      const row = await db.query(
        `insert into lessons (course_id, module_id, lesson_key, slug, title, kind,
                              track_id, estimate_minutes, position, source_path, content_hash, blocks, archived_at)
         values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::jsonb, $13)
         returning id`,
        [
          courseId,
          moduleId,
          `${group.moduleKey}/${lesson.slug}`,
          lesson.slug,
          lesson.title ?? titleCase(lesson.slug),
          lesson.kind ?? 'lesson',
          trackId,
          lesson.estimateMinutes ?? null,
          lesson.position ?? positionInModule,
          `fixtures/${slug}/${lesson.slug}.md`,
          `fixture-hash-${suffix}-${lessonOrdinal}`,
          JSON.stringify(lesson.blocks ?? DEFAULT_LESSON_BLOCKS(`Fixture prose for ${lesson.slug}.`)),
          lesson.archived ? new Date() : null,
        ],
      );
      lessons.push({ id: row.rows[0].id as string, slug: lesson.slug });
    }
  }

  return { id: courseId, slug, lessons };
}

function groupLessonsByModule(lessons: FixtureLessonOptions[]): { moduleKey: string; title?: string; position?: number; lessons: FixtureLessonOptions[] }[] {
  const groups: { moduleKey: string; title?: string; position?: number; lessons: FixtureLessonOptions[] }[] = [];
  for (const lesson of lessons) {
    const moduleKey = lesson.module?.key ?? 'main';
    let group = groups.find((g) => g.moduleKey === moduleKey);
    if (!group) {
      group = { moduleKey, title: lesson.module?.title, position: lesson.module?.position, lessons: [] };
      groups.push(group);
    }
    group.lessons.push(lesson);
  }
  return groups;
}

function titleCase(key: string): string {
  return key
    .split(/[-_]/)
    .map((word) => word.charAt(0).toUpperCase() + word.slice(1))
    .join(' ');
}

/** Upsert an enrolment row directly (statuses: active | invited | withdrawn). */
export async function enrolUser(db: Pool, userId: string, courseId: string, status = 'active'): Promise<void> {
  await db.query(
    `insert into enrollments (user_id, course_id, status)
     values ($1, $2, $3)
     on conflict (user_id, course_id) do update set status = excluded.status, updated_at = now()`,
    [userId, courseId, status],
  );
}

/** Record a learner's state on one lesson (`complete` is what every count reads). */
export async function setLessonProgress(
  db: Pool,
  userId: string,
  lessonId: string,
  options: { state?: 'complete' | 'in_progress'; completedAt?: Date } = {},
): Promise<void> {
  const state = options.state ?? 'complete';
  await db.query(
    `insert into lesson_progress (user_id, lesson_id, state, completed_at)
     values ($1, $2, $3, $4)
     on conflict (user_id, lesson_id) do update
        set state = excluded.state, completed_at = excluded.completed_at, updated_at = now()`,
    [userId, lessonId, state, state === 'complete' ? (options.completedAt ?? new Date()) : null],
  );
}

/**
 * Append one activity_events row. The table is append-only by trigger — a row
 * here outlives the test that wrote it (deleting a user is the one exception,
 * and only through the API's own `app.erasing_user` escape hatch), so every
 * event carries its own actor.
 */
export async function addActivity(
  db: Pool,
  userId: string,
  options: { type: ActivityType; occurredAt?: Date; courseId?: string | null; lessonId?: string | null },
): Promise<void> {
  await db.query(
    `insert into activity_events (user_id, type, occurred_at, course_id, lesson_id)
     values ($1, $2, coalesce($3::timestamptz, now()), $4, $5)`,
    [userId, options.type, options.occurredAt ?? null, options.courseId ?? null, options.lessonId ?? null],
  );
}

export type ActivityType =
  | 'lesson_completed'
  | 'exercise_submitted'
  | 'exercise_returned'
  | 'quiz_passed'
  | 'course_enrolled'
  | 'course_completed'
  | 'degree_earned'
  | 'badge_awarded';

/** A badge definition. `criteria` is stored verbatim; see listBadgeProgress's omission rule. */
export async function createBadge(
  db: Pool,
  options: { slug: string; title?: string; criteria?: unknown; source?: 'git' | 'admin'; courseId?: string | null },
): Promise<{ id: string; slug: string }> {
  const inserted = await db.query(
    `insert into badges (slug, title, criteria, source, course_id)
     values ($1, $2, $3::jsonb, $4, $5)
     returning id`,
    [options.slug, options.title ?? `Badge ${options.slug}`, JSON.stringify(options.criteria ?? null), options.source ?? 'admin', options.courseId ?? null],
  );
  return { id: inserted.rows[0].id as string, slug: options.slug };
}

export async function awardBadge(db: Pool, userId: string, badgeId: string): Promise<void> {
  await db.query('insert into user_badges (user_id, badge_id) values ($1, $2)', [userId, badgeId]);
}

/** A degree definition. electives_choose must not exceed the length of electives_from (schema CHECK). */
export async function createDegree(
  db: Pool,
  options: { slug: string; title?: string; requiredSlugs?: string[]; electivesChoose?: number; electivesFrom?: string[] },
): Promise<{ id: string; slug: string }> {
  const inserted = await db.query(
    `insert into degrees (slug, title, required_slugs, electives_choose, electives_from)
     values ($1, $2, $3::text[], $4, $5::text[])
     returning id`,
    [
      options.slug,
      options.title ?? `Degree ${options.slug}`,
      options.requiredSlugs ?? [],
      options.electivesChoose ?? 0,
      options.electivesFrom ?? [],
    ],
  );
  return { id: inserted.rows[0].id as string, slug: options.slug };
}

export async function awardDegree(db: Pool, userId: string, degreeId: string): Promise<void> {
  await db.query('insert into user_degrees (user_id, degree_id) values ($1, $2)', [userId, degreeId]);
}

/**
 * Drop badge/degree DEFINITIONS a test created. They are instance-global —
 * every learner's /me/badges lists every row — so leaving one behind would
 * change what an unrelated file in the same run sees.
 */
export async function removeBadges(db: Pool, slugs: string[]): Promise<void> {
  if (slugs.length === 0) return;
  await db.query(
    `delete from user_badges where badge_id in (select id from badges where slug = any($1::text[]))`,
    [slugs],
  );
  await db.query('delete from badges where slug = any($1::text[])', [slugs]);
}

export async function removeDegrees(db: Pool, slugs: string[]): Promise<void> {
  if (slugs.length === 0) return;
  await db.query(
    `delete from user_degrees where degree_id in (select id from degrees where slug = any($1::text[]))`,
    [slugs],
  );
  await db.query('delete from degrees where slug = any($1::text[])', [slugs]);
}
