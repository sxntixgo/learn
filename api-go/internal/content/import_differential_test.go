package content

// Differential tests: the same course directory imported through the Node CLI
// (tools/src/import.ts, running api/src/content/import.ts) and through this Go
// port must leave the database holding the same rows, byte-for-byte after a
// normalization pass — plus the same operator-visible summary lines. The whole
// point of the port is that web/ cannot tell which half wrote its content;
// these tests are where that claim lives.
//
// One column is deliberately excluded: lessons.content_hash. import.ts hashes
// JSON.stringify over JavaScript objects whose key order is insertion order,
// while jsonStringify here serializes Go maps with sorted keys (parse.go hands
// blocks through as map[string]any). The digests therefore cannot agree across
// the ports for any lesson containing a prose block — and do not need to: the
// hash only ever compares rows written by the same importer, which is exactly
// what the second run of each scenario proves (every row skips). Everything
// derived from the blocks themselves IS compared: jsonb normalizes key order
// on storage, so l.blocks::text puts both ports' lesson bodies in the same
// shape. Empirical divergence: a node-then-go update sequence reports updates,
// never skips — checked and documented rather than papered over.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sxntixgo/learn/api-go/internal/migrate"
)

func diffDatabaseURL(t *testing.T) string {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skipf("TEST_DATABASE_URL is not set")
	}

	// Its OWN database, derived from TEST_DATABASE_URL: this test drops and
	// recreates its schema twice per fixture, while internal/migrate's tests do
	// exactly the same to learn_test — and go test runs PACKAGES in parallel
	// (no vitest-style fileParallelism here). Two packages dropping `public`
	// under each other is a coin-flip of "already exists" / "no schema has been
	// selected", which is precisely how the shared-DB race is documented for
	// the TypeScript suite. Same server, own database: learn_test_importdiff,
	// created once and reused; only its public schema is ever touched. The URL
	// form survives so the node CLI gets a plain postgres:// string too.
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		t.Fatalf("TEST_DATABASE_URL must be a postgres URL to derive the scratch database from: %q", base)
	}
	name := strings.TrimPrefix(u.Path, "/")
	if name == "" {
		t.Fatalf("TEST_DATABASE_URL has no database name to derive the scratch database from")
	}
	scratch := name + "_importdiff"

	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("connecting to the test server: %v", err)
	}
	defer admin.Close(ctx)
	if _, err := admin.Exec(ctx, "create database "+pgx.Identifier{scratch}.Sanitize()); err != nil && !isDuplicateDatabase(err) {
		t.Fatalf("creating scratch database %s: %v", scratch, err)
	}

	u.Path = "/" + scratch
	return u.String()
}

func isDuplicateDatabase(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42P04"
}

func resetAndMigrate(t *testing.T, url string) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connecting to the test database: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "drop schema if exists public cascade"); err != nil {
		t.Fatalf("dropping schema public: %v", err)
	}
	if _, err := conn.Exec(ctx, "create schema public"); err != nil {
		t.Fatalf("creating schema public: %v", err)
	}
	if _, err := migrate.Run(ctx, url, nil); err != nil {
		t.Fatalf("applying migrations: %v", err)
	}
}

// runNodeImporter imports one directory through the Node CLI and returns its
// stdout. cwd is the repository root because that is where `npm run import`
// runs from — and, since this worktree has no .env of its own, it is also
// guaranteed not to have tools/src/import.ts's loadEnvFile replace the
// DATABASE_URL we pass (which must stay pointed at the scratch database).
func runNodeImporter(t *testing.T, root, url, dir string) string {
	t.Helper()
	cmd := exec.Command("node", "tools/src/import.ts", dir)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "DATABASE_URL="+url)
	out, err := cmd.Output()
	if err != nil {
		stderr := ""
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("node importer on %s: %v\n%s", filepath.Base(dir), err, stderr)
	}
	return strings.TrimSuffix(string(out), "\n")
}

