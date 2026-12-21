package content

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestValidateCourseDirVectors replays testdata/validate-dir.json: the
// validate-only pipeline must collect exactly the problems TypeScript collects,
// in the same order, with the same slug/summary optionality. Unlike LoadCourse
// it never fails — every problem lands in the result — so there is no error
// branch to replay here.
func TestValidateCourseDirVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/validate-dir.json")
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
			dir, err := filepath.Abs(filepath.Join("../../..", relDir))
			if err != nil {
				t.Fatalf("abs %s: %v", relDir, err)
			}

			gotJSON, err := json.Marshal(ValidateCourseDir(dir))
			if err != nil {
				t.Fatalf("marshal result: %v", err)
			}
			// Problems quote absolute paths of files on this machine; the
			// vectors hold them as <root>/…, rewritten by the retired generator.
			gotJSON = []byte(strings.ReplaceAll(string(gotJSON), root, "<root>"))

			var want any
			unmarshalOrFail(t, doc["result"], &want)
			var actual any
			if err := json.Unmarshal(gotJSON, &actual); err != nil {
				t.Fatalf("unmarshal result: %v", err)
			}

			if !reflect.DeepEqual(want, actual) {
				gotPretty, _ := json.MarshalIndent(actual, "", "  ")
				wantPretty, _ := json.MarshalIndent(want, "", "  ")
				t.Fatalf("result mismatch\n got: %s\nwant: %s", gotPretty, wantPretty)
			}
		})
	}
}
