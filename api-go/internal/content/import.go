package content

// Go port of the retired Node implementation — importing a loaded course directory
// into Postgres. The contract with the TypeScript side is row-level: rows,
// upsert/skip/archive rules, advisory lock, import_runs bookkeeping and error
// messages must match until web/ points at this API (the differential test in
// import_differential_test.go proves it against the Node importer).
//
// One deliberate difference is stated where it lives (hashLesson): Go maps
// serialize with sorted keys while JavaScript's JSON.stringify keeps insertion
// order, so a lesson's content_hash VALUE cannot be byte-identical across the
// two ports without changing how parse.go represents blocks. The hash is an
// intra-implementation change detector — every re-import by the same importer
// skips exactly when nothing changed either way — and the differential test
// compares everything else about each row, including the jsonb blocks whose
// stored form Postgres normalizes identically for both ports.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// ImportCounts mirrors EntityCounts in import.ts: per-entity outcome of one
// import. `archived` is always 0 for courses and tracks. The json tags are the
// keys serialized into import_runs.log; Postgres' jsonb normalizes key order,
// so a Go-serialized log and a Node-serialized log store identically.
type ImportCounts struct {
	Created  int `json:"created"`
	Updated  int `json:"updated"`
	Skipped  int `json:"skipped"`
	Archived int `json:"archived"`
}

// ImportEntityCounts mirrors import.ts's ImportCounts interface (the per-table
// bundle). Field order matches the TS key order: courses, tracks, modules,
// lessons, degrees, badges.
type ImportEntityCounts struct {
	Courses ImportCounts `json:"courses"`
	Tracks  ImportCounts `json:"tracks"`
	Modules ImportCounts `json:"modules"`
	Lessons ImportCounts `json:"lessons"`
	Degrees ImportCounts `json:"degrees"`
	Badges  ImportCounts `json:"badges"`
}

// ImportOptions mirrors import.ts's ImportOptions. Nil means null: a local
// directory import records neither a commit nor a content_repos row.
// By is who imports, nil for the command line, which may write any course.
type ImportOptions struct {
	Commit *string
	RepoID *string
	By     *policy.Actor
}

// ImportResult mirrors the resolved value of importCourse().
type ImportResult struct {
	ImportRunID string             `json:"importRunId"`
	CourseID    string             `json:"courseId"`
	Slug        string             `json:"slug"`
	Counts      ImportEntityCounts `json:"counts"`
}

// advisoryLockClass is import.ts's ADVISORY_LOCK_CLASS, byte-for-byte: a Node
// import and a Go import of the same course take the SAME advisory lock, so
// whichever pair of implementations races serializes on it.
const advisoryLockClass = 727_284_914

// ImportCourse imports an already-loaded course into the database, mirroring
// importCourse() in internal/content Parsing and writing stay
// separate exactly as there: LoadCourse touches no database, this touches no
// filesystem.
//
// The content writes run inside one transaction — a failure anywhere leaves
// the previously imported version completely intact. The import_runs row is
// opened BEFORE that transaction and closed after it (success or rollback), on
// the same connection: an audit row rolled back with the failure it records
// would be a record of successes only. A bookkeeping failure never masks the
// import failure; the run then honestly stays 'running'.
func ImportCourse(ctx context.Context, conn *pgx.Conn, course LoadedCourse, opts ImportOptions) (ImportResult, error) {
	importRunID, err := startImportRun(ctx, conn, course.Slug, opts)
	if err != nil {
		return ImportResult{}, err
	}

	type written struct {
		courseID string
		counts   ImportEntityCounts
	}
	res, err := withTransaction(ctx, conn, func(tx pgx.Tx) (written, error) {
		id, counts, err := writeCourse(ctx, tx, course, opts)
		return written{id, counts}, err
	})
	courseID, counts := res.courseID, res.counts
	if err != nil {
		// The rollback already happened inside withTransaction; record the run
		// as failed and re-raise the ORIGINAL error. If this UPDATE throws too,
		// the run stays 'running', which is the honest record of a process that
		// died mid-import (import.ts swallows this second error likewise).
		if ferr := finishImportRun(ctx, conn, importRunID, "failed", map[string]any{
			"error": map[string]any{"name": "Error", "message": err.Error()},
		}); ferr != nil {
			return ImportResult{}, err
		}
		return ImportResult{}, err
	}

	if ferr := finishImportRun(ctx, conn, importRunID, "success", map[string]any{"counts": counts}); ferr != nil {
		// import.ts lets a post-commit bookkeeping failure reject the promise;
		// the content is committed either way. Report it rather than pretend
		// the run never happened.
		return ImportResult{}, ferr
	}
	return ImportResult{ImportRunID: importRunID, CourseID: courseID, Slug: course.Slug, Counts: counts}, nil
}

