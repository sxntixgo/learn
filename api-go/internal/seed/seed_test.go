package seed

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/migrate"
)

// Port of the retired Node implementation The DB-backed cases drive Command itself —
// a test that would still pass if seed.go were deleted is not a test (the
// vitest file says so at length, about an earlier version of itself).

func runCommand(t *testing.T, dbURL string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr strings.Builder
	env := map[string]string{}
	if dbURL != "" {
		env["DATABASE_URL"] = dbURL
	}
	code := Command(args, func(k string) string { return env[k] }, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// scratchDatabase is a fresh database derived from TEST_DATABASE_URL (own
// name + suffix, dropped at test end): internal/migrate's tests drop schema
// public on learn_test and go test runs PACKAGES in parallel, so sharing the
// URL's own database would race exactly like the vitest suite's documented
// fileParallelism problem. Migrations are applied by the real runner.
func scratchDatabase(t *testing.T, suffix string) string {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skipf("TEST_DATABASE_URL is not set")
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		t.Fatalf("TEST_DATABASE_URL must be a postgres URL to derive the scratch database from: %q", base)
	}

	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("connecting to the test server: %v", err)
	}
	defer admin.Close(ctx)

	name := fmt.Sprintf("learn_seed_test_%s_%d", suffix, time.Now().UnixNano())
	if _, err := admin.Exec(ctx, `create database "`+name+`"`); err != nil {
		t.Fatalf("creating scratch database %s: %v", name, err)
	}
	t.Cleanup(func() {
		c, err := pgx.Connect(ctx, base)
		if err != nil {
			return
		}
		defer c.Close(ctx)
		_, _ = c.Exec(ctx, `drop database if exists "`+name+`" with (force)`)
	})

	u.Path = "/" + name
	dbURL := u.String()
	if _, err := migrate.Run(ctx, dbURL, nil); err != nil {
		t.Fatalf("applying migrations to %s: %v", name, err)
	}
	return dbURL
}

func queryLessonRow(t *testing.T, dbURL, slug string) map[string]string {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatalf("connecting to %s: %v", dbURL, err)
	}
	defer conn.Close(ctx)

	var lessonKey, kind, contentHash, courseSlug, moduleKey, blocks string
	err = conn.QueryRow(ctx,
		`select l.lesson_key, l.kind, l.blocks::text, l.content_hash,
		        c.slug as course_slug, m.key as module_key
		   from lessons l
		   join modules m on m.id = l.module_id
		   join courses c on c.id = l.course_id
		  where l.slug = $1`, slug).Scan(&lessonKey, &kind, &blocks, &contentHash, &courseSlug, &moduleKey)
	if err != nil {
		t.Fatalf("reading lesson %s: %v", slug, err)
	}
	return map[string]string{
		"lesson_key": lessonKey, "kind": kind, "content_hash": contentHash,
		"course_slug": courseSlug, "module_key": moduleKey, "blocks": blocks,
	}
}

