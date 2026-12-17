// Package content ports api/src/content/present.ts — the one chokepoint that
// keeps quiz answer keys out of page source.
package content

import (
	"bytes"
	"encoding/json"
)

// StripQuizAnswers is presentBlocks: `correct` is deleted from every choice
// inside every quiz block's questions, because the wire format must not carry
// the answer key even though lesson blocks in the database keep it (the
// scoring route reads the row directly).
//
// Defensive like its TS source: a block that does not parse, is not an
// object, is not of type "quiz", or whose questions/choices are not arrays is
// returned byte-for-byte unchanged — a stripping bug may never become a 500
// on every lesson page. Blocks and questions that survive untouched keep
// their exact stored bytes; only a block whose strip actually removed
// something is re-serialized, and then key order within the rewritten quiz
// follows encoding/json's sorted-key rule. Consumers (web, e2e) parse JSON
// rather than compare strings, so that difference is invisible.
func StripQuizAnswers(blocks json.RawMessage) (json.RawMessage, error) {
	// A NULL column ("null" on the wire) is not an array: presentBlocks hands
	// it back and the lesson answers blocks: null.
	if len(bytes.TrimSpace(blocks)) == 0 || string(bytes.TrimSpace(blocks)) == "null" {
		return blocks, nil
	}

	var items []json.RawMessage
	if err := json.Unmarshal(blocks, &items); err != nil {
		return blocks, nil // not an array (or empty): non-quiz payload
	}

	out := make([]json.RawMessage, len(items))
	copy(out, items)
	for i, item := range items {
		stripped, changed, err := stripBlock(item)
		if err != nil || !changed {
			continue // present.ts returns the block unchanged in these shapes
		}
		out[i] = stripped
	}

	rebuilt, err := json.Marshal(out)
	if err != nil {
		return blocks, nil
	}
	return rebuilt, nil
}

// stripBlock rebuilds one quiz block with `correct` deleted from each of its
// questions' choices. Reports changed=false (caller keeps the original bytes)
// for any shape present.ts passes through.
func stripBlock(item json.RawMessage) (json.RawMessage, bool, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(item, &fields); err != nil || fields == nil {
		return nil, false, nil // not an object: scalar or null block
	}
	if typ := string(fields["type"]); typ != `"quiz"` {
		return nil, false, nil
	}
	var questions []json.RawMessage
	if err := json.Unmarshal(fields["questions"], &questions); err != nil {
		return nil, false, nil // missing or non-array: block unchanged
	}

	changedAny := false
	rebuiltQuestions := make([]json.RawMessage, len(questions))
	copy(rebuiltQuestions, questions)
	for qi, q := range questions {
		qFields := map[string]json.RawMessage{}
		if err := json.Unmarshal(q, &qFields); err != nil {
			continue // non-object question: kept as-is
		}
		var choices []json.RawMessage
		if err := json.Unmarshal(qFields["choices"], &choices); err != nil {
			continue // no choices array: the whole QUESTION stays verbatim
		}

		changed := false
		rebuiltChoices := make([]json.RawMessage, len(choices))
		copy(rebuiltChoices, choices)
		for ci, choice := range choices {
			var cFields map[string]json.RawMessage
			if err := json.Unmarshal(choice, &cFields); err != nil {
				continue // scalar/null choice: kept as-is
			}
			if _, ok := cFields["correct"]; !ok {
				continue
			}
			delete(cFields, "correct")
			b, err := json.Marshal(cFields)
			if err != nil {
				continue
			}
			rebuiltChoices[ci], changed = b, true
		}
		if !changed {
			continue
		}

		qBytes, err := marshalFields(qFields, "choices", mustMarshal(rebuiltChoices))
		if err != nil {
			return nil, false, nil
		}
		rebuiltQuestions[qi], changedAny = qBytes, true
	}
	if !changedAny {
		return nil, false, nil
	}

	qBytes, err := marshalFields(fields, "questions", mustMarshal(rebuiltQuestions))
	if err != nil {
		return nil, false, nil
	}
	return qBytes, true, nil
}

// marshalFields re-serializes a field map with one key replaced. The stdlib
// marshals maps sorted by key; quiz payloads are compared parsed, never as
// strings (see StripQuizAnswers).
func marshalFields(fields map[string]json.RawMessage, replaceKey string, replacement json.RawMessage) ([]byte, error) {
	next := make(map[string]json.RawMessage, len(fields))
	for k, v := range fields {
		next[k] = v
	}
	next[replaceKey] = replacement
	return json.Marshal(next)
}

func mustMarshal(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("null") // choice/question values are all JSON-parseable by construction
	}
	return b
}