// startImportRun opens the import_runs row OUTSIDE the course transaction
// (import.ts's full rationale: a first import that fails rolls its courses row
// back too, so the log keys on course_slug and must survive rollback).
func startImportRun(ctx context.Context, conn *pgx.Conn, slug string, opts ImportOptions) (string, error) {
	var id string
	err := conn.QueryRow(ctx,
		`insert into import_runs (repo_id, course_slug, commit_sha, status, started_by)
     values ($1, $2, $3, 'running', $4)
     returning id`,
		opts.RepoID, slug, opts.Commit, actorID(opts.By),
	).Scan(&id)
	return id, err
}

func actorID(by *policy.Actor) *string {
	if by == nil {
		return nil
	}
	return &by.ID
}

func finishImportRun(ctx context.Context, conn *pgx.Conn, id, status string, log any) error {
	_, err := conn.Exec(ctx,
		`update import_runs set status = $2, finished_at = now(), log = $3::jsonb where id = $1`,
		id, status, jsonStringify(log),
	)
	return err
}

// withTransaction is import.ts's withTransaction: BEGIN/COMMIT on this one
// connection, ROLLBACK (best effort — the server rolls back an abandoned
// transaction itself) and re-raise on any failure.
func withTransaction[T any](ctx context.Context, conn *pgx.Conn, fn func(tx pgx.Tx) (T, error)) (T, error) {
	var zero T
	tx, err := conn.Begin(ctx) // emits BEGIN on the connection, like client.query('begin')
	if err != nil {
		return zero, err
	}
	result, err := fn(tx)
	if err != nil {
		_ = tx.Rollback(ctx)
		return zero, err
	}
	if err := tx.Commit(ctx); err != nil {
		return zero, err
	}
	return result, nil
}

// ---------------------------------------------------------------------------
// Planning: everything derivable from the manifest, before any write
// ---------------------------------------------------------------------------

type plannedLesson struct {
	lessonKey       string
	slug            string
	title           string
	kind            string
	estimateMinutes *int
	trackKey        *string
	position        int
	sourcePath      string
	blocks          []map[string]any
	contentHash     string
}

type plannedModule struct {
	key      string
	title    string
	position int
	lessons  []plannedLesson
}

