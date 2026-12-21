// Package restore is the Go port of the retired Node implementation: `learn-api restore`
// replays a pg_dump -Fc custom-format dump into a target database with
// pg_restore, refusing non-empty targets unless --force. The refusal message,
// usage line and exit codes mirror the Node CLI one-for-one.
package restore

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/pgconn"
)

// NotEmptyError is the NotEmptyError class of restore.ts — restoring onto
// live data is destructive and irreversible, and this refusal is the whole
// point of the module.
type NotEmptyError struct {
	Target string // the raw connection string; the message prints it redacted
}

func (e NotEmptyError) Error() string {
	return fmt.Sprintf(
		"Target database is not empty (%s). Restoring here would overwrite existing data. Pass --force to proceed anyway.",
		pgconn.Redact(e.Target),
	)
}

// IsDatabaseEmpty reports whether the public schema of connectionString has
// no tables yet. pg_restore recreates every table from the dump, so running
// it against a schema that already has tables — even empty ones — fails with
// "already exists" for each one unless the caller opted into overwriting.
func IsDatabaseEmpty(ctx context.Context, connectionString string) (bool, error) {
	conn, err := pgx.Connect(ctx, connectionString)
	if err != nil {
		return false, err
	}
	defer conn.Close(ctx)

	var n string
	err = conn.QueryRow(ctx,
		`select count(*)::text as n from information_schema.tables where table_schema = 'public'`,
	).Scan(&n)
	if err != nil {
		return false, err
	}
	return n == "0", nil
}

// Run restores dumpFile into target via pg_restore. It refuses a non-empty
// target unless force is set.
func Run(ctx context.Context, dumpFile, target string, force bool) error {
	if _, err := os.Stat(dumpFile); err != nil {
		return fmt.Errorf("Dump file not found: %s", dumpFile)
	}

	if !force {
		empty, err := IsDatabaseEmpty(ctx, target)
		if err != nil {
			return err
		}
		if !empty {
			return NotEmptyError{Target: target}
		}
	}

	parts, err := pgconn.Parse(target)
	if err != nil {
		return err
	}

	// --clean --if-exists: a no-op against the empty database the guard above
	// just confirmed, and exactly what a --force restore over existing objects
	// needs to succeed instead of failing on "already exists". --no-owner: the
	// role restoring is not guaranteed to be the role that ran pg_dump. The
	// password travels only via PGPASSWORD, never argv.
	cmd := exec.CommandContext(ctx, "pg_restore",
		"-h", parts.Host, "-p", parts.Port, "-U", parts.User, "-d", parts.Database,
		"--clean", "--if-exists", "--no-owner", "--exit-on-error", dumpFile)
	cmd.Env = append(os.Environ(), "PGPASSWORD="+parts.Password)
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("pg_restore failed: %s", msg)
	}
	return nil
}

// Command implements `learn-api restore <dump-file> --into <database-url> [--force]`.
func Command(args []string, _ func(string) string, stdout, stderr io.Writer) int {
	dumpFile := ""
	if len(args) > 0 {
		dumpFile = args[0]
	}
	var into string
	force := false
	for i := 1; i < len(args); i++ {
		switch {
		case args[i] == "--into" && i+1 < len(args):
			into = args[i+1]
			i++
		case args[i] == "--force":
			force = true
		}
	}

	if dumpFile == "" || strings.HasPrefix(dumpFile, "--") || into == "" {
		fmt.Fprintln(stderr, "Usage: npm run restore -- <dump-file> --into <database-url> [--force]")
		return 1
	}

	if err := Run(context.Background(), dumpFile, into, force); err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}

	fmt.Fprintf(stdout, "Restored %s into %s\n", dumpFile, pgconn.Redact(into))
	return 0
}
