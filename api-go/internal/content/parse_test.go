package content

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// skipParseVectors lists the vectors whose expected error text no Go port can
// reproduce: js-yaml renders syntax errors as a multi-line excerpt of the
// offending source (the line, the next line, and a caret column marker), while
// go.yaml.in/yaml/v3 reports only "yaml: line N: <message>". Everything around
// the excerpt — block kind, whole-file line number, prefix — is identical.
var skipParseVectors = map[string]string{
	"corpus/bad-quiz-yaml.md":                "js-yaml error excerpt (source lines + caret) not reproducible from go-yaml",
	"inline/quiz-bad-yaml-names-file-line":   "js-yaml error excerpt (source lines + caret) not reproducible from go-yaml",
	"inline/rubric-bad-yaml-names-file-line": "js-yaml error excerpt (source lines + caret) not reproducible from go-yaml",
	"inline/chart-bad-yaml-names-file-line":  "js-yaml error excerpt (source lines + caret) not reproducible from go-yaml",
	"inline/figure-bad-yaml-names-file-line": "js-yaml error excerpt (source lines + caret) not reproducible from go-yaml",
}

// TestParseLessonVectors replays every vector of testdata/parse.json: the same
// markdown must produce the same JSON — title, kind, track, estimateMinutes and
// the whole block array — or the exact expected error string. Comparing through
// JSON (both sides decoded to generic values) keeps key order irrelevant.
func TestParseLessonVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/parse.json")
	if err != nil {
		t.Fatalf("read vectors: %v", err)
	}
	var docs []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &docs); err != nil {
		t.Fatalf("parse vectors: %v", err)
	}

	for _, doc := range docs {
		var name, markdown string
		unmarshalOrFail(t, doc["name"], &name)
		unmarshalOrFail(t, doc["markdown"], &markdown)

		t.Run(name, func(t *testing.T) {
			if reason, skip := skipParseVectors[name]; skip {
				t.Skip(reason)
			}

			got, gotErr := ParseLesson(markdown)

			wantErr, hasErr := doc["error"]
			if hasErr {
				var want string
				unmarshalOrFail(t, wantErr, &want)
				if gotErr == nil {
					t.Fatalf("expected error %q, got none (result %+v)", want, got)
				}
				if gotErr.Error() != want {
					t.Fatalf("error mismatch\n got: %s\nwant: %s", gotErr.Error(), want)
				}
				return
			}

			if gotErr != nil {
				t.Fatalf("unexpected error: %v", gotErr)
			}

			want := map[string]any{}
			for key, value := range doc {
				if key == "name" || key == "markdown" {
					continue
				}
				var v any
				unmarshalOrFail(t, value, &v)
				want[key] = v
			}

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
				t.Fatalf("lesson mismatch\n got: %s\nwant: %s", gotJSON, wantJSON)
			}
		})
	}
}

func unmarshalOrFail(t *testing.T, raw json.RawMessage, target any) {
	t.Helper()
	if len(raw) == 0 {
		t.Fatalf("missing field")
	}
	if err := json.Unmarshal(raw, target); err != nil {
		t.Fatalf("unmarshal %s: %v", raw, err)
	}
}