// runGoImporter imports one directory through the Go port and returns the same
// summary block the `import` command would print for it.
func runGoImporter(t *testing.T, url, dir string) string {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connecting to the test database: %v", err)
	}
	defer conn.Close(ctx)
	result, err := ImportFromDir(ctx, conn, dir, ImportOptions{})
	if err != nil {
		t.Fatalf("Go importer on %s: %v", filepath.Base(dir), err)
	}
	return formatSummary(result.Slug, result.Counts)
}

// dumpState renders everything the importer derived into one comparable text.
// Every column arrives pre-cast to text (coalesced for NULL, ::text elsewhere)
// so this needs no type knowledge; identity columns are absent by design and
// uuid-derived references resolve back to their slug/key. Two exclusions carry
// a reason each: content_hash (see the header comment), and archived lesson
// slugs ending in `-archived-<8 hex>` — that suffix is the first half of the
// row's own uuid, which differs between two runs by construction, so it gets
// replaced with a stable marker (the prefix rename itself stays compared).
func dumpState(t *testing.T, url string) string {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connecting to the test database: %v", err)
	}
	defer conn.Close(ctx)

	tables := []struct{ name, query string }{
		{"courses", `
			select slug, title, coalesce(subtitle, '<null>'), coalesce(description, '<null>'),
			       array_to_string(tags, '|'), coalesce(imported_commit, '<null>'),
			       (repo_id is not null)::text
		  from courses order by slug`},
		{"tracks", `
			select c.slug, t.key, t.name, t.hue, coalesce(t.blurb, '<null>'), t.position::text
			  from tracks t join courses c on c.id = t.course_id
			 order by 1, 2`},
		{"modules", `
			select c.slug, m.key, m.title, m.position::text, (m.archived_at is not null)::text
			  from modules m join courses c on c.id = m.course_id
			 order by 1, 2`},
		{"lessons", `
			select c.slug, mo.key, l.lesson_key,
			       case when l.slug ~ '-archived-[0-9a-f]{8}$'
				            then regexp_replace(l.slug, '-[0-9a-f]{8}$', '-ARCHIVED_ID')
			            else l.slug end,
			       l.title, l.kind, coalesce(l.estimate_minutes::text, '<null>'),
			       l.position::text, l.source_path, coalesce(tr.key, '<null>'),
			       l.blocks::text, (l.archived_at is not null)::text
			  from lessons l
			  join modules mo on mo.id = l.module_id
			  join courses c on c.id = l.course_id
			  left join tracks tr on tr.id = l.track_id
			 order by 1, 2, 3`},
		{"degrees", `
			select slug, title, coalesce(description, '<null>'), array_to_string(required_slugs, '|'),
			       electives_choose::text, array_to_string(electives_from, '|')
			  from degrees order by slug`},
		{"badges", `
			select b.slug, b.title, coalesce(b.description, '<null>'), b.source,
			       coalesce(c.slug, '<null>'), b.criteria::text, (b.repo_id is not null)::text
			  from badges b left join courses c on c.id = b.course_id
			 order by 1`},
		// started_at orders the runs of one import sequence; ids and both
		// timestamps are per-run facts no comparison may depend on.
		{"import_runs", `
			select course_slug, status, coalesce(commit_sha, '<null>'),
			       (repo_id is not null)::text, coalesce((log -> 'counts')::text, '<null>'),
			       coalesce(log ->> 'error', '<null>')
			  from import_runs order by started_at`},
	}

	var b strings.Builder
	for _, table := range tables {
		fmt.Fprintf(&b, "== %s\n", table.name)
		rows, err := conn.Query(ctx, table.query)
		if err != nil {
			t.Fatalf("dumping %s: %v", table.name, err)
		}
		cols := len(rows.FieldDescriptions())
		for rows.Next() {
			vals := make([]string, cols)
			ptrs := make([]any, cols)
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				rows.Close()
				t.Fatalf("scanning %s: %v", table.name, err)
			}
			fmt.Fprintf(&b, "%s\n", strings.Join(vals, "\x1f"))
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			t.Fatalf("reading %s: %v", table.name, err)
		}
		rows.Close()
	}
	return b.String()
}

