package courses

import (
	"encoding/json"
	"strings"
	"testing"
)

// The response structs are Go's stand-in for the object literals in
// courses.ts. Deep-equality contract tests parse JSON (key order invisible),
// but audit_log meta is compared byte-wise against Node-written rows during
// the migration review, and a stable key order keeps both servers emitting
// identical bodies. These tests pin the literal order of each envelope.

func jsonKeys(t *testing.T, v any) []string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	// Decode preserving order via a token stream.
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if _, err := dec.Token(); err != nil { // '{'
		t.Fatal(err)
	}
	var keys []string
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	return keys
}

func equalKeys(got []string, want ...string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestResponseKeyOrder(t *testing.T) {
	cases := []struct {
		name string
		val  any
		want []string
	}{
		{"catalogItem", catalogItem{}, []string{"slug", "title", "subtitle", "description", "tags", "moduleCount", "lessonCount", "visibility"}},
		{"manageSummary", manageSummary{}, []string{"slug", "title", "visibility", "ownerId", "ownerHandle"}},
		{"courseDetail", courseDetail{}, []string{"slug", "title", "subtitle", "description", "tags", "tracks", "modules", "visibility", "enrolled", "canPublish"}},
		{"moduleOut", moduleOut{}, []string{"key", "title", "position", "lessons"}},
		{"lessonInModule", lessonInModule{}, []string{"slug", "title", "kind", "position", "track", "estimateMinutes"}},
		{"trackOut", trackOut{}, []string{"key", "name", "hue", "blurb"}},
		{"manageDetail", manageDetail{}, []string{"slug", "title", "subtitle", "description", "ownerId", "visibility"}},
		{"patchResult", patchResult{}, []string{"slug", "visibility", "ownerId"}},
		{"auditMeta", auditMeta{}, []string{"from", "to", "courseId"}},
		{"enrolResult", enrolResult{}, []string{"enrolled", "enrolledAt"}},
		{"unenrolResult", unenrolResult{}, []string{"enrolled"}},
		{"lessonOut", lessonOut{}, []string{"slug", "title", "kind", "track", "estimateMinutes", "blocks", "prev", "next", "progress"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := jsonKeys(t, tc.val); !equalKeys(got, tc.want...) {
				t.Errorf("key order %v, want %v", got, tc.want)
			}
		})
	}
}
