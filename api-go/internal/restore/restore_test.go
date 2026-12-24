package restore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	pgxpgconn "github.com/jackc/pgx/v5/pgconn"

	"github.com/sxntixgo/learn/api-go/internal/backup"
	"github.com/sxntixgo/learn/api-go/internal/migrate"
	"github.com/sxntixgo/learn/api-go/internal/pgconn"
)

// Port of the retired Node implementation The fixture (three scratch databases, a
// migrated + populated source) is built once in TestMain, mirroring the
// vitest beforeAll/afterAll; every test skips when TEST_DATABASE_URL is unset.

type fixture struct {
	adminURL       string
	srcURL         string
	dstURL         string
	dstNonEmptyURL string
	runID          string
	password       string // the raw TEST_DATABASE_URL password, for leak checks

	studentID   string
	teacherID   string
	courseID    string
	lessonID    string
	avatarBytes []byte

	scratchDir string
}

var (
	fix      *fixture
	dumpFile string // written by TestBacksUpThePopulatedDatabase, read after it
)

// encodeComponent is the Go equivalent of what Node does with encodeURIComponent
// when rebuilding a URL from parsed parts; the one difference that matters in
// userinfo is space ('+' vs '%20').
func encodeComponent(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

// urlFor mirrors restore.test.ts's urlFor: same server/credentials as
// TEST_DATABASE_URL, pointed at a different database.
func urlFor(parts pgconn.Parts, database string) string {
	return fmt.Sprintf("postgres://%s:%s@%s:%s/%s",
		encodeComponent(parts.User), encodeComponent(parts.Password), parts.Host, parts.Port, database)
}

func TestMain(m *testing.M) {
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		// Tests skip individually; nothing to set up or tear down.
		os.Exit(m.Run())
		return
	}

	ctx := context.Background()
	code, err := runSuite(ctx, m, base)
	if err != nil {
		fmt.Fprintln(os.Stderr, "restore fixture: "+err.Error())
		os.Exit(1)
	}
	os.Exit(code)
}

func runSuite(ctx context.Context, m *testing.M, base string) (int, error) {
	parts, err := pgconn.Parse(base)
	if err != nil {
		return 0, err
	}
	adminURL := urlFor(parts, "postgres")

	fix = &fixture{
		adminURL: adminURL,
		runID:    fmt.Sprintf("%d_%d", time.Now().UnixMilli(), time.Now().Nanosecond()%1000000),
		password: parts.Password,
	}
	fix.srcURL = urlFor(parts, "learn_backup_test_src_"+fix.runID)
	fix.dstURL = urlFor(parts, "learn_backup_test_dst_"+fix.runID)
	fix.dstNonEmptyURL = urlFor(parts, "learn_backup_test_dstne_"+fix.runID)

	dbs := []string{dbOf(fix.srcURL), dbOf(fix.dstURL), dbOf(fix.dstNonEmptyURL)}
	for _, name := range dbs {
		if err := createDatabase(ctx, adminURL, name); err != nil {
			dropDatabases(ctx, adminURL, dbs)
			return 0, err
		}
	}
	defer dropDatabases(ctx, adminURL, dbs)

	if _, err := migrate.Run(ctx, fix.srcURL, nil); err != nil {
		return 0, fmt.Errorf("applying migrations to %s: %w", dbOf(fix.srcURL), err)
	}

	dir, err := os.MkdirTemp("", "learn-backup-")
	if err != nil {
		return 0, err
	}
	fix.scratchDir = dir
	defer os.RemoveAll(dir)

	if err := populate(ctx); err != nil {
		return 0, err
	}

	return m.Run(), nil
}

func TestBacksUpThePopulatedDatabase(t *testing.T) {
	skipWithoutFixture(t)

	result, err := backup.Run(context.Background(), fix.srcURL, backup.Options{OutDir: fix.scratchDir, Keep: 7})
	if err != nil {
		t.Fatalf("backup of %s: %v", dbOf(fix.srcURL), err)
	}
	if _, err := os.Stat(result.File); err != nil {
		t.Fatalf("dump file missing: %v", err)
	}
	if result.Bytes <= 0 {
		t.Errorf("bytes = %d, want > 0", result.Bytes)
	}
	dumpFile = result.File
}