// lessonKeyFor is the durable identity of a lesson within its module: the
// course-relative path minus its extension, backslashes normalized (import.ts).
func lessonKeyFor(srcPath string) string {
	slash := strings.ReplaceAll(srcPath, `\`, `/`)
	return stripExtension(slash)
}

// stripExtension drops a trailing ".ext" from the LAST path segment only
// (JS /\.[^./]*$/ on the whole normalized path behaves identically because the
// regex cannot cross a '/'… except it can: [^./]* stops at slashes, so an
// extension match requires no slash after the dot — same result either way).
func stripExtension(s string) string {
	dot := strings.LastIndexByte(s, '.')
	if dot < 0 {
		return s
	}
	if strings.ContainsAny(s[dot:], "/") {
		return s
	}
	return s[:dot]
}

// slugify mirrors import.ts's slugify exactly.
func slugify(text string) string {
	lowered := strings.ToLower(text)
	var b strings.Builder
	prevDash := false
	for _, r := range lowered {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
			continue
		}
		if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-") // trailing runs; leading already suppressed by b.Len()==0 guard
}

// lessonSlugFor is the human-facing (course_id, slug) lookup key: module-key
// prefixed so filenames can repeat across a repo. A module-index file
// (readme/index/empty base) collapses to just the module key.
func lessonSlugFor(moduleKey, srcPath string) string {
	// import.ts splits on '/' WITHOUT normalizing backslashes here — only
	// lessonKeyFor converts them. Reproduced exactly.
	base := slugify(stripExtension(srcPath[strings.LastIndexByte(srcPath, '/')+1:]))
	if base == "" || base == "readme" || base == "index" {
		return slugify(moduleKey)
	}
	return slugify(moduleKey) + "-" + base
}

// hashLesson is import.ts's hashLesson over the same field list. The one
// intentional port difference: jsonStringify serializes Go maps with sorted
// keys, JSON.stringify keeps JavaScript insertion order, so this digest agrees
// byte-for-byte only within a given importer — never across the two ports for
// blocks whose key order differs (every prose block: {type, html}). What it
// detects is identical: "re-writing this row would change nothing".
func hashLesson(l plannedLesson) string {
	sum := sha256.Sum256([]byte(jsonStringify([]any{
		l.slug,
		l.title,
		l.kind,
		l.estimateMinutes,
		l.trackKey,
		l.position,
		l.sourcePath,
		l.blocks,
	})))
	return hex.EncodeToString(sum[:])
}

func planLesson(moduleKey string, lesson LoadedLesson, position int) plannedLesson {
	p := plannedLesson{
		lessonKey:       lessonKeyFor(lesson.SrcPath),
		slug:            lessonSlugFor(moduleKey, lesson.SrcPath),
		title:           lesson.Title,
		kind:            lesson.Kind,
		estimateMinutes: lesson.EstimateMinutes,
		trackKey:        lesson.Track,
		position:        position,
		sourcePath:      lesson.SrcPath,
		blocks:          lesson.Blocks,
	}
	p.contentHash = hashLesson(p)
	return p
}

// planCourse turns the loaded course into the exact rows to write and rejects
// a manifest that cannot be represented (duplicate module keys, a duplicated
// lesson identity, two lessons on one slug, blocks that do not validate) —
// error quality only; Postgres would have refused them all anyway.
func planCourse(course LoadedCourse) ([]plannedModule, error) {
	modules := []plannedModule{}
	seenModuleKeys := map[string]bool{}
	slugOwner := map[string]string{}

	for _, mod := range course.Modules {
		if seenModuleKeys[mod.ID] {
			return nil, fmt.Errorf("course.yaml: module %q is declared twice.", mod.ID)
		}
		seenModuleKeys[mod.ID] = true

		seenLessonKeys := map[string]bool{}
		var lessons []plannedLesson
		for i, lesson := range mod.Lessons {
			planned := planLesson(mod.ID, lesson, i)

			if seenLessonKeys[planned.lessonKey] {
				return nil, fmt.Errorf("%s: listed twice in module %q — a duplicate lesson identity.", lesson.SrcPath, mod.ID)
			}
			seenLessonKeys[planned.lessonKey] = true

			if owner, ok := slugOwner[planned.slug]; ok {
				return nil, fmt.Errorf(
					"%s: derives the same lesson slug %q as %s. Slugs must be unique within a course — rename one of the two files.",
					planned.sourcePath, planned.slug, owner)
			}
			slugOwner[planned.slug] = lesson.SrcPath

			// The validator walks untyped JSON shapes (validate_dir.go's
			// jsonNative), so hand it the blocks that way; planLesson keeps them
			// typed for the writer.
			if blocksResult := ValidateBlocks(jsonNative(planned.blocks)); !blocksResult.Valid {
				detail := make([]string, len(blocksResult.Errors))
				for i, e := range blocksResult.Errors {
					detail[i] = fmt.Sprintf("%s:%s: %s", lesson.SrcPath, e.Path, e.Message)
				}
				return nil, fmt.Errorf("invalid blocks, refusing to write:\n%s", strings.Join(detail, "\n"))
			}

			lessons = append(lessons, planned)
		}

		modules = append(modules, plannedModule{key: mod.ID, title: mod.Title, position: len(modules), lessons: lessons})
	}
	return modules, nil
}

// ---------------------------------------------------------------------------
// Writing (all of this runs inside the one transaction)
// ---------------------------------------------------------------------------

func writeCourse(ctx context.Context, tx pgx.Tx, course LoadedCourse, opts ImportOptions) (string, ImportEntityCounts, error) {
	planned, err := planCourse(course)
	if err != nil {
		return "", ImportEntityCounts{}, err
	}

	// Serialise concurrent imports of the SAME course (different courses do not
	// block each other). Held until the transaction ends. Same classid as the
	// TS side so a Node import and a Go import race on the same lock.
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock($1, hashtext($2))`, int32(advisoryLockClass), course.Slug); err != nil {
		return "", ImportEntityCounts{}, err
	}

	var counts ImportEntityCounts

	courseID, err := upsertCourse(ctx, tx, course, opts, &counts.Courses)
	if err != nil {
		return "", counts, err
	}
	trackIDs, trackOrder, err := upsertTracks(ctx, tx, courseID, entriesOf(course.Tracks), &counts.Tracks)
	if err != nil {
		return "", counts, err
	}

	existingLessons, err := loadExistingLessons(ctx, tx, courseID)
	if err != nil {
		return "", counts, err
	}

	// Modules first and all of them: lesson identity is (module_id, lesson_key),
	// so every module id must exist before any lesson can match its row.
	moduleIDs := map[string]string{}
	for _, mod := range planned {
		id, err := upsertModule(ctx, tx, courseID, mod, &counts.Modules)
		if err != nil {
			return "", counts, err
		}
		moduleIDs[mod.key] = id
	}

	// Which existing rows this import reuses is knowable before a single lesson
	// is written. Every other row must give up any slug the new content wants
	// BEFORE that content is written.
	var reusedLessonIDs []string
	for _, mod := range planned {
		moduleID := moduleIDs[mod.key]
		for _, lesson := range mod.lessons {
			if existing, ok := existingLessons[lessonIdentity(moduleID, lesson.lessonKey)]; ok {
				reusedLessonIDs = append(reusedLessonIDs, existing.id)
			}
		}
	}
	if err := releaseSlugsFromDepartingLessons(ctx, tx, courseID, planned, reusedLessonIDs); err != nil {
		return "", counts, err
	}

	var keptLessonIDs []string
	for _, mod := range planned {
		moduleID := moduleIDs[mod.key]
		for _, lesson := range mod.lessons {
			existing, hasExisting := existingLessons[lessonIdentity(moduleID, lesson.lessonKey)]
			id, err := upsertLesson(ctx, tx, courseID, moduleID, lesson, trackIDs, trackOrder,
				existing, hasExisting, &counts.Lessons)
			if err != nil {
				return "", counts, err
			}
			keptLessonIDs = append(keptLessonIDs, id)
		}
	}

	n, err := archiveMissingModules(ctx, tx, courseID, planned)
	if err != nil {
		return "", counts, err
	}
	counts.Modules.Archived = n
	n, err = archiveMissingLessons(ctx, tx, courseID, keptLessonIDs)
	if err != nil {
		return "", counts, err
	}
	counts.Lessons.Archived = n

	// Progression definitions last: a badge may scope itself to this course, so
	// the course row must exist first (design §9.3). Same transaction — a
	// refused badge rolls the whole course import back.
	if err := upsertDegrees(ctx, tx, entriesOf(course.Degrees), opts, &counts.Degrees); err != nil {
		return "", counts, err
	}
	if err := upsertBadges(ctx, tx, entriesOf(course.Badges), opts, &counts.Badges); err != nil {
		return "", counts, err
	}

	return courseID, counts, nil
}

