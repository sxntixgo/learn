package content

import (
	"encoding/json"
	"strings"
	"testing"
)

// The admin route writes JSON.stringify(event) + "\n" per event. These are
// the exact bytes the e2e contract tests split and parse, so key ORDER and
// key ABSENCE are part of the contract being pinned here: an omitted optional
// must not appear as null (Node leaves it undefined), and 'failed' carries no
// message while 'done' carries no problems.

func encodeEvent(t *testing.T, ev ImportProgressEvent) string {
	t.Helper()
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(raw)
}

func TestEncodingCloningStageEvent(t *testing.T) {
	got := encodeEvent(t, ImportProgressEvent{Stage: StageCloning, Message: "Cloning https://example.test/r.git..."})
	want := `{"stage":"cloning","message":"Cloning https://example.test/r.git..."}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestEncodingFailedEventCarriesProblemsAndRunID(t *testing.T) {
	id := "11111111-2222-3333-4444-555555555555"
	got := encodeEvent(t, ImportProgressEvent{
		Stage:       StageFailed,
		Problems:    []string{"course.json:1: missing slug"},
		ImportRunID: &id,
	})
	want := `{"stage":"failed","problems":["course.json:1: missing slug"],"importRunId":"11111111-2222-3333-4444-555555555555"}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestEncodingFailedEventWithoutRunIDOmitsIt(t *testing.T) {
	// The write-stage failure: ImportCourse wrote its own row, so the event
	// must NOT name a run id (and must not say "null" or "" either).
	got := encodeEvent(t, ImportProgressEvent{Stage: StageFailed, Problems: []string{"boom"}})
	want := `{"stage":"failed","problems":["boom"]}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestEncodingDoneEventShape(t *testing.T) {
	id := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	counts := ImportEntityCounts{Courses: ImportCounts{Created: 1}}
	got := encodeEvent(t, ImportProgressEvent{
		Stage:       StageDone,
		ImportRunID: &id,
		Slug:        "go-course",
		CommitSHA:   "0123456789abcdef0123456789abcdef01234567",
		Counts:      &counts,
	})
	if !strings.HasPrefix(got, `{"stage":"done","importRunId":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","slug":"go-course","commitSha":"0123456789abcdef0123456789abcdef01234567",`) {
		t.Fatalf("key order/prefix wrong: %s", got)
	}
	if !strings.HasSuffix(got, `"counts":{"courses":{"created":1,"updated":0,"skipped":0,"archived":0},`) &&
		!strings.Contains(got, `"counts":{"courses":{"created":1,"updated":0,"skipped":0,"archived":0}`) {
		t.Fatalf("counts not serialized as the entity bundle: %s", got)
	}
	if strings.Contains(got, `"message"`) || strings.Contains(got, `"problems"`) {
		t.Fatalf("done event must not carry failed-stage keys: %s", got)
	}
}

func TestEncodingPreImportFailureLog(t *testing.T) {
	// The jsonb payload recordPreImportFailure writes for clone/validate/parse
	// failures. The inner key is "message": an untagged Go field would marshal
	// it as "Message" and the admin history reader finds no error — a defect
	// the contract tests caught, not code review.
	raw, err := preImportFailureLog([]string{"line one", "line two"})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"error":{"message":"line one\nline two"},"problems":["line one","line two"]}`
	if string(raw) != want {
		t.Errorf("got  %s\nwant %s", raw, want)
	}
}
