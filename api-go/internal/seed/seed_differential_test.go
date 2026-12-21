package seed

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/migrate"
)

// Differential test: the same markdown files seeded through the Node CLI
// (tools/src/seed.ts) and through this Go port must leave their two fresh
// databases holding the same rows. It is the seed half of the claim that web/
// cannot tell which half wrote its content; internal/content's
// import_differential_test.go is the importer half.
//
// Excluded columns, following import_differential_test.go's precedent for this
// comparison: ids (generated per row), created_at/updated_at (wall-clock per
// run) and content_hash — excluded by the task's comparison spec; everything
// derived from the blocks themselves (the jsonb value included below) is
// canonicalized by Postgres on the way in and IS compared.

func seedDifferentialDatabase(t *testing.T, base string, admin *pgx.Conn, side string) string {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		t.Fatalf("TEST_DATABASE_URL must be a postgres URL to derive the scratch database from: %q", base)
	}

	ctx := context.Background()
	name := fmt.Sprintf("learn_seed_diff_%s_%d", side, time.Now().UnixNano())
	if _, err := admin.Exec(ctx, `create database "`+name+`"`); err != nil {
		t.Fatalf("creating scratch database %s: %v", name, err)
	}
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), base)
		if err != nil {
			return
		}
		defer c.Close(context.Background())
		_, _ = c.Exec(context.Background(), `drop database if exists "`+name+`" with (force)`)
	})

	u.Path = "/" + name
	dbURL := u.String()
	if _, err := migrate.Run(ctx, dbURL, nil); err != nil {
		t.Fatalf("applying migrations to %s: %v", name, err)
	}
	return dbURL
}

// runNodeSeeder runs the actual Node seed CLI — the same subprocess approach
// tools/src/seed.test.ts takes. cwd is the repository root because that is
// where `npm run seed` runs from; seed.ts's loadEnvFile does not override a
// DATABASE_URL already in the environment, so the one set here wins even if a
// .env exists.
func runNodeSeeder(t *testing.T, root, dbURL string, args ...string) {
	t.Helper()
	cmd := exec.Command("node", append([]string{"tools/src/seed.ts"}, args...)...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "DATABASE_URL="+dbURL)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node seed %v: %v\n%s", args, err, out)
	}
}

// rowsOf returns a deterministic, human-readable dump of everything the seed
// writes: identity and content columns only (no ids, timestamps or hashes).
func rowsOf(t *testing.T, dbURL string) []string {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatalf("connecting to %s: %v", dbURL, err)
	}
	defer conn.Close(ctx)

	rows, err := conn.Query(ctx, `
    select 'course|' || c.slug || '|' || c.title
      from courses c where c.slug = 'scratch'
    union all
    select 'module|' || c.slug || '|' || m.key || '|' || m.title
      from modules m join courses c on c.id = m.course_id
    union all
    select 'lesson|' || l.lesson_key || '|' || l.slug || '|' || l.title || '|' ||
           l.kind || '|' || l.source_path || '|' || (l.blocks)::text
      from lessons l
     order by 1`)
	if err != nil {
		t.Fatalf("dumping rows: %v", err)
	}
	defer rows.Close()

	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return lines
}

func TestSeedNodeAndGoProduceIdenticalRows(t *testing.T) {
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skipf("TEST_DATABASE_URL is not set")
	}
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "tools", "src", "seed.ts")); err != nil {
		t.Skipf("tools/src/seed.ts not found from %s: %v", root, err)
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skipf("node is not installed: %v", err)
	}

	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("connecting to the test server: %v", err)
	}
	defer admin.Close(ctx)

	nodeURL := seedDifferentialDatabase(t, base, admin, "node")
	goURL := seedDifferentialDatabase(t, base, admin, "go")

	dir := t.TempDir()
	hello := filepath.Join(dir, "hello-world.md")
	if err := os.WriteFile(hello, []byte(strings.Join([]string{
		"# Hello World", "", "This is a prose block.", "",
		"```typescript", "const x = 42;", "```", "", "Another prose block.", "",
	}, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	versioned := filepath.Join(dir, "repeat2.md")
	if err := os.WriteFile(versioned, []byte("# Version Two\n\nContent two.\n\n```js\nconsole.log('update');\n```\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Both sides see the SAME absolute paths (source_path is compared), the
	// same content, and one explicit --slug to cover that path too.
	runNodeSeeder(t, root, nodeURL, hello)
	runNodeSeeder(t, root, nodeURL, versioned, "--slug", "custom-slug")

	if code, _, stderr := runCommand(t, goURL, hello); code != 0 {
		t.Fatalf("go seed %s exited %d: %s", filepath.Base(hello), code, stderr)
	}
	if code, _, stderr := runCommand(t, goURL, versioned, "--slug", "custom-slug"); code != 0 {
		t.Fatalf("go seed %s exited %d: %s", filepath.Base(versioned), code, stderr)
	}

	nodeRows := rowsOf(t, nodeURL)
	goRows := rowsOf(t, goURL)
	if strings.Join(nodeRows, "\n") != strings.Join(goRows, "\n") {
		t.Errorf("Node and Go seeded different rows:\n--- node ---\n%s\n--- go ---\n%s",
			strings.Join(nodeRows, "\n"), strings.Join(goRows, "\n"))
	}
	if len(nodeRows) != 4 { // 1 course + 1 module + 2 lessons
		t.Errorf("seeded %d rows per side, want 4 — the comparison above would pass vacuously", len(nodeRows))
	}
}
