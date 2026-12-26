package progression

import (
	"context"
	"time"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/profiles"
)

// The learner facts a criterion is evaluated against — progression/facts.ts.
// Every query runs on the CALLER'S Querier, inside the caller's open
// transaction, so it sees the progress row the triggering write just made;
// passing the pool instead would award every badge one write late. Archived
// lessons and modules are excluded everywhere, matching every other progress
// query in the codebase.

// CourseProgressFact is one course's completion state for this learner.
type CourseProgressFact struct {
	CourseSlug         string
	TotalLessons       int // 0 means an empty (or fully archived) course
	CompletedLessons   int
	CompletedExercises int // of those, kind = 'exercise' (design §9.1: complete on submit)
}

// PerfectQuizFact is one quiz the learner scored 100 % on at least once.
type PerfectQuizFact struct {
	CourseSlug string
	LessonSlug string
}

// TrackTally is one (course, track) bucket of measured result, from one source.
type TrackTally struct {
	CourseSlug string
	Track      string
	Earned     float64
	Possible   float64
}

// PooledTrack is a pooled bucket of both sources, keyed course + "\n" + track.
type PooledTrack = TrackTally

// LearnerFacts mirrors api's LearnerFacts; bundles a pass did not ask for
// keep the all-empty values, so a mis-wired CRITERION_FACTS row produces a
// badge that does not fire rather than one that fires wrongly.
type LearnerFacts struct {
	CourseProgress []CourseProgressFact
	Degrees        map[string]bool // slugs in user_degrees
	TrackScores    map[string]PooledTrack
	CurrentStreak  int
	PerfectQuizzes []PerfectQuizFact
}

func emptyFacts() LearnerFacts {
	return LearnerFacts{
		CourseProgress: []CourseProgressFact{},
		Degrees:        map[string]bool{},
		TrackScores:    map[string]PooledTrack{},
		CurrentStreak:  0,
		PerfectQuizzes: []PerfectQuizFact{},
	}
}

// CompletedCoursesOf is completedCoursesOf — the input degrees are decided
// from (design §9.2). totalLessons > 0 is load-bearing: 0 of 0 is
// arithmetically "all of them", and without the guard archiving a course's
// last lesson would award its degree to everyone who ever touched it.
func CompletedCoursesOf(facts LearnerFacts) map[string]bool {
	done := map[string]bool{}
	for _, c := range facts.CourseProgress {
		if c.TotalLessons > 0 && c.CompletedLessons >= c.TotalLessons {
			done[c.CourseSlug] = true
		}
	}
	return done
}

const qCourseProgress = `select c.slug                                                        as course_slug,
       count(*)                                                      as total_lessons,
       count(*) filter (where lp.state = 'complete')                 as completed_lessons,
       count(*) filter (where lp.state = 'complete'
                          and l.kind = 'exercise')                   as completed_exercises
  from courses c
  join lessons l on l.course_id = c.id
  join modules m on m.id = l.module_id
  left join lesson_progress lp on lp.lesson_id = l.id and lp.user_id = $1
 where l.archived_at is null and m.archived_at is null
 group by c.slug`

const qDegrees = `select d.slug from user_degrees ud join degrees d on d.id = ud.degree_id where ud.user_id = $1`

// The quiz half of a track score: the LATEST attempt per lesson (distinct on,
// id desc tiebreak so two identical reads cannot disagree), expanded out of
// track_scores into one (course, track) tally each.
const qQuizTallies = `with latest as (
   select distinct on (qa.lesson_id) qa.lesson_id, qa.track_scores
     from quiz_attempts qa
    where qa.user_id = $1
    order by qa.lesson_id, qa.created_at desc, qa.id desc
 )
 select c.slug                                          as course_slug,
        ts.key                                          as track,
        sum(coalesce((ts.value ->> 'correct')::numeric, 0)) as earned,
        sum(coalesce((ts.value ->> 'total')::numeric, 0))   as possible
   from latest
   join lessons l on l.id = latest.lesson_id
   join modules m on m.id = l.module_id
   join courses c on c.id = l.course_id
  cross join lateral jsonb_each(latest.track_scores) as ts(key, value)
  where l.archived_at is null and m.archived_at is null
  group by c.slug, ts.key`

// The rubric half: every scored criterion carrying a track, on a RETURNED
// submission (track-score.ts's rule 2).
const qRubricTallies = `select c.slug        as course_slug,
       rs.track      as track,
       sum(rs.points) as earned,
       sum(rs.max)    as possible
  from rubric_scores rs
  join exercise_submissions es on es.id = rs.submission_id
  join lessons l on l.id = es.lesson_id
  join modules m on m.id = l.module_id
  join courses c on c.id = l.course_id
 where es.user_id = $1
   and es.status = 'returned'
   and rs.track is not null
   and l.archived_at is null and m.archived_at is null
 group by c.slug, rs.track`

// Quizzes scored 100 %, as DISTINCT LESSONS: retakes mean counting attempts
// would give a badge for persistence rather than for the different perfect
// quizzes it names.
const qPerfectQuizzes = `select distinct c.slug as course_slug, l.slug as lesson_slug
   from quiz_attempts qa
   join lessons l on l.id = qa.lesson_id
   join modules m on m.id = l.module_id
   join courses c on c.id = l.course_id
  where qa.user_id = $1
    and qa.score = 1
    and l.archived_at is null and m.archived_at is null`

