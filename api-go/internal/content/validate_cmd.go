package content

// ValidateCommand is the Go port of the retired Node implementation — `learn-api
// validate <dir>` runs the same validate-only pipeline as the admin UI's
// dry-run (design §8) against a local content directory and prints what a
// human fixing the repo needs: every problem, in one pass, on stderr. The
// messages themselves come from ValidateCourseDir; this file only mirrors the
// CLI wrapper — usage line, one problem per stderr line, exit codes.

import (
	"fmt"
	"io"
	"path/filepath"
)

// ValidateCommand implements `learn-api validate <dir>`. Like migrate.Command
// it takes args, environment and writers as parameters and returns the exit
// code: 0 with `<slug>: OK — …` on stdout when the directory validates, 1 with
// each problem (or the usage line) on stderr otherwise.
func ValidateCommand(args []string, _ func(string) string, stdout, stderr io.Writer) int {
	dirArg := ""
	if len(args) > 0 {
		dirArg = args[0]
	}
	if dirArg == "" {
		fmt.Fprintln(stderr, "Usage: npm run validate -- <dir>")
		return 1
	}

	dir, err := filepath.Abs(dirArg)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}

	result := ValidateCourseDir(dir)
	if !result.OK {
		for _, problem := range result.Problems {
			fmt.Fprintln(stderr, problem)
		}
		return 1
	}

	summary := result.Summary
	fmt.Fprintf(stdout, "%s: OK — %d module(s), %d lesson(s)\n", summary.Slug, summary.ModuleCount, summary.LessonCount)
	return 0
}
