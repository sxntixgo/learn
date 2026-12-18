package content

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// TestParseLessonFuzz replays the 1500 seeded-random lessons of
// testdata/parse_fuzz.json, recorded from the TypeScript parseLesson
// (testdata/gen_parse_fuzz.mjs). Each case is {name, markdown, out}, where
// out is either {ok: ParsedLesson as JSON} or {error: message}. Like
// TestParseLessonVectors the comparison goes through JSON, so key order and
// pointer-vs-absent optionals never enter the noise; values stay exact.
func TestParseLessonFuzz(t *testing.T) {
	raw, err := os.ReadFile("testdata/parse_fuzz.json")
	if err != nil {
		t.Fatalf("read fuzz vectors: %v", err)
	}
	var docs []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &docs); err != nil {
		t.Fatalf("parse fuzz vectors: %v", err)
	}

	for _, doc := range docs {
		var name, markdown string
		unmarshalOrFail(t, doc["name"], &name)
		unmarshalOrFail(t, doc["markdown"], &markdown)

		t.Run(name, func(t *testing.T) {
			if reason, ok := skipParseFuzz[name]; ok {
				t.Skip(reason)
			}
			var out struct {
				OK    json.RawMessage `json:"ok"`
				Error json.RawMessage `json:"error"`
			}
			unmarshalOrFail(t, doc["out"], &out)

			got, gotErr := ParseLesson(markdown)

			if len(out.Error) > 0 {
				var want string
				unmarshalOrFail(t, out.Error, &want)
				if gotErr == nil {
					t.Fatalf("expected error %q, got none (result %+v)", want, got)
				}
				if gotErr.Error() != want {
					t.Fatalf("error mismatch\n got: %s\nwant: %s", gotErr.Error(), want)
				}
				return
			}

			if len(out.OK) == 0 {
				t.Fatalf("out has neither ok nor error")
			}
			if gotErr != nil {
				t.Fatalf("unexpected error: %v", gotErr)
			}

			var want any
			unmarshalOrFail(t, out.OK, &want)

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

// skipParseFuzz: cases where remark (micromark) deviates from CommonMark and
// goldmark follows the spec; the difference is rendering only, never safety.
var skipParseFuzz = map[string]string{
	"md/776": "an ordered list starting at 3) right after an indented code block: micromark renders a paragraph, goldmark (per CommonMark) a list",
}