func upsertCourse(
	ctx context.Context,
	tx pgx.Tx,
	course LoadedCourse,
	opts ImportOptions,
	counts *ImportCounts,
) (string, error) {
	repoID, commit := opts.RepoID, opts.Commit
	tags := manifestStrings(course.Tags) // course.tags ?? []
	subtitle := jsStringOpt(course.Subtitle)
	description := jsStringOpt(course.Description)

	var (
		id          string
		rowTitle    string
		rowSubtitle *string
		rowDesc     *string
		rowTags     []string
		rowCommit   *string
		rowRepoID   *string
		rowOwner    *string
	)
	err := tx.QueryRow(ctx,
		`select id, title, subtitle, description, tags, imported_commit, repo_id, owner_id from courses where slug = $1`,
		course.Slug,
	).Scan(&id, &rowTitle, &rowSubtitle, &rowDesc, &rowTags, &rowCommit, &rowRepoID, &rowOwner)
	if err == pgx.ErrNoRows {
		err := tx.QueryRow(ctx,
			`insert into courses (repo_id, slug, title, subtitle, description, tags, imported_commit, owner_id)
       values ($1, $2, $3, $4, $5, $6, $7, $8)
       returning id`,
			repoID, course.Slug, course.Title, subtitle, description, tags, commit, actorID(opts.By),
		).Scan(&id)
		if err != nil {
			return "", err
		}
		counts.Created++
		return id, nil
	}
	if err != nil {
		return "", err
	}

	if opts.By != nil && !policy.Can(*opts.By, "course:sync", policy.Resource{Course: &policy.Course{OwnerID: rowOwner}}) {
		return "", fmt.Errorf("course.yaml: there already is a course %q here, and it is not yours. Choose another slug.", course.Slug)
	}

	unchanged := rowTitle == course.Title &&
		strPtrEq(rowSubtitle, subtitle) &&
		strPtrEq(rowDesc, description) &&
		stringsEqual(rowTags, tags) &&
		strPtrEq(rowCommit, commit) &&
		strPtrEq(rowRepoID, repoID)

	if unchanged {
		counts.Skipped++
		return id, nil
	}

	_, err = tx.Exec(ctx,
		`update courses
      set repo_id = $2, title = $3, subtitle = $4, description = $5, tags = $6,
          imported_commit = $7, updated_at = now()
    where id = $1`,
		id, repoID, course.Title, subtitle, description, tags, commit,
	)
	if err != nil {
		return "", err
	}
	counts.Updated++
	return id, nil
}

