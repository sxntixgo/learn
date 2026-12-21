package content

// Directory entry point of the importer: the loading half of
// the Node-era import script's pipeline (validate → load), kept separate from the
// writing half in import.go exactly as the TypeScript separates
// validate-course-dir from import.ts. A course that fails here never opened an
// import_runs row, because it never got far enough to try.

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// LoadCourseDir validates and loads a course directory for importing: the full
// validation pass first — the importer refuses to write half of anything, so an
// invalid course must not get as far as a single row — then the real load that
// reads every lesson file.
func LoadCourseDir(dir string) (LoadedCourse, error) {
	if result := ValidateCourseDir(dir); !result.OK {
		return LoadedCourse{}, fmt.Errorf("%d problem(s):\n%s", len(result.Problems), indentProblems(result.Problems))
	}
	return LoadCourse(dir)
}

func indentProblems(problems []string) string {
	out := ""
	for _, p := range problems {
		out += "  " + p + "\n"
	}
	return out
}

// ImportFromDir loads and imports one course directory in a single call — the
// per-directory core of the Node-era import script's main(). It exists for callers
// (and tests) that work from a path rather than an already-loaded manifest;
// composing LoadCourseDir + ImportCourse directly, as the `import` command
// does so it can print validation problems itself, is just as correct.
func ImportFromDir(ctx context.Context, conn *pgx.Conn, dir string, opts ImportOptions) (ImportResult, error) {
	course, err := LoadCourseDir(dir)
	if err != nil {
		return ImportResult{}, err
	}
	return ImportCourse(ctx, conn, course, opts)
}
