package content

import (
	"encoding/json"
	"os"
	"testing"
)

// Golden vectors for validate.ts: the SAME inputs run through AJV 2020 with
// {allErrors, strict, discriminator} in api/src/content/validate.ts produced
// testdata/validate.json; the Go port must reproduce every result exactly —
// same validity verdict, same error list in the same order, same AJV wording.
// The messages are user-facing (design §8: "every failure names file, line,
// and expectation"), so a paraphrase is a failure, not a near-miss.

type validateVector struct {
	Name      string          `json:"name"`
	Validator string          `json:"validator"`
	Input     json.RawMessage `json:"input"`
	Result    json.RawMessage `json:"result"`
}

func loadVectors(t *testing.T, file string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// canonical re-encodes any JSON value through encoding/json so two equal-in-
// JSON values compare byte-for-byte (map keys sorted by the encoder) — both
// the vector's expected result and the Go implementation's output go through
// it, since struct field order is not part of the contract.
func canonical(t *testing.T, v any) string {
	t.Helper()
	first, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var decoded any
	if err := json.Unmarshal(first, &decoded); err != nil {
		t.Fatalf("bad JSON %s: %v", first, err)
	}
	out, err := json.Marshal(decoded)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	return canonical(t, v)
}

func TestValidateVectors(t *testing.T) {
	var vectors []validateVector
	if err := json.Unmarshal(loadVectors(t, "validate.json"), &vectors); err != nil {
		t.Fatal(err)
	}

	for _, v := range vectors {
		t.Run(v.Name, func(t *testing.T) {
			var input any
			if err := json.Unmarshal(v.Input, &input); err != nil {
				t.Fatal(err)
			}

			var got ValidationResult
			switch v.Validator {
			case "validateCourseManifest":
				got = ValidateCourseManifest(input)
			case "validateBlocks":
				got = ValidateBlocks(input)
			case "validateBadge":
				got = ValidateBadge(input)
			case "validateBadgeCriteria":
				got = ValidateBadgeCriteria(input)
			default:
				t.Fatalf("unknown validator %q", v.Validator)
			}

			if wantJSON, gotJSON := canonical(t, v.Result), mustJSON(t, got); gotJSON != wantJSON {
				t.Errorf("\ngot  %s\nwant %s", gotJSON, wantJSON)
			}
		})
	}
}