// upsertTracks upserts the manifest's tracks on (course_id, key) and returns
// key → id plus the key order for error messages ("declared tracks: cx, cr" —
// JS Map iteration is insertion order: existing rows first, then inserts).
// Tracks absent from the manifest are deliberately left alone: tracks.id is a
// foreign-key target for user data (design §7), so deleting one would discard
// history to tidy derived state.
func upsertTracks(
	ctx context.Context,
	tx pgx.Tx,
	courseID string,
	tracks []any,
	counts *ImportCounts,
) (map[string]string, []string, error) {
	rows, err := tx.Query(ctx, `select id, key, name, hue, blurb, position from tracks where course_id = $1`, courseID)
	if err != nil {
		return nil, nil, err
	}
	type trackRow struct {
		id, key, name, hue string
		blurb              *string
		position           int
	}
	byKey := map[string]*trackRow{}
	order := []string{}
	for rows.Next() {
		var r trackRow
		if err := rows.Scan(&r.id, &r.key, &r.name, &r.hue, &r.blurb, &r.position); err != nil {
			rows.Close()
			return nil, nil, err
		}
		byKey[r.key] = &r
		order = append(order, r.key)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, err
	}
	rows.Close()

	ids := map[string]string{}
	for _, k := range order {
		ids[k] = byKey[k].id
	}

	for position, t := range tracks {
		track, _ := t.(map[string]any)
		key := asString(track["id"])
		name := asString(track["name"])
		hue := asString(track["hue"])
		blurb := jsStringOpt(track["blurb"])

		row, ok := byKey[key]
		if !ok {
			var id string
			err := tx.QueryRow(ctx,
				`insert into tracks (course_id, key, name, hue, blurb, position)
         values ($1, $2, $3, $4, $5, $6)
         returning id`,
				courseID, key, name, hue, blurb, position,
			).Scan(&id)
			if err != nil {
				return nil, nil, err
			}
			ids[key] = id
			order = append(order, key)
			counts.Created++
			continue
		}

		if row.name == name && row.hue == hue && strPtrEq(row.blurb, blurb) && row.position == position {
			counts.Skipped++
			continue
		}

		if _, err := tx.Exec(ctx,
			`update tracks set name = $2, hue = $3, blurb = $4, position = $5 where id = $1`,
			row.id, name, hue, blurb, position,
		); err != nil {
			return nil, nil, err
		}
		counts.Updated++
	}

	return ids, order, nil
}

// ---------------------------------------------------------------------------
// Progression definitions (design §9.2, §9.3)
// ---------------------------------------------------------------------------

// mayRewrite: a definition belongs to the repository that declared it, so
// nobody rewrites one of somebody else's through a repository of their own. One
// without a repository came from the command line; an admin may take it over.
func mayRewrite(opts ImportOptions, declaredBy *string) bool {
	if opts.By == nil || strPtrEq(declaredBy, opts.RepoID) {
		return true
	}
	return declaredBy == nil && opts.By.Role == policy.RoleAdmin
}

func takenBy(kind, slug string) error {
	return fmt.Errorf("course.yaml: there already is a %s %q here, from another repository. Rename it.", kind, slug)
}

// upsertDegrees upserts the manifest's degrees on their global slug. A degree
// names courses by SLUG, never by FK — a degree naming an unimported course is
// written exactly as declared (design §8: a cross-repo reference never fails
// an import). Disappeared degrees are left in place, not deleted.
func upsertDegrees(ctx context.Context, tx pgx.Tx, degrees []any, opts ImportOptions, counts *ImportCounts) error {
	repoID := opts.RepoID
	for _, d := range degrees {
		degree, _ := d.(map[string]any)
		slug := asString(degree["slug"])
		title := asString(degree["title"])
		description := jsStringOpt(degree["description"])

		requiredSlugs := []string{}
		if req, ok := degree["required"].([]any); ok {
			for _, s := range req {
				requiredSlugs = append(requiredSlugs, asString(s))
			}
		}
		electivesChoose := 0
		electivesFrom := []string{}
		if el, ok := degree["electives"].(map[string]any); ok {
			if choose, ok := toJSInt(el["choose"]); ok {
				electivesChoose = choose
			}
			if from, ok := el["from"].([]any); ok {
				for _, s := range from {
					electivesFrom = append(electivesFrom, asString(s))
				}
			}
		}

		var (
			id          string
			rowTitle    string
			rowDesc     *string
			rowRequired []string
			rowChoose   int
			rowFrom     []string
			rowRepoID   *string
		)
		err := tx.QueryRow(ctx,
			`select id, title, description, required_slugs, electives_choose, electives_from, repo_id
         from degrees where slug = $1`,
			slug,
		).Scan(&id, &rowTitle, &rowDesc, &rowRequired, &rowChoose, &rowFrom, &rowRepoID)
		if err == pgx.ErrNoRows {
			_, err := tx.Exec(ctx,
				`insert into degrees (slug, title, description, repo_id, required_slugs, electives_choose, electives_from)
         values ($1, $2, $3, $4, $5::text[], $6, $7::text[])`,
				slug, title, description, repoID, requiredSlugs, electivesChoose, electivesFrom,
			)
			if err != nil {
				return err
			}
			counts.Created++
			continue
		}
		if err != nil {
			return err
		}

		if !mayRewrite(opts, rowRepoID) {
			return takenBy("degree", slug)
		}

		unchanged := rowTitle == title &&
			strPtrEq(rowDesc, description) &&
			stringsEqual(rowRequired, requiredSlugs) &&
			rowChoose == electivesChoose &&
			stringsEqual(rowFrom, electivesFrom) &&
			strPtrEq(rowRepoID, repoID)

		if unchanged {
			counts.Skipped++
			continue
		}

		_, err = tx.Exec(ctx,
			`update degrees
      set title = $2, description = $3, repo_id = $4, required_slugs = $5::text[],
          electives_choose = $6, electives_from = $7::text[], updated_at = now()
    where id = $1`,
			id, title, description, repoID, requiredSlugs, electivesChoose, electivesFrom,
		)
		if err != nil {
			return err
		}
		counts.Updated++
	}
	return nil
}