func TestRestoresIntoFreshEmptyDatabaseAndMatchesChecksums(t *testing.T) {
	skipWithoutFixture(t)

	empty, err := IsDatabaseEmpty(context.Background(), fix.dstURL)
	if err != nil {
		t.Fatal(err)
	}
	if !empty {
		t.Fatalf("%s is not empty before the restore", dbOf(fix.dstURL))
	}

	if err := Run(context.Background(), dumpFile, fix.dstURL, false); err != nil {
		t.Fatalf("restore into %s: %v", dbOf(fix.dstURL), err)
	}

	srcSnapshots := snapshotAll(t, fix.srcURL)
	dstSnapshots := snapshotAll(t, fix.dstURL)

	for _, name := range tableNames {
		want, got := srcSnapshots[name], dstSnapshots[name]
		if got.count <= 0 {
			t.Errorf("%s row count = %d, want > 0", name, got.count)
		}
		if got.count != want.count {
			t.Errorf("%s row count: dst %d != src %d", name, got.count, want.count)
		}
		if got.checksum != want.checksum {
			t.Errorf("%s content checksum: dst %s != src %s", name, got.checksum, want.checksum)
		}
	}
}

func TestAccountsForEveryTable(t *testing.T) {
	skipWithoutFixture(t)

	conn := mustConnect(t, fix.dstURL)
	defer conn.Close(context.Background())

	rows, err := conn.Query(context.Background(),
		`select tablename from pg_tables where schemaname = 'public' order by tablename`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	var unaccounted []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		if _, checked := tableColumns[name]; !checked && !notContentChecked[name] {
			unaccounted = append(unaccounted, name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(unaccounted) > 0 {
		t.Errorf("add these to tableColumns or to notContentChecked, with a reason: %v", unaccounted)
	}
}

func TestRoundTripsAvatarBytesExactly(t *testing.T) {
	skipWithoutFixture(t)

	conn := mustConnect(t, fix.dstURL)
	defer conn.Close(context.Background())

	var bytes []byte
	var sha string
	err := conn.QueryRow(context.Background(),
		"select bytes, sha256 from user_avatars where user_id = $1", fix.studentID).Scan(&bytes, &sha)
	if err != nil {
		t.Fatalf("reading the restored avatar: %v", err)
	}
	if string(bytes) != string(fix.avatarBytes) {
		t.Errorf("restored avatar bytes differ from the fixture's")
	}
	sum := sha256.Sum256(bytes)
	if hex.EncodeToString(sum[:]) != sha {
		t.Errorf("sha256 of restored bytes does not match the stored digest")
	}
}

func TestRebuildsGeneratedSearchVector(t *testing.T) {
	skipWithoutFixture(t)

	ctx := context.Background()
	conn := mustConnect(t, fix.dstURL)
	defer conn.Close(ctx)

	var found int
	err := conn.QueryRow(ctx,
		`select count(*)::int from lessons where search_vector @@ websearch_to_tsquery('english', $1)`,
		"Lesson One").Scan(&found)
	if err != nil {
		t.Fatal(err)
	}
	if found == 0 {
		t.Errorf("a search for \"Lesson One\" found nothing after the restore")
	}

	// The query has to be able to say no, or the assertion above is satisfied
	// by any predicate that happens to be true.
	err = conn.QueryRow(ctx,
		`select count(*)::int from lessons where search_vector @@ websearch_to_tsquery('english', $1)`,
		"xyzzyplughnotaword").Scan(&found)
	if err != nil {
		t.Fatal(err)
	}
	if found != 0 {
		t.Errorf("a search for a nonsense word matched %d lessons, want 0", found)
	}

	var indexes int
	err = conn.QueryRow(ctx,
		`select count(*)::int from pg_indexes where tablename = 'lessons' and indexdef ilike '%gin%search_vector%'`).Scan(&indexes)
	if err != nil {
		t.Fatal(err)
	}
	if indexes == 0 {
		t.Errorf("the GIN index on search_vector did not survive the restore")
	}
}

func TestPreservesActivityEventsAppendOnlyTrigger(t *testing.T) {
	skipWithoutFixture(t)

	ctx := context.Background()
	conn := mustConnect(t, fix.dstURL)
	defer conn.Close(ctx)

	var id string
	if err := conn.QueryRow(ctx, "select id from activity_events limit 1").Scan(&id); err != nil {
		t.Fatal(err)
	}

	if _, err := conn.Exec(ctx, `update activity_events set meta = '{}'::jsonb where id = $1`, id); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Errorf("update on activity_events: err = %v, want rejection mentioning \"append-only\"", err)
	}
	if _, err := conn.Exec(ctx, `delete from activity_events where id = $1`, id); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Errorf("delete on activity_events: err = %v, want rejection mentioning \"append-only\"", err)
	}
}

func TestPreservesUserRolesAdminExclusivityConstraint(t *testing.T) {
	skipWithoutFixture(t)

	ctx := context.Background()
	conn := mustConnect(t, fix.dstURL)
	defer conn.Close(ctx)

	// fix.studentID already holds 'student' in the restored database; granting
	// 'admin' alongside it must still be rejected by the exclusion constraint.
	_, err := conn.Exec(ctx, `insert into user_roles (user_id, role) values ($1, 'admin')`, fix.studentID)
	var pgErr *pgxpgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23P01" {
		t.Errorf("granting admin alongside student: err = %v, want SQLSTATE 23P01", err)
	}
}