func TestInsertsLessonAttachedToRealCourseAndModule(t *testing.T) {
	dbURL := scratchDatabase(t, "insert")
	dir := t.TempDir()
	file := filepath.Join(dir, "hello-world.md")
	md := strings.Join([]string{
		"# Hello World", "", "This is a prose block.", "",
		"```typescript", "const x = 42;", "```", "", "Another prose block.", "",
	}, "\n")
	if err := os.WriteFile(file, []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runCommand(t, dbURL, file)
	if code != 0 {
		t.Fatalf("seed exited %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "hello-world") || !strings.Contains(stdout, "Hello World") {
		t.Errorf("stdout = %q, want it to name the slug and title", stdout)
	}

	row := queryLessonRow(t, dbURL, "hello-world")
	if row["course_slug"] != "scratch" || row["module_key"] != "scratch" {
		t.Errorf("lesson hangs off course %q / module %q, want scratch/scratch", row["course_slug"], row["module_key"])
	}
	if row["kind"] != "lesson" {
		t.Errorf("kind = %q, want the schema default %q", row["kind"], "lesson")
	}
	if len(row["content_hash"]) != 64 {
		t.Errorf("content_hash %q is not a sha256 hex digest", row["content_hash"])
	}

	var blocks []map[string]any
	if err := json.Unmarshal([]byte(row["blocks"]), &blocks); err != nil {
		t.Fatalf("blocks is not a JSON array: %v (%s)", err, row["blocks"])
	}
	if len(blocks) != 3 {
		t.Fatalf("len(blocks) = %d, want 3: %v", len(blocks), blocks)
	}
	if blocks[0]["type"] != "prose" || blocks[2]["type"] != "prose" {
		t.Errorf("blocks[0]/[2] types = %v/%v, want prose/prose", blocks[0]["type"], blocks[2]["type"])
	}
	if blocks[1]["type"] != "code" || blocks[1]["lang"] != "typescript" {
		t.Errorf("blocks[1] = %v, want a typescript code block", blocks[1])
	}
}

func TestUpsertsRatherThanDuplicatingWhenTheSameSlugIsSeededTwice(t *testing.T) {
	dbURL := scratchDatabase(t, "upsert")
	dir := t.TempDir()

	first := filepath.Join(dir, "repeat.md")
	if err := os.WriteFile(first, []byte("# Version One\n\nContent one.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runCommand(t, dbURL, first, "--slug", "repeat-me"); code != 0 {
		t.Fatalf("first seed exited %d: %s", code, stderr)
	}

	beforeTitle, beforeUpdated := lessonVersion(t, dbURL)
	if beforeTitle != "Version One" {
		t.Fatalf("title after first seed = %q, want Version One", beforeTitle)
	}

	second := filepath.Join(dir, "repeat2.md")
	if err := os.WriteFile(second, []byte("# Version Two\n\nContent two.\n\n```js\nconsole.log('update');\n```\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runCommand(t, dbURL, second, "--slug", "repeat-me"); code != 0 {
		t.Fatalf("second seed exited %d: %s", code, stderr)
	}

	afterTitle, afterUpdated := lessonVersion(t, dbURL)
	if afterTitle != "Version Two" {
		t.Errorf("title after second seed = %q, want Version Two", afterTitle)
	}
	if afterUpdated.Before(beforeUpdated) {
		t.Errorf("updated_at went backwards: %v -> %v", beforeUpdated, afterUpdated)
	}

	row := queryLessonRow(t, dbURL, "repeat-me")
	var blocks []map[string]any
	if err := json.Unmarshal([]byte(row["blocks"]), &blocks); err != nil {
		t.Fatalf("blocks is not a JSON array: %v (%s)", err, row["blocks"])
	}
	if len(blocks) != 2 {
		t.Errorf("len(blocks) = %d after the update, want 2", len(blocks))
	}
}

func lessonVersion(t *testing.T, dbURL string) (string, time.Time) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatalf("connecting: %v", err)
	}
	defer conn.Close(ctx)

	var n int
	var title string
	var updatedAt time.Time
	err = conn.QueryRow(ctx, `select count(*)::int, min(title), max(updated_at) from lessons where slug = 'repeat-me'`).
		Scan(&n, &title, &updatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 { // updated, not duplicated
		t.Fatalf("lessons with slug repeat-me: %d rows, want exactly 1", n)
	}
	return title, updatedAt
}

func TestExitsNonZeroForAFileThatDoesNotExist(t *testing.T) {
	// No database needed — the refusal happens before DATABASE_URL is read.
	missing := filepath.Join(t.TempDir(), "nope-not-here.md")
	code, stdout, stderr := runCommand(t, "", missing)
	if code == 0 {
		t.Fatalf("seeding a missing file exited 0 (stdout %q), want non-zero", stdout)
	}
	if got, want := stderr, "File not found: "+missing+"\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}

func TestUsageWithoutArguments(t *testing.T) {
	code, _, stderr := runCommand(t, "")
	if code != 1 {
		t.Errorf("exit = %d, want 1", code)
	}
	if got, want := stderr, "Usage: npm run seed -- <path-to-markdown> [--slug my-slug]\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}

func TestDatabaseURLIsReadOnlyAfterTheFileParses(t *testing.T) {
	// Mirrors seed.ts's check order: a VALID file plus an unset DATABASE_URL
	// reports the missing variable; a MISSING file reports the file.
	file := filepath.Join(t.TempDir(), "fine.md")
	if err := os.WriteFile(file, []byte("# Fine\n\nBody.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runCommand(t, "", file); code != 1 || stderr != "DATABASE_URL is not set\n" {
		t.Errorf("unset DATABASE_URL on a valid file: exit/stderr = %d/%q, want 1/\"DATABASE_URL is not set\"", code, stderr)
	}
}

func TestDeriveSlugFromFilename(t *testing.T) {
	cases := []struct{ in, want string }{
		{"hello-world.md", "hello-world"},
		{"Repeat Two.md", "repeat-two"},
		{"Weird!! Name__v3.MD", "weird-name-v3"},
		{"--dashes--.md", "dashes"},
		{".md", ""}, // empty result: run() falls back to "untitled"
	}
	for _, tc := range cases {
		if got := deriveSlugFromFilename(tc.in); got != tc.want {
			t.Errorf("deriveSlugFromFilename(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