// upsertBadges upserts the manifest's badges as GIT-sourced rows and REFUSES
// to overwrite an admin-created one (design §9.3): thrown, not skipped — a skip
// would leave repo, database and a successful-looking import disagreeing. The
// throw aborts the transaction and lands on the import_runs row.
func upsertBadges(ctx context.Context, tx pgx.Tx, badges []any, opts ImportOptions, counts *ImportCounts) error {
	repoID := opts.RepoID
	for _, b := range badges {
		badge, _ := b.(map[string]any)
		slug := asString(badge["slug"])

		// The same contract the admin CRUD writes against
		// (schemas/badge.schema.json); loadCourseManifest already validated the
		// whole manifest, so this only fires for a LoadedCourse assembled some
		// other way. A badge whose criteria no evaluator understands must not
		// reach the database.
		if result := ValidateBadge(jsonNative(badge)); !result.Valid {
			detail := make([]string, len(result.Errors))
			for i, e := range result.Errors {
				detail[i] = fmt.Sprintf("  badges/%s%s: %s", slug, e.Path, e.Message)
			}
			return fmt.Errorf("course.yaml: badge %q is not valid, refusing to write:\n%s", slug, strings.Join(detail, "\n"))
		}

		var (
			id          string
			source      string
			rowTitle    *string
			rowDesc     *string
			rowCourseID *string
			rowCriteria any
			rowRepoID   *string
		)
		err := tx.QueryRow(ctx,
			`select id, source, title, description, course_id, criteria, repo_id from badges where slug = $1`,
			slug,
		).Scan(&id, &source, &rowTitle, &rowDesc, &rowCourseID, &rowCriteria, &rowRepoID)

		if err == nil && source == "admin" {
			return fmt.Errorf(
				`course.yaml: badge %q already exists on this instance as an ADMIN-created badge, `+
					`and the importer will not overwrite one (design §9.3 — badge slugs are globally unique across `+
					`both sources). Rename the badge in the repo, or delete the admin badge first.`,
				slug)
		}

		// An unimported scope course is not an error here either (design §8):
		// the badge lands global until that course arrives.
		badgeCourse := jsStringOpt(badge["course"])
		courseLookup := (*string)(nil)
		if badgeCourse != nil {
			var found string
			err := tx.QueryRow(ctx, "select id from courses where slug = $1", *badgeCourse).Scan(&found)
			if err == nil {
				courseLookup = &found
			} else if err != pgx.ErrNoRows {
				return err
			}
		}

		description := jsStringOpt(badge["description"])
		title := asString(badge["title"])
		criteriaJSON := jsonStringify(badge["criteria"])

		if err == pgx.ErrNoRows {
			_, err := tx.Exec(ctx,
				`insert into badges (slug, title, description, source, repo_id, course_id, criteria)
         values ($1, $2, $3, 'git', $4, $5, $6::jsonb)`,
				slug, title, description, repoID, courseLookup, criteriaJSON,
			)
			if err != nil {
				return err
			}
			counts.Created++
			continue
		}
		if err != nil {
			return err
		}

		if !mayRewrite(opts, rowRepoID) {
			return takenBy("badge", slug)
		}

		unchanged := strPtrEq(rowTitle, &title) &&
			strPtrEq(rowDesc, description) &&
			strPtrEq(rowCourseID, courseLookup) &&
			strPtrEq(rowRepoID, repoID) &&
			jsonStringify(rowCriteria) == criteriaJSON

		if unchanged {
			counts.Skipped++
			continue
		}

		// A git badge is DERIVED state and is rewritten in place. Its awards are
		// not: user_badges rows reference the id, which never changes here.
		_, err = tx.Exec(ctx,
			`update badges
      set title = $2, description = $3, repo_id = $4, course_id = $5, criteria = $6::jsonb, updated_at = now()
    where id = $1`,
			id, title, description, repoID, courseLookup, criteriaJSON,
		)
		if err != nil {
			return err
		}
		counts.Updated++
	}
	return nil
}

func upsertModule(
	ctx context.Context,
	tx pgx.Tx,
	courseID string,
	mod plannedModule,
	counts *ImportCounts,
) (string, error) {
	var (
		id         string
		title      string
		position   int
		archivedAt *interface{}
	)
	err := tx.QueryRow(ctx, `select id, title, position, archived_at from modules where course_id = $1 and key = $2`,
		courseID, mod.key,
	).Scan(&id, &title, &position, &archivedAt)
	if err == pgx.ErrNoRows {
		err := tx.QueryRow(ctx,
			`insert into modules (course_id, key, title, position) values ($1, $2, $3, $4) returning id`,
			courseID, mod.key, mod.title, mod.position,
		).Scan(&id)
		if err != nil {
			return "", err
		}
		counts.Created++
		return id, nil
	}
	if err != nil {
		return "", err
	}

	if title == mod.title && position == mod.position && archivedAt == nil {
		counts.Skipped++
		return id, nil
	}

	// archived_at is cleared unconditionally: a module back in the manifest is
	// live again and keeps its id (and therefore its lessons).
	if _, err := tx.Exec(ctx, `update modules set title = $2, position = $3, archived_at = null where id = $1`,
		id, mod.title, mod.position,
	); err != nil {
		return "", err
	}
	counts.Updated++
	return id, nil
}