func loadTallies(ctx context.Context, q db.Querier, sql, userId string) ([]TrackTally, error) {
	rows, err := q.Query(ctx, sql, userId)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrackTally
	for rows.Next() {
		var t TrackTally
		// numeric sums scan into float64 through pgx's numeric codec.
		if err := rows.Scan(&t.CourseSlug, &t.Track, &t.Earned, &t.Possible); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// PoolTrackTallies pools quiz and rubric tallies into one bucket per
// (course, track): earned = Σ quiz correct + Σ rubric points, possible the
// same over maxima — sum of points over sum of maxima, so "possible" does the
// weighting between sources rather than an arbitrary 50/50 split.
func PoolTrackTallies(quiz, rubric []TrackTally) map[string]PooledTrack {
	pooled := map[string]PooledTrack{}
	add := func(tallies []TrackTally) {
		for _, t := range tallies {
			k := t.CourseSlug + "\n" + t.Track
			b, ok := pooled[k]
			if !ok {
				b = PooledTrack{CourseSlug: t.CourseSlug, Track: t.Track}
			}
			b.Earned += t.Earned
			b.Possible += t.Possible
			pooled[k] = b
		}
	}
	add(quiz)
	add(rubric)
	return pooled
}

// TrackScore is track-score.ts's TrackScore: percent is nil — NOT 0 — when
// nothing has been measured; zero would be a real score of 0 %. A min: 0
// badge must not fire for a learner who never answered a question.
type TrackScore struct {
	Earned   float64
	Possible float64
	Percent  *float64
}

// TrackScoreOf is track-score.ts's trackScoreOf: without a course, buckets
// from every course declaring that track key pool together (track keys are
// course-local).
func TrackScoreOf(pooled map[string]PooledTrack, track string, course *string) TrackScore {
	var earned, possible float64
	for _, b := range pooled {
		if b.Track != track {
			continue
		}
		if course != nil && b.CourseSlug != *course {
			continue
		}
		earned += b.Earned
		possible += b.Possible
	}
	ts := TrackScore{Earned: earned, Possible: possible}
	if possible != 0 {
		p := earned / possible * 100
		ts.Percent = &p
	}
	return ts
}

// LoadFacts loads exactly the bundles in `needed`, on q — which must be the
// transaction that just wrote the progress being evaluated. Sequential, as in
// facts.ts: one connection cannot run two statements at once anyway.
func LoadFacts(ctx context.Context, q db.Querier, userId string, needed map[FactKey]bool) (LearnerFacts, error) {
	facts := emptyFacts()

	if needed[FactCourseProgress] {
		rows, err := q.Query(ctx, qCourseProgress, userId)
		if err != nil {
			return facts, err
		}
		for rows.Next() {
			var f CourseProgressFact
			if err := rows.Scan(&f.CourseSlug, &f.TotalLessons, &f.CompletedLessons, &f.CompletedExercises); err != nil {
				rows.Close()
				return facts, err
			}
			facts.CourseProgress = append(facts.CourseProgress, f)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return facts, err
		}
		rows.Close()
	}

	if needed[FactDegrees] {
		rows, err := q.Query(ctx, qDegrees, userId)
		if err != nil {
			return facts, err
		}
		for rows.Next() {
			var slug string
			if err := rows.Scan(&slug); err != nil {
				rows.Close()
				return facts, err
			}
			facts.Degrees[slug] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return facts, err
		}
		rows.Close()
	}

	if needed[FactTrackScores] {
		quiz, err := loadTallies(ctx, q, qQuizTallies, userId)
		if err != nil {
			return facts, err
		}
		rubric, err := loadTallies(ctx, q, qRubricTallies, userId)
		if err != nil {
			return facts, err
		}
		facts.TrackScores = PoolTrackTallies(quiz, rubric)
	}

	if needed[FactStreak] {
		// The learner's own IANA timezone; Phase 3's streak logic is REUSED
		// (profiles.LoadStreaks), not reimplemented in SQL — one answer to
		// what a "day" is (design §10, §15).
		var timezone *string
		err := q.QueryRow(ctx, `select timezone from users where id = $1`, userId).Scan(&timezone)
		if err != nil {
			return facts, err
		}
		tz := "UTC"
		if timezone != nil && *timezone != "" {
			tz = *timezone
		}
		current, _, err := profiles.LoadStreaks(ctx, q, userId, tz, time.Now().UTC())
		if err != nil {
			return facts, err
		}
		facts.CurrentStreak = current
	}

	if needed[FactPerfectQuizzes] {
		rows, err := q.Query(ctx, qPerfectQuizzes, userId)
		if err != nil {
			return facts, err
		}
		for rows.Next() {
			var f PerfectQuizFact
			if err := rows.Scan(&f.CourseSlug, &f.LessonSlug); err != nil {
				rows.Close()
				return facts, err
			}
			facts.PerfectQuizzes = append(facts.PerfectQuizzes, f)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return facts, err
		}
		rows.Close()
	}

	return facts, nil
}
