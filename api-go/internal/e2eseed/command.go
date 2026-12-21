// The `learn-api e2e-seed` CLI: the port of tools/src/e2e-seed.ts's main().
// Same messages and exit codes as `node tools/src/e2e-seed.ts`, one doctrine
// difference on purpose: like import_cmd.go, this command never reads .env —
// DATABASE_URL comes from the environment only (the Playwright webServer
// passes it explicitly, exactly as it does for E2E_API_CMD).
package e2eseed

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sxntixgo/learn/api-go/internal/db"
)

// defaultFixturesPath resolves relative to the working directory — the repo
// root for every real caller (Playwright's webServer runs with cwd=repoRoot,
// as do the npm scripts and testdata/compare_e2e_seed.sh).
const defaultFixturesPath = "e2e/fixtures.json"

// Command implements `learn-api e2e-seed [--fixtures <path>]`. Like the
// sibling subcommands it runs before any server state exists and exits with
// its own code. E2E_SEED_MANIFEST overrides where the manifest is written;
// tests use it so seeding a scratch database cannot clobber e2e/.fixtures.json.
func Command(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fixturesPath := defaultFixturesPath
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--fixtures":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") {
				fmt.Fprintln(stderr, "--fixtures requires a path")
				return 1
			}
			i++
			fixturesPath = args[i]
		case strings.HasPrefix(arg, "--fixtures="):
			fixturesPath = strings.TrimPrefix(arg, "--fixtures=")
		default:
			fmt.Fprintf(stderr, "unknown argument %q: e2e-seed takes [--fixtures <path>]\n", arg)
			return 1
		}
	}

	connectionString := getenv("DATABASE_URL")
	if connectionString == "" {
		fmt.Fprintln(stderr, "DATABASE_URL is not set")
		return 1
	}

	// The same guard as the TS original's main(): this deletes rows to stay
	// idempotent, which is fine for a disposable test database and never fine
	// for anything else. Checked before any connection is opened, so refusing
	// needs no reachable server — and cannot have touched one.
	database, err := databaseName(connectionString)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if !strings.Contains(strings.ToLower(database), "test") && getenv("E2E_SEED_ALLOW_NON_TEST_DB") == "" {
		fmt.Fprintf(stderr,
			"Refusing to run against database %s: learn-api e2e-seed deletes and re-creates fixture rows "+
				"and is meant for a test database only. Point DATABASE_URL at one whose name contains %q, or set "+
				"E2E_SEED_ALLOW_NON_TEST_DB=1 to override.",
			strconv.Quote(database), "test")
		fmt.Fprintln(stderr)
		return 1
	}

	fixtures, err := LoadFixtures(fixturesPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}

	pool := db.New(connectionString)
	if pool == nil { // db.New logs the parse failure; mirror its "surface later" doctrine by failing here instead
		fmt.Fprintln(stderr, "DATABASE_URL could not be parsed")
		return 1
	}
	defer pool.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	manifest, err := Seed(ctx, pool, *fixtures)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}

	// Relative to the working directory (the repo root, like every npm script
	// that runs a seeder); the TS original resolves from its own module file.
	outFile := getenv("E2E_SEED_MANIFEST")
	if outFile == "" {
		outFile = filepath.Join("e2e", ".fixtures.json")
	}
	data, err := marshalManifest(manifest)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := os.MkdirAll(filepath.Dir(outFile), 0o755); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := os.WriteFile(outFile, data, 0o644); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if abs, err := filepath.Abs(outFile); err == nil {
		outFile = abs
	}

	fmt.Fprintf(stdout, "Seeded e2e fixtures: course=%s lesson=%s invite=%s\n",
		manifest.CourseSlug, manifest.LessonSlug, manifest.Invite.Email)
	fmt.Fprintf(stdout, "Fixture manifest written to %s\n", outFile)
	return 0
}

// databaseName extracts the database from a connection string the way the TS
// original's parseConnectionString does (URL path, percent-decoded), so both
// seeders guard on exactly the same name.
func databaseName(connectionString string) (string, error) {
	u, err := url.Parse(connectionString)
	if err != nil {
		return "", fmt.Errorf("connection string could not be parsed: %w", err)
	}
	name := strings.TrimPrefix(u.Path, "/")
	if name == "" {
		return "", fmt.Errorf("connection string has no database in its path")
	}
	return name, nil
}

// marshalCompact is JSON.stringify for values destined for jsonb columns:
// no indentation and — unlike Go's default encoder — no HTML escaping of
// < > &, so the text Postgres stores matches the Node seeder's byte-for-byte.
func marshalCompact(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", fmt.Errorf("serializing fixture JSON: %w", err)
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// marshalManifest writes the manifest byte-identical to
// JSON.stringify(m, null, 2) + "\n" (the Node seeder's exact output; the
// compare script text-diffs the two files). SetIndent already matches the
// two-space indent and colon spacing; only HTML escaping is Go's own habit,
// off here. Encode appends the trailing newline stringify lacks.
func marshalManifest(m *Manifest) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return nil, fmt.Errorf("serializing fixture manifest: %w", err)
	}
	return buf.Bytes(), nil
}
