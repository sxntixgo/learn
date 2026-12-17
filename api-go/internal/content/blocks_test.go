package content

import (
	"encoding/json"
	"testing"
)

// presentBlocks' one security job: no quiz answer key may leave the API. The
// database keeps `correct` on each choice inside block.questions[] (the
// scoring route needs it); every lesson that goes out over HTTP has it
// stripped — and only from blocks of type "quiz". Anything unrecognized
// passes through unchanged, never a 500.

func TestStripQuizAnswersRemovesCorrect(t *testing.T) {
	raw := json.RawMessage(`[{"type":"quiz","id":"q1","questions":[` +
		`{"prompt":"2+2?","choices":[{"id":"c1","text":"4","correct":true},` +
		`{"id":"c2","text":"5","correct":false}]}]}]`)

	out, err := StripQuizAnswers(raw)
	if err != nil {
		t.Fatal(err)
	}

	var blocks []map[string]any
	if err := json.Unmarshal(out, &blocks); err != nil {
		t.Fatal(err)
	}
	q := blocks[0]["questions"].([]any)[0].(map[string]any)
	for _, ch := range q["choices"].([]any) {
		if _, ok := ch.(map[string]any)["correct"]; ok {
			t.Errorf("choice still carries `correct`: %v", ch)
		}
	}
	// Everything else survives.
	if blocks[0]["id"] != "q1" || q["prompt"] != "2+2?" {
		t.Errorf("quiz payload lost: %v", blocks[0])
	}
	if c := q["choices"].([]any)[0].(map[string]any); c["text"] != "4" || c["id"] != "c1" {
		t.Errorf("choice payload lost: %v", c)
	}
}

func TestStripQuizAnswersLeavesOtherBlocksByteIdentical(t *testing.T) {
	raw := json.RawMessage(`[{"type":"heading","level":2,"text":"Correct!"},{"type":"code"},{"type":"quiz"},` +
		`{"type":"quiz","questions":[{"prompt":"no choices"}]},` +
		`{"type":"quiz","questions":["scalar question",null]}]`)
	out, err := StripQuizAnswers(raw)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(raw) {
		t.Errorf("untouched blocks were rewritten: %s", out)
	}
}

func TestStripQuizAnswersNonArrayPassesThrough(t *testing.T) {
	for _, s := range []string{`null`, `5`, `"text"`, `{"type":"quiz","questions":[{"choices":[{"correct":true}]}]}`} {
		out, err := StripQuizAnswers(json.RawMessage(s))
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != s {
			t.Errorf("scalar/non-array %s became %s", s, out)
		}
	}
}

func TestStripQuizAnswersMalformedBlocksSurvive(t *testing.T) {
	// A block that is not an object at all must survive verbatim — the same
	// defensive posture as present.ts (a stripping bug may never 500).
	out, err := StripQuizAnswers(json.RawMessage(`[3,null,"x"]`))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `[3,null,"x"]` {
		t.Errorf("got %s", out)
	}
}
