// Package migrate applies internal/migrate/sql/*.sql: one advisory lock around
// the run, schema_migrations as the ledger, version = filename minus .sql,
// files applied in sorted order each inside its own transaction, and re-running
// after everything is applied is a no-op.
//
// The SQL ships INSIDE the binary (the distroless image has no repo tree to
// read); internal/migrate/sql is the single source of truth for migrations —
// add a NNNN_name.sql file there and it applies on the next run.
package migrate

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
)

// advisoryLockKey is the same fixed int8 the Node-era migrate script took. Any stable,
// app-specific constant works; it must MATCH theirs so a Node migration and a
// Go migration can never interleave on one database.
const advisoryLockKey = 727_284_913

//go:embed sql/*.sql
var sqlFS embed.FS

// Embedded returns the compiled-in migrations, rooted at the
// directory that holds NNNN_name.sql.
func Embedded() fs.FS {
	sub, err := fs.Sub(sqlFS, "sql")
	if err != nil {
		panic(fmt.Sprintf("embedded sql/ missing: %v", err)) // embed pattern is compile-checked
	}
	return sub
}

// Dir reads migrations from a directory on disk instead of the embedded copy.
func Dir(path string) fs.FS { return os.DirFS(path) }

// Run applies every migration in dir that schema_migrations has not recorded,
// each in its own transaction, and returns the versions it applied in the
// order it applied them. A nil dir means the embedded copy. Safe to run
// concurrently — including against Node's runner — behind the advisory lock.
func Run(ctx context.Context, connectionString string, dir fs.FS) ([]string, error) {
	if dir == nil {
		dir = Embedded()
	}

	conn, err := pgx.Connect(ctx, connectionString)
	if err != nil {
		return nil, err
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, fmt.Sprintf("SELECT pg_advisory_lock(%d)", advisoryLockKey)); err != nil {
		return nil, err
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), fmt.Sprintf("SELECT pg_advisory_unlock(%d)", advisoryLockKey))
	}()

	if _, err := conn.Exec(ctx, `
    CREATE TABLE IF NOT EXISTS schema_migrations (
      version     text PRIMARY KEY,
      applied_at  timestamptz NOT NULL DEFAULT now()
    )
  `); err != nil {
		return nil, err
	}

	// fs.ReadDir sorts by filename; the numeric prefixes make that the same
	// order migrate.ts's readdir().sort() produces.
	entries, err := fs.ReadDir(dir, ".")
	if err != nil {
		return nil, err
	}

	rows, err := conn.Query(ctx, "SELECT version FROM schema_migrations")
	if err != nil {
		return nil, err
	}
	alreadyApplied := map[string]bool{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return nil, err
		}
		alreadyApplied[v] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	var applied []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}
		version := strings.TrimSuffix(name, ".sql")
		if alreadyApplied[version] {
			continue
		}

		sqlBytes, err := fs.ReadFile(dir, name)
		if err != nil {
			return applied, fmt.Errorf("%s: %w", version, err)
		}

		tx, err := conn.Begin(ctx)
		if err != nil {
			return applied, err
		}
		if _, err := tx.Exec(ctx, string(sqlBytes)); err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			return applied, fmt.Errorf("%s: %w", version, err)
		}
		if _, err := tx.Exec(ctx, "INSERT INTO schema_migrations (version) VALUES ($1)", version); err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			return applied, fmt.Errorf("%s: %w", version, err)
		}
		if err := tx.Commit(ctx); err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			return applied, fmt.Errorf("%s: %w", version, err)
		}
		applied = append(applied, version)
	}

	return applied, nil
}

// Command is the `learn-api migrate [-dir DIR]` CLI: same messages and exit
// codes as `node the Node-era migrate script`, which writes to process.stdout/stderr.
func Command(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("migrate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("dir", "", "apply migrations from DIR instead of the embedded copy")
	if err := flags.Parse(args); err != nil {
		return 1 // ContinueOnError has already written the complaint and usage to stderr
	}

	connectionString := getenv("DATABASE_URL")
	if connectionString == "" {
		fmt.Fprintln(stderr, "DATABASE_URL is not set")
		return 1
	}

	var migrations fs.FS
	if *dir != "" {
		migrations = Dir(*dir)
	}
	applied, err := Run(context.Background(), connectionString, migrations)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if len(applied) == 0 {
		fmt.Fprintln(stdout, "No migrations to apply.")
		return 0
	}
	fmt.Fprintf(stdout, "Applied %d migration(s): %s\n", len(applied), strings.Join(applied, ", "))
	return 0
}
