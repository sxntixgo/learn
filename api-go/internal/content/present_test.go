package content

import (
	"encoding/json"
	"testing"
)

// Golden vectors for present.ts: the quiz-answer strip over arbitrary JSON,
// the snapshot sha256 fingerprint, and the anchor line count. PresentBlocks
// runs on decoded values (map/slice/string/float64/bool/nil), exactly what a
// jsonb column yields, so comparison is at the JSON-value level like api/.

type presentVector struct {
	Name   string          `json:"name"`
	Fn     string          `json:"fn"`
	Input  json.RawMessage `json:"input"`
	Output json.RawMessage `json:"output"`
}

func TestPresentVectors(t *testing.T) {
	var vectors []presentVector
	if err := json.Unmarshal(loadVectors(t, "present.json"), &vectors); err != nil {
		t.Fatal(err)
	}

	for _, v := range vectors {
		t.Run(v.Name, func(t *testing.T) {
			switch v.Fn {
			case "presentBlocks":
				var input any
				if err := json.Unmarshal(v.Input, &input); err != nil {
					t.Fatal(err)
				}
				if gotJSON, wantJSON := mustJSON(t, PresentBlocks(input)), canonical(t, v.Output); gotJSON != wantJSON {
					t.Errorf("\ngot  %s\nwant %s", gotJSON, wantJSON)
				}
			case "hashSnapshot":
				var input string
				if err := json.Unmarshal(v.Input, &input); err != nil {
					t.Fatal(err)
				}
				want := expectString(t, v.Output)
				if got := HashSnapshot(input); got != want {
					t.Errorf("got %s want %s", got, want)
				}
			case "codeLineCount":
				var input string
				if err := json.Unmarshal(v.Input, &input); err != nil {
					t.Fatal(err)
				}
				want := expectFloat(t, v.Output)
				if got := CodeLineCount(input); float64(got) != want {
					t.Errorf("got %d want %v", got, want)
				}
			default:
				t.Fatalf("unknown fn %q", v.Fn)
			}
		})
	}
}

func expectString(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func expectFloat(t *testing.T, raw json.RawMessage) float64 {
	t.Helper()
	var f float64
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}
