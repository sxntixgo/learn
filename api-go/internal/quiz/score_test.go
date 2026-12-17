package quiz

import (
	"encoding/json"
	"strings"
	"testing"
)

// blocksFixture is a stored lesson block array — the shape findLiveLesson
// hands back off the jsonb column, `correct` flags included (the browser
// never sees those; this route reads the row directly on purpose).
const blocksFixture = `[
  {"type": "prose", "markdown": "intro"},
  {"type": "quiz", "pass": 0.5, "questions": [
    {"prompt": "q1", "track": "foundations", "choices": [
      {"text": "a", "correct": false}, {"text": "b", "correct": true}]},
    {"prompt": "q2", "track": "foundations", "choices": [
      {"text": "a", "correct": true}, {"text": "b", "correct": false}]},
    {"prompt": "q3", "choices": [
      {"text": "a"}, {"text": "b"}, {"text": "c", "correct": true}]}
  ]}
]`

func mustQuiz(t *testing.T) *quizSpec {
	t.Helper()
	spec, err := findQuiz([]byte(blocksFixture))
	if err != nil {
		t.Fatalf("findQuiz: %v", err)
	}
	if spec == nil {
		t.Fatal("no quiz block found")
	}
	return spec
}

func TestScoreQuizAllCorrect(t *testing.T) {
	spec := mustQuiz(t)
	results := scoreStr(t, spec, `[{"questionIndex":0,"choiceIndex":1},{"questionIndex":1,"choiceIndex":0},{"questionIndex":2,"choiceIndex":2}]`)
	for _, r := range results {
		if !r.Correct {
			t.Errorf("question %d should be correct: %+v", r.QuestionIndex, r)
		}
	}
	if got := scoreOf(results); got != 1 {
		t.Errorf("score = %v, want 1", got)
	}
}

func TestScoreQuizPartialAndUnanswered(t *testing.T) {
	spec := mustQuiz(t)
	results := scoreStr(t, spec, `[{"questionIndex":0,"choiceIndex":0},{"questionIndex":1,"choiceIndex":0}]`)
	want := []quizResult{
		{QuestionIndex: 0, Track: "foundations", ChoiceIndex: ptr(0), CorrectChoiceIndex: 1, Correct: false},
		{QuestionIndex: 1, Track: "foundations", ChoiceIndex: ptr(0), CorrectChoiceIndex: 0, Correct: true},
		{QuestionIndex: 2, Track: nil, ChoiceIndex: nil, CorrectChoiceIndex: 2, Correct: false},
	}
	if len(results) != len(want) {
		t.Fatalf("len = %d, want %d", len(results), len(want))
	}
	for i := range want {
		gotJSON, _ := json.Marshal(results[i])
		wantJSON, _ := json.Marshal(want[i])
		if string(gotJSON) != string(wantJSON) {
			t.Errorf("results[%d] = %s, want %s", i, gotJSON, wantJSON)
		}
	}
	// Unanswered is never "correct" even where the correct choice index is -1:
	// the null short-circuits before the comparison (quiz.ts line ~100).
	unanswerable := `[{"type":"quiz","pass":0.5,"questions":[{"prompt":"x","choices":[{"text":"a"}]}]}]`
	spec2, err := findQuiz([]byte(unanswerable))
	if err != nil || spec2 == nil {
		t.Fatalf("findQuiz: %v", err)
	}
	rs := scoreStr(t, spec2, `[]`)
	if rs[0].CorrectChoiceIndex != -1 || rs[0].Correct {
		t.Errorf("no correct choice: got %+v", rs[0])
	}
}

func TestScoreQuizDuplicateAnswersLastWins(t *testing.T) {
	spec := mustQuiz(t)
	results := scoreStr(t, spec, `[{"questionIndex":0,"choiceIndex":0},{"questionIndex":0,"choiceIndex":1}]`)
	if results[0].ChoiceIndex == nil || *results[0].ChoiceIndex != 1 || !results[0].Correct {
		t.Errorf("last duplicate should win: %+v", results[0])
	}
}

func TestScoreQuizAnswerBeyondQuestionsIgnored(t *testing.T) {
	spec := mustQuiz(t)
	results := scoreStr(t, spec, `[{"questionIndex":9,"choiceIndex":1}]`)
	if len(results) != 3 {
		t.Fatalf("results follow the QUESTIONS, not the answers: %d", len(results))
	}
	for _, r := range results {
		if r.Correct {
			t.Errorf("%+v should be unanswered-wrong", r)
		}
	}
}

func TestTrackScoresOf(t *testing.T) {
	spec := mustQuiz(t)
	results := scoreStr(t, spec, `[{"questionIndex":0,"choiceIndex":1},{"questionIndex":1,"choiceIndex":0}]`)
	scores := trackScoresOf(results)
	b, ok := scores["foundations"]
	if !ok || b.Correct != 2 || b.Total != 2 {
		t.Errorf("foundations = %+v", b)
	}
	if len(scores) != 1 {
		t.Errorf("untracked question must not appear: %v", scores)
	}
}

func TestFindQuizMissingAndDefensive(t *testing.T) {
	spec, err := findQuiz([]byte(`[{"type":"prose","markdown":"x"}]`))
	if err != nil || spec != nil {
		t.Fatalf("no quiz block: got %+v, %v", spec, err)
	}
	if _, err := findQuiz([]byte(`"not an array"`)); err == nil {
		t.Fatal("a non-array blocks column must not panic into a 500")
	}
}

func ptr(v int) *int { return &v }

// scoreStr parses a literal answers array through the same validation the
// route runs, then scores it.
func scoreStr(t *testing.T, spec *quizSpec, answers string) []quizResult {
	t.Helper()
	var v any
	dec := json.NewDecoder(strings.NewReader(answers))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	pairs, ok := validateAndParseAnswers(v)
	if !ok {
		t.Fatalf("answers rejected: %s", answers)
	}
	return spec.score(pairs)
}
