package progression

import "math"

// The per-type evaluator (design §9.3) — evaluate.ts. One pure function per
// criterion type, returning a scalar progress PAIR and deriving `satisfied`
// from the same raw value: what stops the progress bar on /me/badges and the
// award ever disagreeing.

// Evaluation is api's Evaluation (CriterionProgress + satisfied). Current and
// Target are float64 because track_score criteria carry a percentage: min(90,
// 87.23…) is fractional in JS too, and Go's JSON prints integral values as
// "90" exactly like Number does.
type Evaluation struct {
	Current   float64 `json:"current"` // clamped to at most Target
	Target    float64 `json:"target"`
	Percent   int     `json:"percent"` // whole percentage 0-100
	Unit      string  `json:"unit"`
	Satisfied bool    `json:"satisfied"` // dropped by views.ts on purpose
}

// progress builds an evaluation from a RAW (unclamped) current value.
// Satisfaction is decided from the raw value before clamping — clamping is
// presentation. JS Math.round rounds half up; Go's math.Round does too, and
// every input here is nonnegative.
func progress(rawCurrent float64, target float64, unit string, satisfied *bool) Evaluation {
	current := math.Min(rawCurrent, target)
	ratio := 1.0
	if target > 0 {
		ratio = current / target
	}
	p := int(math.Round(ratio * 100))
	if p < 0 {
		p = 0
	}
	if p > 100 {
		p = 100
	}
	sat := rawCurrent >= target
	if satisfied != nil {
		sat = *satisfied
	}
	return Evaluation{Current: current, Target: target, Percent: p, Unit: unit, Satisfied: sat}
}

// isCourseComplete: totalLessons > 0 is load-bearing — 0 of 0 is
// arithmetically "all of them", and archiving a course's last lesson must not
// award its completion badge to everyone enrolled (design §9.3 gives no way
// to take that back).
func isCourseComplete(fact CourseProgressFact) bool {
	return fact.TotalLessons > 0 && fact.CompletedLessons >= fact.TotalLessons
}

func coursesMatching(facts LearnerFacts, course *string) []CourseProgressFact {
	if course == nil {
		return facts.CourseProgress
	}
	var out []CourseProgressFact
	for _, c := range facts.CourseProgress {
		if c.CourseSlug == *course {
			out = append(out, c)
		}
	}
	return out
}

// EvaluateCriterion is evaluate.ts's evaluateCriterion.
func EvaluateCriterion(criterion *Criterion, facts LearnerFacts) Evaluation {
	switch criterion.Type {
	case TypeLessonsCompleted:
		sum := 0
		for _, c := range coursesMatching(facts, criterion.Course) {
			sum += c.CompletedLessons
		}
		return progress(float64(sum), float64(criterion.Count), "lessons", nil)

	case TypeExercisesPassed:
		sum := 0
		for _, c := range coursesMatching(facts, criterion.Course) {
			sum += c.CompletedExercises
		}
		return progress(float64(sum), float64(criterion.Count), "exercises", nil)

	case TypeCourseCompleted:
		done := 0
		for _, c := range facts.CourseProgress {
			if criterion.Course != nil && c.CourseSlug == *criterion.Course {
				if isCourseComplete(c) {
					done = 1
				}
				break // find(): the first match decides, complete or not
			}
		}
		return progress(float64(done), 1, "courses", nil)

	case TypeCoursesCompleted:
		n := 0
		for _, c := range facts.CourseProgress {
			if isCourseComplete(c) {
				n++
			}
		}
		return progress(float64(n), float64(criterion.Count), "courses", nil)

	case TypeDegreeEarned:
		done := 0
		if facts.Degrees[criterion.Degree] {
			done = 1
		}
		return progress(float64(done), 1, "degrees", nil)

	case TypeTrackScore:
		// `min` is a PERCENTAGE and an unmeasured track scores null, so
		// satisfied is explicit: rawCurrent >= target would fire a min: 0 badge
		// for a learner who never answered a question.
		ts := TrackScoreOf(facts.TrackScores, criterion.Track, criterion.Course)
		sat := ts.Percent != nil && *ts.Percent >= criterion.Min
		raw := 0.0
		if ts.Percent != nil {
			raw = *ts.Percent
		}
		return progress(raw, criterion.Min, "percent", &sat)

	case TypeStreakDays:
		return progress(float64(facts.CurrentStreak), float64(criterion.Days), "days", nil)

	case TypePerfectQuiz:
		n := 0
		for _, q := range facts.PerfectQuizzes {
			if criterion.Course != nil && q.CourseSlug != *criterion.Course {
				continue
			}
			if criterion.Lesson != nil && q.LessonSlug != *criterion.Lesson {
				continue
			}
			n++
		}
		return progress(float64(n), float64(criterion.Count), "quizzes", nil) // count defaulted to 1 at parse
	}
	// Unreachable: ParseCriterion only produces the eight types above.
	return Evaluation{}
}