func TestRefusesToRestoreOverNonEmptyWithoutForce(t *testing.T) {
	skipWithoutFixture(t)

	ctx := context.Background()
	if _, err := migrate.Run(ctx, fix.dstNonEmptyURL, nil); err != nil {
		t.Fatalf("applying migrations to %s: %v", dbOf(fix.dstNonEmptyURL), err)
	}

	empty, err := IsDatabaseEmpty(ctx, fix.dstNonEmptyURL)
	if err != nil {
		t.Fatal(err)
	}
	if empty {
		t.Fatalf("%s should not be empty after migrations", dbOf(fix.dstNonEmptyURL))
	}

	err = Run(ctx, dumpFile, fix.dstNonEmptyURL, false)
	var ne NotEmptyError
	if !errors.As(err, &ne) {
		t.Fatalf("restore without --force over a non-empty database: err = %v, want NotEmptyError", err)
	}
	// The refusal message prints the target REDACTED — guard the wiring (the
	// redaction itself is covered by pgconn's tests).
	if fix.password != "" && strings.Contains(err.Error(), fix.password) {
		t.Errorf("NotEmptyError leaks a raw password: %s", err)
	}

	conn := mustConnect(t, fix.dstNonEmptyURL)
	defer conn.Close(ctx)
	var n string
	if err := conn.QueryRow(ctx, "select count(*)::text as n from courses").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != "0" { // migrated schema only — the refused restore wrote nothing
		t.Errorf("refused restore wrote %s courses, want 0", n)
	}
}

func TestRestoresOverNonEmptyWithForce(t *testing.T) {
	skipWithoutFixture(t)

	ctx := context.Background()
	if err := Run(ctx, dumpFile, fix.dstNonEmptyURL, true); err != nil {
		t.Fatalf("restore with --force: %v", err)
	}

	conn := mustConnect(t, fix.dstNonEmptyURL)
	defer conn.Close(ctx)
	snap := tableSnapshot(t, conn, "courses", tableColumns["courses"])
	if snap.count <= 0 {
		t.Errorf("courses row count after --force restore = %d, want > 0", snap.count)
	}
}

func TestCommandUsageErrors(t *testing.T) {
	// No database needed: usage is refused before anything connects.
	cases := [][]string{
		{},                        // no dump file at all
		{"--into", "postgres://"}, // dump-file slot occupied by a flag
		{"some.dump"},             // no --into
	}
	for _, args := range cases {
		var stdout, stderr strings.Builder
		code := Command(args, func(string) string { return "" }, &stdout, &stderr)
		if code != 1 {
			t.Errorf("Command(%v) exit = %d, want 1", args, code)
		}
		if got, want := stderr.String(), "Usage: npm run restore -- <dump-file> --into <database-url> [--force]\n"; got != want {
			t.Errorf("Command(%v) stderr = %q, want %q", args, got, want)
		}
	}
}

// --- fixture plumbing (ports of the vitest beforeAll helpers) ---------------

func skipWithoutFixture(t *testing.T) {
	t.Helper()
	if fix == nil {
		t.Skipf("TEST_DATABASE_URL is not set")
	}
}

func mustConnect(t *testing.T, url string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatalf("connecting to %s: %v", dbOf(url), err)
	}
	return conn
}

func createDatabase(ctx context.Context, adminURL, name string) error {
	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		return fmt.Errorf("connecting as admin: %w", err)
	}
	defer admin.Close(ctx)
	_, err = admin.Exec(ctx, `create database "`+name+`"`)
	return err
}

func dropDatabases(ctx context.Context, adminURL string, names []string) {
	for _, name := range names {
		admin, err := pgx.Connect(ctx, adminURL)
		if err != nil {
			continue
		}
		// `with (force)` disconnects any lingering sessions rather than
		// hanging or erroring on drop.
		_, _ = admin.Exec(ctx, `drop database if exists "`+name+`" with (force)`)
		admin.Close(ctx)
	}
}

