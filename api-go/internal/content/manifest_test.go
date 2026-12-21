package content

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// repoRoot resolves the repository root from the package directory vitest-style
// tests run in (api-go/internal/content). Fixture directories are addressed
// relative to it, exactly as the retired vector generator addressed them when
// it recorded manifest.json.
func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	return root
}

// reroot rewrites the machine-specific absolute paths a produced error may
// quote into the `<root>` placeholder the retired generator used, so the comparison
// is exact rather than fuzzy. This is the same rewrite stripRoot() applied to
// the recorded vectors; it only ever touches absolute paths under the repo.
func reroot(root, s string) string {
	return strings.ReplaceAll(s, root, "<root>")
}

// TestLoadCourseVectors replays testdata/manifest.json: every course directory
// under tools/test-fixtures must load to the recorded course object — manifest
// fields, parsed lessons with srcPath, chart sidecars resolved to rows — or
// fail with the recorded message.
func TestLoadCourseVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/manifest.json")
	if err != nil {
		t.Fatalf("read vectors: %v", err)
	}
	var docs []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &docs); err != nil {
		t.Fatalf("parse vectors: %v", err)
	}

	root := repoRoot(t)

	for _, doc := range docs {
		var relDir string
		unmarshalOrFail(t, doc["dir"], &relDir)

		t.Run(relDir, func(t *testing.T) {
			// The retired vector generator called loadCourse with the ABSOLUTE directory
			// (path.join(fixturesRoot, name)); errors quote it verbatim.
			dir, err := filepath.Abs(filepath.Join("../../..", relDir))
			if err != nil {
				t.Fatalf("abs %s: %v", relDir, err)
			}

			got, gotErr := LoadCourse(dir)

			if wantErr, hasErr := doc["error"]; hasErr {
				var want string
				unmarshalOrFail(t, wantErr, &want)
				if gotErr == nil {
					t.Fatalf("expected error %q, got course %+v", want, got)
				}
				if msg := reroot(root, gotErr.Error()); msg != want {
					t.Fatalf("error mismatch\n got: %s\nwant: %s", msg, want)
				}
				return
			}

			if gotErr != nil {
				t.Fatalf("unexpected error: %v", gotErr)
			}

			var want any
			unmarshalOrFail(t, doc["course"], &want)

			actualJSON, err := json.Marshal(got)
			if err != nil {
				t.Fatalf("marshal result: %v", err)
			}
			var actual any
			if err := json.Unmarshal(actualJSON, &actual); err != nil {
				t.Fatalf("unmarshal result: %v", err)
			}

			if !reflect.DeepEqual(want, actual) {
				gotJSON, _ := json.MarshalIndent(actual, "", "  ")
				wantJSON, _ := json.MarshalIndent(want, "", "  ")
				t.Fatalf("course mismatch\n got: %s\nwant: %s", gotJSON, wantJSON)
			}
		})
	}
}
