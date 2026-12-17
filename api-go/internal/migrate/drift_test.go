package migrate

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// repoRoot walks up from this file's directory to the repository root. The
// drift test needs db/migrations, which lives outside the module — go:embed
// cannot reach it, which is exactly why internal/migrate/sql exists.
func repoRoot() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("runtime.Caller failed")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

// TestEmbeddedMatchesRepoMigrations is the anti-drift pin: sql/ is a committed
// copy of db/migrations kept in step by `go generate ./internal/migrate`, and
// the binary ships the embedded copy. If someone edits db/migrations without
// regenerating, this fails on every CI run until they do.
func TestEmbeddedMatchesRepoMigrations(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join(repoRoot(), "db", "migrations"))
	if err != nil {
		t.Fatalf("reading db/migrations: %v", err)
	}
	type migration struct{ name string }
	var want []migration
	for _, e := range entries {
		if !e.IsDir() && filepath.Ext(e.Name()) == ".sql" {
			want = append(want, migration{e.Name()})
		}
	}
	if len(want) == 0 {
		t.Fatal("no .sql files found in db/migrations — wrong directory?")
	}

	dir := Embedded()
	embedded, err := fs.ReadDir(dir, ".")
	if err != nil {
		t.Fatalf("reading embedded sql: %v", err)
	}
	var got []string
	for _, e := range embedded {
		if !e.IsDir() && filepath.Ext(e.Name()) == ".sql" {
			got = append(got, e.Name())
		}
	}

	names := make(map[string]bool, len(got))
	for _, n := range got {
		names[n] = true
	}
	for _, w := range want {
		if !names[w.name] {
			t.Errorf("embedded sql/ is missing %s; run `go generate ./internal/migrate`", w.name)
			continue
		}
		wantBytes, err := os.ReadFile(filepath.Join(repoRoot(), "db", "migrations", w.name))
		if err != nil {
			t.Fatalf("reading db/migrations/%s: %v", w.name, err)
		}
		gotBytes, err := fs.ReadFile(dir, w.name)
		if err != nil {
			t.Fatalf("reading embedded %s: %v", w.name, err)
		}
		if string(wantBytes) != string(gotBytes) {
			t.Errorf("%s differs from db/migrations/%s; run `go generate ./internal/migrate`", w.name, w.name)
		}
		delete(names, w.name)
	}
	for extra := range names {
		t.Errorf("embedded sql/ has %s, which db/migrations does not; run `go generate ./internal/migrate`", extra)
	}
}