// checkStateEqual reports the first differing line of two dumps; a full dump
// diff in the failure output is what makes this test debuggable.
func checkStateEqual(t *testing.T, nodeDump, goDump string) {
	t.Helper()
	if nodeDump == goDump {
		return
	}
	nodeLines := strings.Split(nodeDump, "\n")
	goLines := strings.Split(goDump, "\n")
	for i := 0; i < len(nodeLines) && i < len(goLines); i++ {
		if nodeLines[i] != goLines[i] {
			t.Errorf("state diverges at line %d:\n  node: %s\n  go:   %s", i+1, nodeLines[i], goLines[i])
			return
		}
	}
	t.Errorf("state dumps differ in length (%d vs %d lines)", len(nodeLines), len(goLines))
}

// TestImportStateMatchesNodeImporter is the core differential claim: for each
// valid fixture, node-import-then-node-import leaves exactly what
// go-import-then-go-import leaves (fresh path and update path in one shot —
// the second run must skip everything on both sides, which the compared
// summary lines prove), and every derived row matches line for line.
func TestImportStateMatchesNodeImporter(t *testing.T) {
	url := diffDatabaseURL(t)
	root := repoRoot(t)

	for _, fixture := range []string{"valid-course", "quiz-course", "chart-figure-course"} {
		t.Run(fixture, func(t *testing.T) {
			dir := filepath.Join(root, "tools", "test-fixtures", fixture)

			resetAndMigrate(t, url)
			nodeFirst := runNodeImporter(t, root, url, dir)
			nodeSecond := runNodeImporter(t, root, url, dir)
			nodeDump := dumpState(t, url)

			resetAndMigrate(t, url)
			goFirst := runGoImporter(t, url, dir)
			goSecond := runGoImporter(t, url, dir)
			goDump := dumpState(t, url)

			checkStateEqual(t, nodeDump, goDump)
			if nodeFirst != goFirst {
				t.Errorf("fresh-import summaries differ:\nnode:\n%s\ngo:\n%s", nodeFirst, goFirst)
			}
			if nodeSecond != goSecond {
				t.Errorf("re-import summaries differ (a re-import must skip identically):\nnode:\n%s\ngo:\n%s", nodeSecond, goSecond)
			}
		})
	}
}