type existingLesson struct {
	id          string
	moduleID    string
	lessonKey   string
	slug        string
	sourcePath  string
	contentHash string
	trackID     *string
	archivedAt  any // non-nil when archived; compared for nil-ness only, as TS compares against null
}

// lessonIdentity is the map key for the natural lesson identity (module_id, lesson_key).
func lessonIdentity(moduleID, lessonKey string) string {
	return moduleID + "\n" + lessonKey
}

func loadExistingLessons(ctx context.Context, tx pgx.Tx, courseID string) (map[string]existingLesson, error) {
	rows, err := tx.Query(ctx,
		`select id, module_id, lesson_key, slug, source_path, content_hash, track_id, archived_at
     from lessons where course_id = $1`,
		courseID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[string]existingLesson{}
	for rows.Next() {
		var e existingLesson
		if err := rows.Scan(&e.id, &e.moduleID, &e.lessonKey, &e.slug, &e.sourcePath, &e.contentHash,
			&e.trackID, &e.archivedAt); err != nil {
			return nil, err
		}
		out[lessonIdentity(e.moduleID, e.lessonKey)] = e
	}
	return out, rows.Err()
}

// validateRubricTracks refuses a rubric criterion naming a track the course.yaml
// does not declare (the same class of error as a lesson's frontmatter track).
// KNOWN GAP ported verbatim: quiz questions' optional `track` is NOT checked.
func validateRubricTracks(sourcePath string, blocks []map[string]any, trackIDs map[string]string, trackOrder []string) error {
	for _, block := range blocks {
		if asString(block["type"]) != "rubric" {
			continue
		}
		criteria, _ := block["criteria"].([]any)
		for _, c := range criteria {
			criterion, _ := c.(map[string]any)
			track := jsStringOpt(criterion["track"])
			if track == nil {
				continue
			}
			if _, ok := trackIDs[*track]; !ok {
				return fmt.Errorf(
					"%s: rubric criterion %q names track %q which is not declared in course.yaml (declared tracks: %s).",
					sourcePath, asString(criterion["name"]), *track, joinTracks(trackOrder))
			}
		}
	}
	return nil
}

func upsertLesson(
	ctx context.Context,
	tx pgx.Tx,
	courseID, moduleID string,
	lesson plannedLesson,
	trackIDs map[string]string,
	trackOrder []string,
	existing existingLesson,
	hasExisting bool,
	counts *ImportCounts,
) (string, error) {
	// An unknown track is an error, never a silent null. Resolved here at the
	// point of use so the error names the file — the transaction makes failing
	// this late safe.
	var trackID *string
	if lesson.trackKey != nil {
		resolved, ok := trackIDs[*lesson.trackKey]
		if !ok {
			return "", fmt.Errorf(
				"%s: frontmatter track %q is not declared in course.yaml (declared tracks: %s).",
				lesson.sourcePath, *lesson.trackKey, joinTracks(trackOrder))
		}
		trackID = &resolved
	}

	if err := validateRubricTracks(lesson.sourcePath, lesson.blocks, trackIDs, trackOrder); err != nil {
		return "", err
	}

	blocksJSON := jsonStringify(lesson.blocks)

	if !hasExisting {
		var id string
		err := tx.QueryRow(ctx,
			`insert into lessons (course_id, module_id, track_id, lesson_key, slug, title, kind,
                              estimate_minutes, position, source_path, content_hash, blocks)
       values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::jsonb)
       returning id`,
			courseID, moduleID, trackID, lesson.lessonKey, lesson.slug, lesson.title, lesson.kind,
			lesson.estimateMinutes, lesson.position, lesson.sourcePath, lesson.contentHash, blocksJSON,
		).Scan(&id)
		if err != nil {
			return "", err
		}
		counts.Created++
		return id, nil
	}

	// The skip that makes a re-import cheap. track_id and archived_at are
	// compared as well as the hash: neither is derived from the lesson file, so
	// an un-archive or a re-pointed track must still write even when the content
	// is byte-identical. (content_hash itself is implementation-stable — see
	// hashLesson.)
	if existing.contentHash == lesson.contentHash && existing.archivedAt == nil && strPtrEq(existing.trackID, trackID) {
		counts.Skipped++
		return existing.id, nil
	}

	// UPDATE by id, never delete-and-reinsert: the row id is what every future
	// lesson_progress row points at.
	_, err := tx.Exec(ctx,
		`update lessons
      set module_id = $2, track_id = $3, slug = $4, title = $5, kind = $6, estimate_minutes = $7,
          position = $8, source_path = $9, content_hash = $10, blocks = $11::jsonb,
          archived_at = null, updated_at = now()
    where id = $1`,
		existing.id, moduleID, trackID, lesson.slug, lesson.title, lesson.kind, lesson.estimateMinutes,
		lesson.position, lesson.sourcePath, lesson.contentHash, blocksJSON,
	)
	if err != nil {
		return "", err
	}
	counts.Updated++
	return existing.id, nil
}

// releaseSlugsFromDepartingLessons frees a slug held by a lesson this import is
// leaving behind so the lesson that now wants it can have it: unique
// (course_id, slug) covers archived rows too, so moving a file would otherwise
// abort on a unique violation. Renaming is safe in a way deleting never is —
// the row, its id and everything pointing at it survive. The suffix comes from
// the row's own id, so re-running the import is idempotent.
func releaseSlugsFromDepartingLessons(ctx context.Context, tx pgx.Tx, courseID string, planned []plannedModule, keptLessonIDs []string) error {
	var wantedSlugs []string
	for _, m := range planned {
		for _, l := range m.lessons {
			wantedSlugs = append(wantedSlugs, l.slug)
		}
	}
	if len(wantedSlugs) == 0 {
		return nil
	}
	if keptLessonIDs == nil {
		keptLessonIDs = []string{}
	}

	rows, err := tx.Query(ctx,
		`select id, slug from lessons
      where course_id = $1 and slug = any($2::text[]) and id <> all($3::uuid[])`,
		courseID, wantedSlugs, keptLessonIDs,
	)
	if err != nil {
		return err
	}
	type row struct{ id, slug string }
	var rowsOut []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.slug); err != nil {
			rows.Close()
			return err
		}
		rowsOut = append(rowsOut, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	for _, r := range rowsOut {
		if _, err := tx.Exec(ctx, `update lessons set slug = $2, updated_at = now() where id = $1`,
			r.id, fmt.Sprintf("%s-archived-%.8s", r.slug, r.id),
		); err != nil {
			return err
		}
	}
	return nil
}

func archiveMissingModules(ctx context.Context, tx pgx.Tx, courseID string, planned []plannedModule) (int, error) {
	keys := make([]string, len(planned))
	for i, m := range planned {
		keys[i] = m.key
	}
	tag, err := tx.Exec(ctx,
		`update modules set archived_at = now()
      where course_id = $1 and archived_at is null and key <> all($2::text[])`,
		courseID, keys,
	)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// archiveMissingLessons archives every lesson of this course the manifest no
// longer lists — by elimination against just-written ids, so a lesson whose
// module vanished is caught too. This is an UPDATE: a deleted lesson takes
// every progress row, submission and annotation pointing at it with it, silently.
func archiveMissingLessons(ctx context.Context, tx pgx.Tx, courseID string, keptLessonIDs []string) (int, error) {
	if keptLessonIDs == nil {
		keptLessonIDs = []string{}
	}
	tag, err := tx.Exec(ctx,
		`update lessons set archived_at = now(), updated_at = now()
      where course_id = $1 and archived_at is null and id <> all($2::uuid[])`,
		courseID, keptLessonIDs,
	)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// ---------------------------------------------------------------------------
// Small value helpers shared by the writers above
// ---------------------------------------------------------------------------

// jsStringOpt mirrors `x ?? null` for a manifest string field: absent (nil) or
// empty-ish values pass through as whatever loadCourse kept; only nil becomes
// NULL. The manifest schema guarantees strings where it allows the key at all.
func jsStringOpt(v any) *string {
	if v == nil {
		return nil
	}
	s, ok := v.(string)
	if !ok {
		return nil
	}
	return &s
}

func strPtrEq(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// stringsEqual mirrors the JSON.stringify(row.x) === JSON.stringify(x) checks:
// element-wise equality of string arrays (both sides always are arrays after
// manifest validation / text[] readback; NULL columns read back empty here).
func stringsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// manifestStrings coerces a validated `tags:` value (absent → []).
func manifestStrings(v any) []string {
	out := []string{}
	arr, _ := v.([]any)
	for _, e := range arr {
		out = append(out, asString(e))
	}
	return out
}

// toJSInt converts a normalized (float64) JSON number to an int, reporting
// whether the value is usable as one — JS reads electives.choose with Number
// semantics; the schema has already constrained it to an integer >= 1.
func toJSInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	default:
		return 0, false
	}
}

// joinTracks renders the "declared tracks: cx, cr" / "(declared tracks: none)"
// tail of the two track errors in JS Map-iteration order.
func joinTracks(order []string) string {
	if len(order) == 0 {
		return "none"
	}
	return strings.Join(order, ", ")
}
