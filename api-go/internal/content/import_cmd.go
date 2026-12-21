package content

// The `learn-api import` subcommand — the Go port of the retired Node implementation's
// directory mode. Every output line and exit code mirrors that CLI, so an
// operator moving between the two implementations reads the same report; the
// differences are only where the arguments differ: this build imports local
// directories only (no --url clone mode yet), takes several at once, and takes
// the commit sha as an explicit --commit instead of learning it from a clone.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
)

func formatCounts(label string, c ImportCounts) string {
	return fmt.Sprintf("  %-8s%4d created, %4d updated, %4d skipped, %4d archived",
		label, c.Created, c.Updated, c.Skipped, c.Archived)
}

func formatSummary(slug string, counts ImportEntityCounts) string {
	// degrees and badges print even when a manifest declares none: a row of
	// zeroes is how an author sees that the `badges:` key they just added is
	// not being read (the Node-era import script).
	return strings.Join([]string{
		slug + ": import ok",
		formatCounts("courses", counts.Courses),
		formatCounts("tracks", counts.Tracks),
		formatCounts("modules", counts.Modules),
		formatCounts("lessons", counts.Lessons),
		formatCounts("degrees", counts.Degrees),
		formatCounts("badges", counts.Badges),
	}, "\n")
}

// importDir runs one directory's whole validate → load → import pipeline and
// prints exactly what the Node CLI would print for it. It reports failure
// without aborting the run: with several directories on one command line, one
// bad course must not decide the others' fate; the caller turns any false into
// exit code 1 after the last directory has been attempted.
func importDir(ctx context.Context, conn *pgx.Conn, dir string, commit *string, stdout, stderr io.Writer) bool {
	if result := ValidateCourseDir(dir); !result.OK {
		for _, problem := range result.Problems {
			fmt.Fprintln(stderr, problem)
		}
		fmt.Fprintf(stderr, "\n%d problem(s) — nothing was imported.\n", len(result.Problems))
		return false
	}

	course, err := LoadCourse(dir)
	if err != nil {
		fmt.Fprintln(stderr, "Import failed: "+err.Error())
		fmt.Fprintln(stderr, "The previously imported version of this course is unchanged.")
		return false
	}

	result, err := ImportCourse(ctx, conn, course, ImportOptions{Commit: commit})
	if err != nil {
		fmt.Fprintln(stderr, "Import failed: "+err.Error())
		fmt.Fprintln(stderr, "The previously imported version of this course is unchanged.")
		return false
	}
	fmt.Fprintln(stdout, formatSummary(result.Slug, result.Counts))
	return true
}

// Command implements `learn-api import [--commit <sha>] <dir> [<dir>...]`.
// Like migrate.Command it takes its args, environment and writers as
// parameters and returns the process exit code; unlike the Node CLI it does
// not read a .env file — DATABASE_URL comes from the real environment.
func Command(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // our own usage lines below, matching the Node CLI's
	commit := fs.String("commit", "", "commit sha to record on the import runs")
	if err := fs.Parse(args); err != nil {
		usage(stderr)
		return 1
	}

	dirs := fs.Args()
	badArgs := len(dirs) == 0
	for _, d := range dirs {
		// A flag-looking positional is a mistake, not a directory name — the
		// Node CLI refuses any unexpected -- token for the same reason.
		if strings.HasPrefix(d, "--") {
			badArgs = true
		}
	}
	if badArgs {
		usage(stderr)
		return 1
	}

	connectionString := getenv("DATABASE_URL")
	if connectionString == "" {
		fmt.Fprintln(stderr, "DATABASE_URL is not set")
		return 1
	}

	var commitSha *string
	if *commit != "" {
		commitSha = commit
	}

	// The Node CLI builds its pool lazily: a usage error, a missing DATABASE_URL
	// or a Course directory not found all exit without ever opening a socket.
	// Connect at the first import that genuinely needs one, not before.
	var conn *pgx.Conn
	defer func() {
		if conn != nil {
			conn.Close(context.Background())
		}
	}()

	exitCode := 0
	for _, dir := range dirs {
		// The Node CLI resolves its one directory arg before checking it, and
		// reports the resolved path when it is missing. existsSync semantics:
		// an existing non-directory passes this check and fails validation —
		// reproduced exactly by only testing existence here.
		abs, err := filepath.Abs(dir)
		if err != nil {
			fmt.Fprintf(stderr, "Course directory not found: %s\n", dir)
			exitCode = 1
			continue
		}
		if _, err := os.Stat(abs); err != nil {
			fmt.Fprintf(stderr, "Course directory not found: %s\n", abs)
			exitCode = 1
			continue
		}

		if conn == nil {
			conn, err = pgx.Connect(context.Background(), connectionString)
			if err != nil {
				// The Node CLI lets the pool's connection error reach its
				// top-level catch: print it and fail — do not claim the
				// variable is unset when it was set to something unreachable.
				fmt.Fprintln(stderr, err.Error())
				return 1
			}
		}

		if !importDir(context.Background(), conn, abs, commitSha, stdout, stderr) {
			exitCode = 1
		}
	}
	return exitCode
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "Usage: learn-api import [--commit <sha>] <dir> [<dir>...]")
}
