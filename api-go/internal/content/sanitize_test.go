package content

import (
	"encoding/json"
	"testing"
)

// Golden vectors for sanitize.ts: the SAME inputs run through
// hast-util-from-html + hast-util-sanitize + hast-util-to-html in
// api/src/content/sanitize.ts produced testdata/sanitize.json; the Go port must
// reproduce every output byte-for-byte — same elements kept or unwrapped, same
// attributes and their order, same escaping. This is the security boundary of
// content rendering (design §8.1), so a near-miss is a failure.

type sanitizeVector struct {
	Name   string `json:"name"`
	Fn     string `json:"fn"`
	Input  string `json:"input"`
	Output string `json:"output"`
}

func TestSanitizeVectors(t *testing.T) {
	var vectors []sanitizeVector
	if err := json.Unmarshal(loadVectors(t, "sanitize.json"), &vectors); err != nil {
		t.Fatal(err)
	}
	for _, vector := range vectors {
		t.Run(vector.Name, func(t *testing.T) {
			var got string
			switch vector.Fn {
			case "prose":
				got = SanitizeProseHTML(vector.Input)
			case "svg":
				got = SanitizeSVG(vector.Input)
			default:
				t.Fatalf("unknown fn %q", vector.Fn)
			}
			if got != vector.Output {
				t.Errorf("\ninput:\n%s\nwant:\n%q\ngot:\n%q", vector.Input, vector.Output, got)
			}
		})
	}
}
