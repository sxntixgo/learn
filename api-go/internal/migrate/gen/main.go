// Command gen copies db/migrations/*.sql into ../sql so the migrate package
// can embed them (go:embed cannot reach outside its module). Run via
// `go generate ./internal/migrate`; paths resolve from THIS file's location,
// not the working directory, so it works however it is invoked. The committed
// copies are pinned by TestEmbeddedMatchesRepoMigrations.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

func main() {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		fmt.Fprintln(os.Stderr, "gen: runtime.Caller failed")
		os.Exit(1)
	}
	src := filepath.Join(filepath.Dir(thisFile), "..", "..", "..", "..", "db", "migrations")
	dst := filepath.Join(filepath.Dir(thisFile), "..", "sql")

	if err := run(src, dst); err != nil {
		fmt.Fprintf(os.Stderr, "gen: %v\n", err)
		os.Exit(1)
	}
}

func run(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return fmt.Errorf("reading %s: %w", src, err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}

	copied := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".sql" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), data, 0o644); err != nil {
			return err
		}
		copied[e.Name()] = true
	}

	// Stale copies of deleted migrations would embed into the binary and apply
	// to fresh databases: prune anything gen does not recognise. A stray file
	// named like a migration is refused instead — deleting someone's work by
	// surprise is worse than a loud failure here.
	existing, err := os.ReadDir(dst)
	if err != nil {
		return fmt.Errorf("reading %s: %w", dst, err)
	}
	for _, e := range existing {
		name := e.Name()
		if filepath.Ext(name) == ".sql" && !copied[name] {
			path := filepath.Join(dst, name)
			info, err := os.Lstat(path)
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("%s: not a regular file", path)
			}
			if err := os.Remove(path); err != nil {
				return err
			}
		}
	}

	fmt.Printf("copied %d migration(s) from %s\n", len(copied), src)
	return nil
}