func dbOf(url string) string {
	i := strings.LastIndex(url, "/")
	if i < 0 {
		return url
	}
	return url[i+1:]
}

// populate fills the source database with representative data across the
// tables that matter for a restore: users, courses, modules, lessons,
// lesson_progress, activity_events, enrollments, user_roles, user_avatars.
func populate(ctx context.Context) error {
	conn, err := pgx.Connect(ctx, fix.srcURL)
	if err != nil {
		return fmt.Errorf("connecting to src: %w", err)
	}
	defer conn.Close(ctx)

	const insertUser = `insert into users (email, handle, display_name, avatar_kind, timezone)
      values ($1, $2, $3, $4, $5) returning id`
	if err := conn.QueryRow(ctx, insertUser,
		"student@example.com", "student-one", "Student One", "identicon", "America/New_York").Scan(&fix.studentID); err != nil {
		return fmt.Errorf("inserting student: %w", err)
	}
	if err := conn.QueryRow(ctx, insertUser,
		"teacher@example.com", "teacher-one", "Teacher One", "identicon", "UTC").Scan(&fix.teacherID); err != nil {
		return fmt.Errorf("inserting teacher: %w", err)
	}

	if _, err := conn.Exec(ctx, `insert into user_roles (user_id, role) values ($1, 'student')`, fix.studentID); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `insert into user_roles (user_id, role) values ($1, 'teacher')`, fix.teacherID); err != nil {
		return err
	}

	err = conn.QueryRow(ctx, `insert into courses (slug, title, subtitle, description, tags, owner_id, visibility)
      values ($1, $2, $3, $4, $5, $6, $7) returning id`,
		"backup-test-course-"+fix.runID, "Backup Test Course",
		"A course used only to exercise backup/restore",
		`Description text with "quotes" and | pipes to stress the checksum.`,
		[]string{"alpha", "beta"}, fix.teacherID, "open").Scan(&fix.courseID)
	if err != nil {
		return fmt.Errorf("inserting course: %w", err)
	}

	var moduleID string
	err = conn.QueryRow(ctx, `insert into modules (course_id, key, title, position) values ($1, $2, $3, $4) returning id`,
		fix.courseID, "mod-1", "Module One", 0).Scan(&moduleID)
	if err != nil {
		return fmt.Errorf("inserting module: %w", err)
	}

	err = conn.QueryRow(ctx, `insert into lessons (course_id, module_id, lesson_key, slug, title, kind, source_path, content_hash, blocks)
      values ($1, $2, $3, $4, $5, $6, $7, $8, $9) returning id`,
		fix.courseID, moduleID, "lesson-1", "lesson-1", "Lesson One", "lesson",
		"lesson-1.md", "hash-1", `[{"type": "text", "text": "hello"}]`).Scan(&fix.lessonID)
	if err != nil {
		return fmt.Errorf("inserting lesson: %w", err)
	}

	if _, err := conn.Exec(ctx, `insert into lesson_progress (user_id, lesson_id, state, completed_at, last_position, seconds_spent)
      values ($1, $2, 'complete', now(), 'block-3', 120)`, fix.studentID, fix.lessonID); err != nil {
		return err
	}

	if _, err := conn.Exec(ctx, `insert into enrollments (user_id, course_id, status) values ($1, $2, 'active')`,
		fix.studentID, fix.courseID); err != nil {
		return err
	}

	if _, err := conn.Exec(ctx, `insert into activity_events (user_id, type, course_id, lesson_id, meta)
      values ($1, 'lesson_completed', $2, $3, $4)`,
		fix.studentID, fix.courseID, fix.lessonID, `{"seconds_spent": 120}`); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `insert into activity_events (user_id, type, course_id, meta) values ($1, 'course_enrolled', $2, $3)`,
		fix.studentID, fix.courseID, `{}`); err != nil {
		return err
	}

	// BYTEA. The only binary column in the schema and the one most likely to
	// survive a dump/restore in name but not in content. Deliberately contains
	// bytes that are neither valid UTF-8 nor printable.
	fix.avatarBytes = []byte{0x52, 0x49, 0x46, 0x46, 0x00, 0xff, 0xfe, 0x80, 0x00, 0x01, 0x7f, 0x00, 0x0a, 0x0d, 0x5c, 0x27}
	sum := sha256.Sum256(fix.avatarBytes)
	if _, err := conn.Exec(ctx, `insert into user_avatars (user_id, bytes, content_type, width, height, sha256)
      values ($1, $2, 'image/webp', 256, 256, $3)`,
		fix.studentID, fix.avatarBytes, hex.EncodeToString(sum[:])); err != nil {
		return err
	}

	return nil
}

