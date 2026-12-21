// Package seed is the Go port of the retired Node implementation: `learn-api seed` inserts
// (or updates, by slug) one ad hoc lesson from a markdown file into a
// disposable "scratch" course + module. Messages and exit codes mirror the
// Node CLI one-for-one; parsing goes through internal/content, the same port
// of internal/content that `import` uses.
package seed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/content"
)

// Phase 2's content schema (internal/migrate/sql/0002_content_schema.sql) makes
// lessons.course_id/module_id NOT NULL, upserted on (module_id, lesson_key)
// — there is no real manifest-driven course here, so seed creates/reuses one
// disposable "scratch" course + module to hang ad hoc dev/test lessons off
// of, rather than the real importer's per-repo courses.
const (
	scratchCourseSlug = "scratch"
	scratchModuleKey  = "scratch"
)

var (
	extRe      = regexp.MustCompile(`\.[^.]*$`)
	nonAlnumRe = regexp.MustCompile(`[^a-z0-9]+`)
	trimDashRe = regexp.MustCompile(`^-+|-+$`)
)

// deriveSlugFromFilename mirrors seed.ts's slug derivation: lowercase, strip
// the extension, non-alphanumerics collapse to single dashes, trim dashes.
func deriveSlugFromFilename(filename string) string {
	withoutExt := extRe.ReplaceAllString(filename, "")
	normalized := nonAlnumRe.ReplaceAllString(strings.ToLower(withoutExt), "-")
	return trimDashRe.ReplaceAllString(normalized, "")
}

// run is seed.ts's main() after argument parsing: parse, derive the slug,
// upsert scratch course/module/lesson. The order of checks replicates the
// Node CLI exactly — DATABASE_URL is read only AFTER the file parses.
func run(ctx context.Context, filePath, slug string, getenv func(string) string, stdout, stderr io.Writer) int {
	if _, err := os.Stat(filePath); err != nil {
		fmt.Fprintf(stderr, "File not found: %s\n", filePath)
		return 1
	}

	raw, err := os.ReadFile(filePath)
	if err != nil {
		fmt.Fprintf(stderr, "Failed to read file: %s %v\n", filePath, err)
		return 1
	}
	markdown := string(raw)

	parsed, err := content.ParseLesson(markdown)
	if err != nil {
		fmt.Fprintf(stderr, "Failed to parse lesson: %s\n", err)
		return 1
	}

	if slug == "" {
		slug = deriveSlugFromFilename(filepath.Base(filePath))
	}
	if slug == "" {
		slug = "untitled"
	}

	connectionString := getenv("DATABASE_URL")
	if connectionString == "" {
		fmt.Fprintln(stderr, "DATABASE_URL is not set")
		return 1
	}

	if err := insertLesson(ctx, connectionString, filePath, slug, markdown, parsed); err != nil {
		fmt.Fprintf(stderr, "Failed to insert/update lesson: %s\n", err)
		return 1
	}

	fmt.Fprintf(stdout, "%s | %s | %d block(s)\n", slug, parsed.Title, len(parsed.Blocks))
	return 0
}

// insertLesson replicates the three queries of seed.ts verbatim (no
// transaction there either): scratch course upsert, module upsert, lesson
// upsert on (module_id, lesson_key). pgx sends Go strings as raw text for
// uuid and jsonb parameters, exactly like node-postgres does.
func insertLesson(ctx context.Context, connectionString, filePath, slug, markdown string, parsed content.ParsedLesson) error {
	conn, err := pgx.Connect(ctx, connectionString)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)

	var courseId string
	err = conn.QueryRow(ctx, `
    INSERT INTO courses (slug, title)
    VALUES ($1, $2)
    ON CONFLICT (slug) DO UPDATE SET slug = EXCLUDED.slug
    RETURNING id
    `, scratchCourseSlug, "Scratch").Scan(&courseId)
	if err != nil {
		return err
	}

	var moduleId string
	err = conn.QueryRow(ctx, `
    INSERT INTO modules (course_id, key, title)
    VALUES ($1, $2, $3)
    ON CONFLICT (course_id, key) DO UPDATE SET key = EXCLUDED.key
    RETURNING id
    `, courseId, scratchModuleKey, "Scratch").Scan(&moduleId)
	if err != nil {
		return err
	}

	blocksJSON, err := json.Marshal(parsed.Blocks)
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(markdown))
	contentHash := hex.EncodeToString(sum[:])

	_, err = conn.Exec(ctx, `
        INSERT INTO lessons (course_id, module_id, lesson_key, slug, title, source_path, content_hash, blocks)
        VALUES ($1, $2, $3, $3, $4, $5, $6, $7)
        ON CONFLICT (module_id, lesson_key) DO UPDATE SET
          slug = EXCLUDED.slug,
          title = EXCLUDED.title,
          source_path = EXCLUDED.source_path,
          content_hash = EXCLUDED.content_hash,
          blocks = EXCLUDED.blocks,
          updated_at = now()
        `, courseId, moduleId, slug, parsed.Title, filePath, contentHash, string(blocksJSON))
	return err
}

// Command implements `learn-api seed <path-to-markdown> [--slug my-slug]`.
// Like the Node CLI it reads DATABASE_URL only after the file parses; unlike
// it, no .env file is consulted — the real environment is the only source.
func Command(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "Usage: npm run seed -- <path-to-markdown> [--slug my-slug]")
		return 1
	}

	filePath := args[0]
	slug := ""
	for i := 1; i < len(args); i++ {
		if args[i] == "--slug" && i+1 < len(args) {
			slug = args[i+1]
			i++
		}
	}

	return run(context.Background(), filePath, slug, getenv, stdout, stderr)
}
