package progression

import (
	"encoding/json"
	"testing"
)

func decode(t *testing.T, raw string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil { // numbers → float64, like JSON.parse
		t.Fatalf("bad fixture %q: %v", raw, err)
	}
	return v
}

func TestParseCriterionValid(t *testing.T) {
	c := ParseCriterion(decode(t, `{"type":"lessons_completed","count":3,"course":"go"}`))
	if c == nil || c.Count != 3 || c.Course == nil || *c.Course != "go" {
		t.Fatalf("lessons_completed: %+v", c)
	}

	c = ParseCriterion(decode(t, `{"type":"streak_days","days":7}`)) // the schema's field is `days`, not `count`
	if c == nil || c.Days != 7 {
		t.Fatalf("streak_days: %+v", c)
	}

	c = ParseCriterion(decode(t, `{"type":"track_score","track":"basics","min":80}`))
	if c == nil || c.Track != "basics" || c.Min != 80 {
		t.Fatalf("track_score: %+v", c)
	}

	c = ParseCriterion(decode(t, `{"type":"perfect_quiz"}`)) // count defaults to 1 (schema default)
	if c == nil || c.Count != 1 {
		t.Fatalf("perfect_quiz default: %+v", c)
	}
}

func TestParseCriterionUndecodable(t *testing.T) {
	// The oneOf branches are disjoint by the `type` const; anything ajv would
	// reject must come back nil so /me/badges omits the row.
	for _, raw := range []string{
		`{"type":"unknown_kind","count":1}`,                   // no branch matches
		`{"type":"lessons_completed"}`,                        // count required
		`{"type":"lessons_completed","count":0}`,              // minimum 1
		`{"type":"lessons_completed","count":1.5}`,            // integer only
		`{"type":"lessons_completed","count":1,"bogus":true}`, // additionalProperties: false
		`{"type":"lessons_completed","count":1,"course":"Not A Slug"}`,
		`{"count":3}`,         // no type at all
		`"lessons_completed"`, // not an object
	} {
		if c := ParseCriterion(decode(t, raw)); c != nil {
			t.Errorf("expected nil for %s, got %+v", raw, c)
		}
	}
}

func TestEvaluateCriterionLessonsCompleted(t *testing.T) {
	facts := LearnerFacts{
		CourseProgress: []CourseProgressFact{
			{CourseSlug: "go", TotalLessons: 10, CompletedLessons: 3},
			{CourseSlug: "rust", TotalLessons: 4, CompletedLessons: 4},
		},
	}
	c := &Criterion{Type: TypeLessonsCompleted, Count: 6}

	got := EvaluateCriterion(c, facts) // unscoped sum 3+4, clamped to target
	if got.Current != 6 || !got.Satisfied {
		t.Fatalf("unscoped sum should satisfy at 7→6/6: %+v", got)
	}

	scoped := &Criterion{Type: TypeLessonsCompleted, Count: 5, Course: strPtr("go")}
	got = EvaluateCriterion(scoped, facts) // % of target, floored; never > 100
	if got.Current != 3 || got.Satisfied || got.Percent != 60 || got.Unit != "lessons" {
		t.Fatalf("scoped go course: %+v", got)
	}
}

func TestEvaluateCriterionTargetZeroIsFullPercent(t *testing.T) {
	// Division by zero would be NaN in JS — the Node code reports 100% for a
	// zero target, and current >= target (0 >= 0) is satisfied.
	got := EvaluateCriterion(&Criterion{Type: TypeStreakDays, Days: 0}, LearnerFacts{})
	if got.Percent != 100 || !got.Satisfied {
		t.Fatalf("zero target: %+v", got)
	}
}

func TestTriggerAffectsMatrix(t *testing.T) {
	// Mirrors criteria.ts's TRIGGER_AFFECTS verbatim: a quiz attempt moves the
	// track score and may be a perfect one; a submission cannot touch rubric
	// points (those are written at grading); grading itself touches ONLY the
	// track score — no streak, so a badge cannot land in a student's lap
	// because a teacher cleared their queue at midnight.
	if !TriggerAffects(TriggerQuizAttempted, TypeTrackScore) ||
		!TriggerAffects(TriggerQuizAttempted, TypePerfectQuiz) ||
		!TriggerAffects(TriggerLessonCompleted, TypeStreakDays) ||
		!TriggerAffects(TriggerLessonCompleted, TypeDegreeEarned) {
		t.Fatal("trigger matrix drifted from criteria.ts (positive rows)")
	}
	if TriggerAffects(TriggerExerciseSubmitted, TypeTrackScore) ||
		TriggerAffects(TriggerExerciseSubmitted, TypePerfectQuiz) ||
		TriggerAffects(TriggerSubmissionGraded, TypeStreakDays) ||
		TriggerAffects(TriggerSubmissionGraded, TypeLessonsCompleted) {
		t.Fatal("trigger matrix drifted from criteria.ts (negative rows)")
	}
	if !TriggerAffects(TriggerExerciseSubmitted, TypeExercisesPassed) ||
		!TriggerAffects(TriggerSubmissionGraded, TypeTrackScore) {
		t.Fatal("the one row each of graded/submitted triggers MUST have")
	}
}

func strPtr(s string) *string { return &s }