// --- content checksums (ports of TABLE_COLUMNS / tableSnapshot) -------------

func epoch(column string) string { return fmt.Sprintf("extract(epoch from %s)", column) }

// tableColumns is the Go port of TABLE_COLUMNS: meaningful columns per table,
// each wrapped in coalesce(...::text,'∅') inside tableSnapshot so a NULL does
// not collapse the whole row to NULL.
var tableColumns = map[string][]string{
	"users":           {"id", "email", "handle", "display_name", "avatar_kind", "timezone", epoch("created_at")},
	"courses":         {"id", "slug", "title", "subtitle", "description", "tags", "owner_id", "visibility"},
	"modules":         {"id", "course_id", "key", "title", "position"},
	"lessons":         {"id", "course_id", "module_id", "lesson_key", "slug", "title", "kind", "source_path", "content_hash", "blocks"},
	"lesson_progress": {"user_id", "lesson_id", "state", epoch("completed_at"), "last_position", "seconds_spent"},
	"activity_events": {"id", "user_id", "type", "course_id", "lesson_id", "meta", epoch("occurred_at")},
	"enrollments":     {"id", "user_id", "course_id", "status", epoch("enrolled_at")},
	"user_roles":      {"user_id", "role", epoch("granted_at"), "granted_by"},
	// `bytes` is hashed as text via encode(...,'hex') rather than ::text,
	// because the default bytea output format is a session setting and a
	// checksum must not depend on one.
	"user_avatars": {"encode(bytes,'hex')", "content_type", "width", "height", "sha256"},
}

// tableNames fixes the iteration order of the snapshot comparison (Object.keys
// in the vitest original).
var tableNames = []string{
	"users", "courses", "modules", "lessons", "lesson_progress",
	"activity_events", "enrollments", "user_roles", "user_avatars",
}

// notContentChecked is NOT_CONTENT_CHECKED: tables the fixture does not
// populate, and therefore that this test does NOT content-check. It is a list,
// not an omission — adding a table to the schema forces a choice between it
// and tableColumns. Bookkeeping tables are listed first; the rest hold only
// types already exercised above (text, uuid, timestamptz, jsonb).
var notContentChecked = map[string]bool{
	"schema_migrations": true,
	"instance_state":    true,
	"sessions":          true,
	// One row at most; the fixture seeds none. The full pg_dump restore still
	// carries it (settings must survive a DR), but its only content is a
	// sealed blob whose bytes legitimately change on every save.
	"sso_settings":               true,
	"audit_events":               true,
	"invites":                    true,
	"audit_log":                  true,
	"content_repos":              true,
	"import_runs":                true,
	"tracks":                     true,
	"badges":                     true,
	"degrees":                    true,
	"user_badges":                true,
	"user_degrees":               true,
	"profile_section_visibility": true,
	"quiz_attempts":              true,
	"exercise_submissions":       true,
	"annotations":                true,
	"rubric_scores":              true,
}

type snapshot struct {
	count    int
	checksum string
}

func tableSnapshot(t *testing.T, conn *pgx.Conn, table string, columns []string) snapshot {
	t.Helper()
	parts := make([]string, len(columns))
	for i, c := range columns {
		parts[i] = fmt.Sprintf("coalesce((%s)::text, '∅')", c)
	}
	rowExpr := strings.Join(parts, " || '|' || ")

	var count int
	var checksum string
	err := conn.QueryRow(context.Background(),
		fmt.Sprintf(`select count(*)::int as count,
             coalesce(md5(string_agg(row_hash, '' order by row_hash)), '') as checksum
      from (select md5(%s) as row_hash from %s) t`, rowExpr, table)).Scan(&count, &checksum)
	if err != nil {
		t.Fatalf("snapshotting %s: %v", table, err)
	}
	return snapshot{count: count, checksum: checksum}
}

func snapshotAll(t *testing.T, url string) map[string]snapshot {
	t.Helper()
	conn := mustConnect(t, url)
	defer conn.Close(context.Background())

	result := map[string]snapshot{}
	for _, name := range tableNames {
		result[name] = tableSnapshot(t, conn, name, tableColumns[name])
	}
	return result
}
