// Package progression is internal/progression ported: the badge-criterion
// vocabulary, its evaluation against loaded facts, the fact loaders, track
// score pooling, degree satisfaction and the award engine that writes
// user_badges / user_degrees inside the caller's transaction (design §9).
package progression

import (
	"math"
	"regexp"
)

// CriterionType is api's CriterionType — a closed set of eight. A ninth would
// need a row in CRITERION_FACTS/TRIGGER_AFFECTS and an evaluation branch here,
// exactly as criteria.ts demands.
type CriterionType string

const (
	TypeLessonsCompleted CriterionType = "lessons_completed"
	TypeExercisesPassed  CriterionType = "exercises_passed"
	TypeCourseCompleted  CriterionType = "course_completed"
	TypeCoursesCompleted CriterionType = "courses_completed"
	TypeDegreeEarned     CriterionType = "degree_earned"
	TypeTrackScore       CriterionType = "track_score"
	TypeStreakDays       CriterionType = "streak_days"
	TypePerfectQuiz      CriterionType = "perfect_quiz"
)

// Trigger is api's Trigger — the event kinds a write can report.
type Trigger string

const (
	TriggerLessonCompleted   Trigger = "lesson_completed"
	TriggerExerciseSubmitted Trigger = "exercise_submitted"
	TriggerQuizAttempted     Trigger = "quiz_attempted"
	TriggerSubmissionGraded  Trigger = "submission_graded"
)

// Criterion is the parsed, discriminated criterion as one struct: each
// evaluate branch reads only the fields its type owns, exactly as the union's
// members do in TypeScript. Which fields are meaningful per type is what
// ParseCriterion enforces (schemas/badge.schema.json's criteria branches):
//
//	lessons_completed {count, course?}   exercises_passed  {count, course?}
//	course_completed  {course}           courses_completed {count}
//	degree_earned     {degree}           track_score       {track, min, course?}
//	streak_days       {days}             perfect_quiz      {count?, course?, lesson?}
type Criterion struct {
	Type   CriterionType
	Count  int     // required >=1; streak_days uses Days instead; perfect_quiz defaults to 1
	Days   int     // streak_days only — the schema's field is `days`
	Course *string // lessons_completed / exercises_passed / track_score (optional)
	Track  string  // track_score only
	Min    float64 // track_score only, 0-100
	Degree string  // degree_earned only
	Lesson *string // perfect_quiz only
}

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// isSlug: ajv {type: string, pattern}. A JSON null is NOT a slug.
func isSlug(v any) bool {
	s, ok := v.(string)
	return ok && slugPattern.MatchString(s)
}

// reqCount: the $defs/count branch — integer >= 1, REQUIRED (no default here;
// only perfect_quiz's optional count defaults).
func reqCount(m map[string]any) (int, bool) {
	n, ok := optCount(m, false)
	return n, ok
}

