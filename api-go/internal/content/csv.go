package content

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Go port of the retired Node implementation's parseChartCsv: RFC 4180 quoting, the
// same blank-line dropping, the same error wording. manifest.ts concatenates
// these messages onto a sidecar-path prefix, so they are importer output.

type ChartRow struct {
	Label string  `json:"label"`
	Value float64 `json:"value"`
}

func ParseChartCsv(text string) ([]ChartRow, error) {
	lines := splitLines(text)
	// Blank lines carry no data — dropping them first keeps "row N" counting
	// at the reader's non-blank rows (TS: filter on trim() === "").
	var kept []string
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			kept = append(kept, l)
		}
	}
	if len(kept) == 0 {
		return nil, errors.New(`CSV is empty — expected a header row ("label,value") and at least one data row.`)
	}

	headerCells := parseCSVLine(kept[0])
	labelIdx, valueIdx := -1, -1
	for i, cell := range headerCells {
		switch strings.ToLower(strings.TrimSpace(cell)) {
		case "label":
			if labelIdx < 0 {
				labelIdx = i
			}
		case "value":
			if valueIdx < 0 {
				valueIdx = i
			}
		}
	}
	if labelIdx < 0 || valueIdx < 0 {
		// The line is interpolated raw, like the TS template string does —
		// no Go %q escaping of quotes inside it.
		return nil, fmt.Errorf("CSV header must contain \"label\" and \"value\" columns, got: \"%s\"", kept[0])
	}

	rows := []ChartRow{}
	for i, line := range kept[1:] {
		lineNumber := i + 2 // the kept index is data rows; +1 for header, +1 to make it 1-based
		cells := parseCSVLine(line)
		label := strings.TrimSpace(cellAt(cells, labelIdx))
		rawValue := strings.TrimSpace(cellAt(cells, valueIdx))
		if label == "" {
			return nil, fmt.Errorf("CSV row %d: empty %q — every row needs one.", lineNumber, "label")
		}
		value, ok := jsNumber(rawValue)
		if !ok {
			return nil, fmt.Errorf("CSV row %d: %q is not a number, got %s.", lineNumber, "value", jsonString(rawValue))
		}
		rows = append(rows, ChartRow{Label: label, Value: value})
	}
	if len(rows) == 0 {
		return nil, errors.New("CSV has a header row but no data rows.")
	}
	return rows, nil
}

func splitLines(text string) []string {
	// TS: text.split(/\r\n|\r|\n/)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.Split(text, "\n")
}

func cellAt(cells []string, i int) string {
	if i < len(cells) {
		return cells[i]
	}
	return "" // TS: cells[idx] === undefined → ?? "" downstream
}

// parseCSVLine is csv.ts's splitCsvLine: a hand-rolled RFC 4180 scanner —
// quotes group commas, doubled quotes escape one quote. Byte-wise is safe for
// UTF-8 labels because every trigger here is ASCII and continuation bytes are
// >= 0x80 (the vectors' 日本語/café rows pass through untouched).
func parseCSVLine(line string) []string {
	var cells []string
	var cell strings.Builder
	inQuotes := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inQuotes {
			switch {
			case c != '"':
				cell.WriteByte(c)
			case i+1 < len(line) && line[i+1] == '"':
				cell.WriteByte('"')
				i++
			default:
				inQuotes = false
			}
			continue
		}
		switch c {
		case '"':
			inQuotes = true
		case ',':
			cells = append(cells, cell.String())
			cell.Reset()
		default:
			cell.WriteByte(c)
		}
	}
	return append(cells, cell.String())
}

// jsNumber mirrors JS Number(s) for the strings that reach it after trim:
// "" is 0 (handled by the caller's empty check separately), hex and Infinity
// literals are rejected here because csv.ts rejects NaN results from a plain
// decimal/scientific parse; strconv covers both forms TS accepts.
func jsNumber(s string) (float64, bool) {
	if s == "" {
		return 0, false // csv.ts: rawValue === "" || Number.isNaN → error
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) {
		return 0, false
	}
	return f, true
}

// jsonString renders a Go string exactly as JS's JSON.stringify would — the
// form csv.ts interpolates into "is not a number, got …". EscapeHTML(false):
// JSON.stringify does not escape <, > &.
func jsonString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return strconv.Quote(s)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}