// TestArchivedLessonMatchesNodeImporter covers the archive-and-release path.
// The scenario mirrors import.ts's own rationale for releaseSlugsFromDeparting-
// Lessons: a lesson file MOVES (same module, new directory), so its durable
// identity changes while its derived slug does not. The departing row is then
// renamed `<slug>-archived-<id[:8]>` to free the slug and archived; the moved
// file takes the original slug as a fresh row. That suffix comes from each
// database's own row uuid, which is why dumpState normalizes it — asserting the
// marker appears at all keeps this test from passing vacuously if the fixture
// edit below ever stops taking effect. (A plain removal would only archive:
// nothing demanded the slug, so no rename would fire.)
func TestArchivedLessonMatchesNodeImporter(t *testing.T) {
	url := diffDatabaseURL(t)
	root := repoRoot(t)
	base := filepath.Join(root, "tools", "test-fixtures", "valid-course")

	// v1: a pristine copy of the fixture (imported by both ports as the prior
	// state). v2: the same tree with lesson-two moved out to modules/99-moved/.
	v1 := t.TempDir() + "/course"
	v2 := t.TempDir() + "/course"
	for _, dst := range []string{v1, v2} {
		if err := os.MkdirAll(dst, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.CopyFS(dst, os.DirFS(base)); err != nil {
			t.Fatalf("copying fixture: %v", err)
		}
	}
	movedBody, err := os.ReadFile(filepath.Join(v2, "modules", "01-intro", "lesson-two.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(v2, "modules", "99-moved"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v2, "modules", "99-moved", "lesson-two.md"), movedBody, 0o644); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(v2, "course.yaml")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	moved := strings.Replace(string(raw),
		"      - modules/01-intro/lesson-two.md\n",
		"      - modules/99-moved/lesson-two.md\n", 1)
	if moved == string(raw) {
		t.Fatalf("fixture edit did not take effect: %s still lists the old lesson-two path", manifestPath)
	}
	if err := os.WriteFile(manifestPath, []byte(moved), 0o644); err != nil {
		t.Fatal(err)
	}

	resetAndMigrate(t, url)
	runNodeImporter(t, root, url, v1)
	nodeArchive := runNodeImporter(t, root, url, v2)
	nodeDump := dumpState(t, url)

	resetAndMigrate(t, url)
	runGoImporter(t, url, v1)
	goArchive := runGoImporter(t, url, v2)
	goDump := dumpState(t, url)

	checkStateEqual(t, nodeDump, goDump)
	if !strings.Contains(nodeDump, "-ARCHIVED_ID") {
		t.Fatal("node dump contains no renamed archived lesson — the release path was not exercised")
	}
	if !strings.Contains(goDump, "-ARCHIVED_ID") {
		t.Error("go dump is missing the archived lesson rename that node produced")
	}
	if nodeArchive != goArchive {
		t.Errorf("archive summaries differ:\nnode:\n%s\ngo:\n%s", nodeArchive, goArchive)
	}
}

// TestImportCommandReportsWithNodeCLIvocabulary pins the operator-visible
// surface of `learn-api import` without needing a database: same words, same
// streams, same exit codes as tools/src/import.ts for every refusal it can
// reach offline.
func TestImportCommandReportsWithNodeCLIvocabulary(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		getenv     func(string) string
		wantExit   int
		wantStdout string
		wantStderr string
	}{
		{
			name:     "no arguments",
			args:     nil,
			getenv:   func(string) string { return "" },
			wantExit: 1,
			// One usage line only: the Node CLI's second line advertises its
			// --url clone mode, which this port does not have.
			wantStderr: "Usage: learn-api import [--commit <sha>] <dir> [<dir>...]\n",
		},
		{
			name:       "unknown flag",
			args:       []string{"--url", "https://example.invalid/repo.git", "some-dir"},
			getenv:     func(string) string { return "" },
			wantExit:   1,
			wantStderr: "Usage: learn-api import [--commit <sha>] <dir> [<dir>...]\n",
		},
		{
			name:       "--commit without a value",
			args:       []string{"--commit"},
			getenv:     func(string) string { return "" },
			wantExit:   1,
			wantStderr: "Usage: learn-api import [--commit <sha>] <dir> [<dir>...]\n",
		},
		{
			name:       "DATABASE_URL missing",
			args:       []string{"tools/test-fixtures/valid-course"},
			getenv:     func(string) string { return "" },
			wantExit:   1,
			wantStderr: "DATABASE_URL is not set\n",
		},
		{
			name:       "missing directory is reported before any connection",
			args:       []string{"no/such/course/dir"},
			getenv:     func(string) string { return "postgres://unreachable.invalid/db" }, // never contacted — a connect attempt would print a different message and fail the test's exact-match
			wantExit:   1,
			wantStderr: "Course directory not found: " + filepath.Join(cwdForTest(t), "no/such/course/dir") + "\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			code := Command(tc.args, tc.getenv, &stdout, &stderr)
			if code != tc.wantExit {
				t.Errorf("exit code %d, want %d", code, tc.wantExit)
			}
			if stdout.String() != tc.wantStdout {
				t.Errorf("stdout = %q, want %q", stdout.String(), tc.wantStdout)
			}
			got := stderr.String()
			want := tc.wantStderr
			if got != want {
				t.Errorf("stderr = %q, want %q", got, want)
			}
		})
	}
}

func cwdForTest(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