func optCount(m map[string]any, hasDefault bool) (int, bool) {
	raw, present := m["count"]
	if !present {
		return b2i(hasDefault), hasDefault // perfect_quiz defaults to 1; absent elsewhere is invalid
	}
	f, ok := raw.(float64)
	if !ok || f != math.Trunc(f) || f < 1 {
		return 0, false
	}
	return int(f), true
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// onlyKeys: additionalProperties:false — every key must be in the branch's
// property set (the `type` const is checked by the caller's dispatch).
func onlyKeys(m map[string]any, allowed ...string) bool {
	for k := range m {
		if k == "type" {
			continue
		}
		found := false
		for _, a := range allowed {
			if k == a {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// ParseCriterion is criteria.ts's parseCriterion — validateBadgeCriteria(value)
// via ajv, oneOf over the schema branches with additionalProperties:false on
// each. Null for anything the vocabulary does not accept: an unparseable row
// is never satisfied and never shown, never a 500 (criteria.ts's header).
func ParseCriterion(value any) *Criterion {
	m, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	t, isStr := m["type"].(string)
	if !isStr {
		return nil
	}

	switch CriterionType(t) {
	case TypeLessonsCompleted:
		count, ok := reqCount(m)
		if !ok || !onlyKeys(m, "count", "course") {
			return nil
		}
		course, ok := optSlugP(m, "course")
		if !ok {
			return nil
		}
		return &Criterion{Type: TypeLessonsCompleted, Count: count, Course: course}

	case TypeExercisesPassed:
		count, ok := reqCount(m)
		if !ok || !onlyKeys(m, "count", "course") {
			return nil
		}
		course, ok := optSlugP(m, "course")
		if !ok {
			return nil
		}
		return &Criterion{Type: TypeExercisesPassed, Count: count, Course: course}

	case TypeCourseCompleted:
		if !isSlug(m["course"]) || !onlyKeys(m, "course") {
			return nil
		}
		course := m["course"].(string)
		return &Criterion{Type: TypeCourseCompleted, Course: &course}

	case TypeCoursesCompleted:
		count, ok := reqCount(m)
		if !ok || !onlyKeys(m, "count") {
			return nil
		}
		return &Criterion{Type: TypeCoursesCompleted, Count: count}

	case TypeDegreeEarned:
		if !isSlug(m["degree"]) || !onlyKeys(m, "degree") {
			return nil
		}
		return &Criterion{Type: TypeDegreeEarned, Degree: m["degree"].(string)}

	case TypeTrackScore:
		if !isSlug(m["track"]) {
			return nil
		}
		minV, ok := m["min"].(float64)
		if !ok || minV < 0 || minV > 100 {
			return nil
		}
		course, ok := optSlugP(m, "course")
		if !ok || !onlyKeys(m, "track", "min", "course") {
			return nil
		}
		return &Criterion{Type: TypeTrackScore, Track: m["track"].(string), Min: minV, Course: course}

	case TypeStreakDays:
		raw, present := m["days"]
		f, isNum := raw.(float64)
		if !present || !isNum || f != math.Trunc(f) || f < 1 || !onlyKeys(m, "days") {
			return nil
		}
		return &Criterion{Type: TypeStreakDays, Days: int(f)}

	case TypePerfectQuiz:
		count, ok := optCount(m, true) // count?: default 1
		if !ok {
			return nil
		}
		course, ok := optSlugP(m, "course")
		if !ok {
			return nil
		}
		lesson, ok := optSlugP(m, "lesson")
		if !ok || !onlyKeys(m, "count", "course", "lesson") {
			return nil
		}
		return &Criterion{Type: TypePerfectQuiz, Count: count, Course: course, Lesson: lesson}
	}
	return nil
}

// optSlugP: an optional slug property. Absent is fine; present must be a
// string matching the slug pattern (ajv would reject null).
func optSlugP(m map[string]any, key string) (*string, bool) {
	raw, present := m[key]
	if !present {
		return nil, true
	}
	if !isSlug(raw) {
		return nil, false
	}
	s := raw.(string)
	return &s, true
}

// FactKey mirrors criteria.ts's FactKey — five loadable bundles.
type FactKey string

const (
	FactCourseProgress FactKey = "courseProgress"
	FactDegrees        FactKey = "degrees"
	FactTrackScores    FactKey = "trackScores"
	FactStreak         FactKey = "streak"
	FactPerfectQuizzes FactKey = "perfectQuizzes"
)

// CRITERION_FACTS: which bundle each criterion type reads. A type with no
// entry loads nothing and can never be satisfied.
var criterionFacts = map[CriterionType][]FactKey{
	TypeLessonsCompleted: {FactCourseProgress},
	TypeExercisesPassed:  {FactCourseProgress},
	TypeCourseCompleted:  {FactCourseProgress},
	TypeCoursesCompleted: {FactCourseProgress},
	TypeDegreeEarned:     {FactDegrees},
	TypeTrackScore:       {FactTrackScores},
	TypeStreakDays:       {FactStreak},
	TypePerfectQuiz:      {FactPerfectQuizzes},
}

// FactsNeededFor is criteria.ts's factsNeededFor — the union of bundles a
// candidate set reads.
func FactsNeededFor(criteria []*Criterion) map[FactKey]bool {
	need := map[FactKey]bool{}
	for _, c := range criteria {
		if c == nil {
			continue
		}
		for _, f := range criterionFacts[c.Type] {
			need[f] = true
		}
	}
	return need
}

// TRIGGER_AFFECTS: the matrix design §9.3 asks for — a write only evaluates
// what it could actually have moved. exercise_submitted deliberately lacks
// track_score (rubric points arrive at grading, not submission) and
// submission_graded lacks streak_days (a teacher's queue must not land a
// badge in a student's lap). An absent trigger evaluates nothing: safe.
var triggerAffectsMap = map[Trigger][]CriterionType{
	TriggerLessonCompleted: {
		TypeLessonsCompleted, TypeCourseCompleted, TypeCoursesCompleted,
		TypeDegreeEarned, TypeStreakDays,
	},
	TriggerExerciseSubmitted: {
		TypeLessonsCompleted, TypeExercisesPassed, TypeCourseCompleted,
		TypeCoursesCompleted, TypeDegreeEarned, TypeStreakDays,
	},
	TriggerQuizAttempted: {
		TypeLessonsCompleted, TypeCourseCompleted, TypeCoursesCompleted,
		TypeDegreeEarned, TypePerfectQuiz, TypeStreakDays, TypeTrackScore,
	},
	TriggerSubmissionGraded: {TypeTrackScore},
}

// TriggerAffects is criteria.ts's triggerAffects.
func TriggerAffects(t Trigger, c CriterionType) bool {
	for _, ct := range triggerAffectsMap[t] {
		if ct == c {
			return true
		}
	}
	return false
}
