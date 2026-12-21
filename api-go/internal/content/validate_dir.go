package content

// Go port of the retired Node implementation — the validate-only pipeline
// (design §8: "Validate-only mode is a first-class entry point, not a debug
// flag"). Unlike LoadCourse, which throws on the first problem for an importer
// running inside one transaction, this collects EVERY problem before
// returning, because a human fixing a content repo wants the whole list in one
// pass rather than one error per invocation.

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

type ValidateSummary struct {
	Slug        string `json:"slug"`
	ModuleCount int    `json:"moduleCount"`
	LessonCount int    `json:"lessonCount"`
}

type ValidateResult struct {
	OK bool `json:"ok"`
	// Every problem found, each already formatted as
	// `<file>:<line-or-pointer>: <message>` (or just `<file>: <message>`).
	Problems []string `json:"problems"`
	// The manifest's slug, when the manifest itself parsed — even if
	// individual lessons failed. Absent only when course.yaml itself could not
	// be read or failed schema validation.
	Slug *string `json:"slug,omitempty"`
	// Summary is present only on a fully valid run.
	Summary *ValidateSummary `json:"summary,omitempty"`
}

// ValidateCourseDir runs the full validate-only pipeline against a local
// content directory. It cannot fail: every failure mode — an unreadable
// manifest, a refused path, an unparsable lesson — is collected into
// Problems, exactly as the TypeScript collects it into `problems`.
func ValidateCourseDir(dir string) ValidateResult {
	problems := []string{}

	manifest, err := LoadCourseManifest(dir)
	if err != nil {
		return ValidateResult{OK: false, Problems: strings.Split(err.Error(), "\n")}
	}

	slug := asString(manifest["slug"])

	lessonCount := 0
	for _, m := range entriesOf(manifest["modules"]) {
		mod, _ := m.(map[string]any)
		moduleID := asString(mod["id"])
		for _, entry := range entriesOf(mod["lessons"]) {
			srcPath := asString(entry)
			lessonCount++

			// A refused path (traversal, absolute, symlink — see
			// ResolveLessonPath) is collected like any other problem rather
			// than aborting the run: a hostile manifest usually has more than
			// one, and an author fixing a merely-careless one wants to see all
			// of them at once.
			absPath, err := ResolveLessonPath(dir, entry)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s (referenced by module \"%s\")", err.Error(), moduleID))
				continue
			}

			if !pathExists(absPath) {
				problems = append(problems, fmt.Sprintf("%s: lesson file not found (referenced by module \"%s\")", srcPath, moduleID))
				continue
			}

			raw, err := os.ReadFile(absPath)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s: could not read file — %s", srcPath, readErrorMessage(err, absPath)))
				continue
			}

			parsed, err := ParseLesson(string(raw))
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s: %s", srcPath, err.Error()))
				continue
			}

			// Chart CSV sidecars (design §6.3) must resolve here too — "a
			// missing sidecar fails validation naming the file" applies to
			// validate-only mode, not just a real import.
			blocks, err := ResolveChartSidecars(dir, srcPath, parsed.Blocks)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s: %s", srcPath, err.Error()))
				continue
			}

			// The validator's input domain is JSON-decoded values, exactly as
			// the vectors arrive and exactly what JavaScript hands over.
			// ParseLesson/ResolveChartSidecars return Go-shaped values instead
			// ([]map[string]any, []ChartRow), so canonicalize through JSON —
			// the structural equivalent of JS's plain objects, since every
			// leaf parse.ts can produce is itself JSON-native.
			blocksResult := ValidateBlocks(jsonNative(blocks))
			if !blocksResult.Valid {
				for _, e := range blocksResult.Errors {
					problems = append(problems, fmt.Sprintf("%s:%s: %s", srcPath, e.Path, e.Message))
				}
			}
		}
	}

	if len(problems) > 0 {
		return ValidateResult{OK: false, Problems: problems, Slug: &slug}
	}

	moduleCount := len(entriesOf(manifest["modules"]))
	return ValidateResult{
		OK:       true,
		Problems: problems,
		Slug:     &slug,
		Summary:  &ValidateSummary{Slug: slug, ModuleCount: moduleCount, LessonCount: lessonCount},
	}
}

// jsonNative rewrites Go-shaped values into the JSON-decoded shapes the
// validator (and every golden vector) speaks: []any for arrays, map[string]any
// for objects, float64 for numbers — JavaScript's single value domain. Blocks
// are built from strings, numbers, booleans, nulls and containers only, so the
// round trip cannot fail; validate.go's ValidateBadgeCriteria panics on an
// equally impossible schema error, and this is the same class of bug.
func jsonNative(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(err)
	}
	return out
}
