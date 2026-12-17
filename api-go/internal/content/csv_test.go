package content

import (
	"encoding/json"
	"testing"
)

// Golden vectors for csv.ts's parseChartCsv: same rows, same thrown message.
// The error text is concatenated by manifest.ts onto a sidecar-path prefix,
// so it is part of the observable importer output.

type csvVector struct {
	Name  string `json:"name"`
	Input string `json:"input"`
	Rows  json.RawMessage
	Error *string
}

func TestParseChartCsvVectors(t *testing.T) {
	var vectors []csvVector
	if err := json.Unmarshal(loadVectors(t, "csv.json"), &vectors); err != nil {
		t.Fatal(err)
	}

	for _, v := range vectors {
		t.Run(v.Name, func(t *testing.T) {
			rows, err := ParseChartCsv(v.Input)

			if v.Error != nil {
				if err == nil {
					t.Fatalf("expected error %q, got rows %v", *v.Error, rows)
				}
				if err.Error() != *v.Error {
					t.Errorf("\ngot  %q\nwant %q", err.Error(), *v.Error)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotJSON, wantJSON := mustJSON(t, rows), canonical(t, v.Rows); gotJSON != wantJSON {
				t.Errorf("\ngot  %s\nwant %s", gotJSON, wantJSON)
			}
		})
	}
}
