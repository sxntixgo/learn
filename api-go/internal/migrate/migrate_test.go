package migrate

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// These tests share learn_test with the vitest suites; like those, they reset
// the public schema before use and leave it migrated afterwards (the state a
// plain `npm run migrate` would leave). The advisory lock keeps them honest
// against a concurrent Node migration.

func testDatabaseURL(t *testing.T) string {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skipf("TEST_DATABASE_URL is not set")
	}
	return url
}

// resetSchema mirrors e2e-api/lib/database.ts: drop and hand back an empty public.
func resetSchema(t *testing.T, url string) {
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
}

// wantVersions lists the embedded migrations — they are the source of truth
// now that api-go/internal/migrate/sql is the only copy — in runner order.
func wantVersions(t *testing.T) []string {
	t.Helper()
	entries, err := fs.ReadDir(Embedded(), ".")
	if err != nil {
		t.Fatalf("reading embedded sql: %v", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, strings.TrimSuffix(e.Name(), ".sql"))
		}
	}
	return names
}

func TestFreshDatabaseAppliesAllThenNothing(t *testing.T) {
	url := testDatabaseURL(t)
	want := wantVersions(t)
	ctx := context.Background()

	resetSchema(t, url)
	applied, err := Run(ctx, url, nil)
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	if len(applied) != len(want) {
		t.Fatalf("applied %d migration(s), want all %d: %v", len(applied), len(want), applied)
	}
	for i := range want {
		if applied[i] != want[i] {
			t.Errorf("applied[%d] = %q, want %q (sorted order)", i, applied[i], want[i])
		}
	}

	again, err := Run(ctx, url, nil)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if len(again) != 0 {
		t.Errorf("rerun applied %v, want nothing", again)
	}
}

// TestCommandOutputAndExitCodes pins the operator-visible contract of
// `learn-api migrate`: the Applied/No-migrations stdout lines and exit 0;
// unset DATABASE_URL is stderr + exit 1.
func TestCommandOutputAndExitCodes(t *testing.T) {
	var stdout, stderr bytes.Buffer

	if code := Command(nil, func(string) string { return "" }, &stdout, &stderr); code != 1 {
		t.Errorf("unset DATABASE_URL exited %d, want 1", code)
	}
	if got := strings.TrimSpace(stderr.String()); got != "DATABASE_URL is not set" {
		t.Errorf("stderr = %q, want %q", got, "DATABASE_URL is not set")
	}

	url := testDatabaseURL(t)
	want := wantVersions(t)
	env := map[string]string{"DATABASE_URL": url}
	getenv := func(k string) string { return env[k] }

	resetSchema(t, url)
	stdout.Reset()
	stderr.Reset()
	if code := Command(nil, getenv, &stdout, &stderr); code != 0 {
		t.Fatalf("migrate exited %d: %s", code, stderr.String())
	}
	first := stdout.String()
	if !strings.HasPrefix(first, "Applied "+strconv.Itoa(len(want))+" migration(s): ") || !strings.HasSuffix(first, want[len(want)-1]+"\n") {
		t.Errorf("first run printed %q, want the Applied line listing all %d versions", first, len(want))
	}

	stdout.Reset()
	if code := Command(nil, getenv, &stdout, &stderr); code != 0 {
		t.Fatalf("rerun exited %d: %s", code, stderr.String())
	}
	if stdout.String() != "No migrations to apply.\n" {
		t.Errorf("rerun printed %q, want exactly \"No migrations to apply.\\n\"", stdout.String())
	}
}
