package progression

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// learner is one learner in a transaction that is never committed: a course of
// three lessons (one of them an exercise, one a quiz) and every kind of badge.
type learner struct {
	t  *testing.T
	tx pgx.Tx
	id string
}

func newLearner(t *testing.T) learner {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx); _ = conn.Close(ctx) })
	l := learner{t: t, tx: tx}
	for _, clear := range []string{"badges", "degrees"} { // only this test's own, for this transaction
		l.exec("delete from " + clear)
	}
	l.id = l.one("insert into users (timezone) values ('America/Denver') returning id")
	l.exec(`with c as (insert into courses (slug, title) values ('award-knots', 'Knots') returning id),
	             m as (insert into modules (course_id, key, title) select id, 'basics', 'Basics' from c returning id, course_id)
	        insert into lessons (course_id, module_id, lesson_key, slug, title, kind, source_path, content_hash, blocks)
	        select course_id, id, k, k, k, kind, k, k, '[]' from m, (values ('read', 'lesson'), ('do', 'exercise'), ('quiz', 'quiz')) as x(k, kind)`)
	l.exec("insert into degrees (slug, title, required_slugs) values ('sailor', 'Sailor', '{award-knots}'), ('far', 'Far', '{award-knots,elsewhere}')")
	for slug, criteria := range map[string]string{
		"one-lesson":   `{"type":"lessons_completed","count":1}`,
		"one-exercise": `{"type":"exercises_passed","count":1,"course":"award-knots"}`,
		"the-course":   `{"type":"course_completed","course":"award-knots"}`,
		"any-course":   `{"type":"courses_completed","count":1}`,
		"a-degree":     `{"type":"degree_earned","degree":"sailor"}`,
		"good-at-rope": `{"type":"track_score","track":"rope","min":70}`,
		"two-days":     `{"type":"streak_days","days":2}`,
		"perfect":      `{"type":"perfect_quiz"}`,
		"broken":       `{"type":"wishful"}`,
	} {
		l.exec("insert into badges (slug, title, source, criteria) values ($1, $1, 'admin', $2::jsonb)", slug, criteria)
	}
	return l
}

func (l learner) exec(sql string, args ...any) {
	l.t.Helper()
	if _, err := l.tx.Exec(context.Background(), sql, args...); err != nil {
		l.t.Fatalf("%s: %v", sql, err)
	}
}

func (l learner) one(sql string, args ...any) string {
	l.t.Helper()
	var v string
	if err := l.tx.QueryRow(context.Background(), sql, args...).Scan(&v); err != nil {
		l.t.Fatal(err)
	}
	return v
}

func (l learner) completes(lesson string) {
	l.t.Helper()
	l.exec("insert into lesson_progress (user_id, lesson_id, state, completed_at) select $1, id, 'complete', now() from lessons where slug = $2 and source_path = $2", l.id, lesson)
}

func (l learner) quiz(score float64, tracks string) {
	l.t.Helper()
	l.exec(`insert into quiz_attempts (user_id, lesson_id, score, passed, track_scores, created_at)
	        select $1, id, $2, true, $3::jsonb, clock_timestamp() from lessons where slug = 'quiz' and source_path = 'quiz'`, l.id, score, tracks)
}

// earns evaluates after an event and requires exactly these awards.
func (l learner) earns(event Trigger, badges, degrees []string) {
	l.t.Helper()
	notice, err := EvaluateAndAward(context.Background(), l.tx, l.id, event)
	if err != nil {
		l.t.Fatal(err)
	}
	slugs := func(awards []Award) []string {
		out := []string{}
		for _, a := range awards {
			out = append(out, a.Slug)
		}
		slices.Sort(out)
		return out
	}
	if got := slugs(notice.Badges); !slices.Equal(got, badges) {
		l.t.Errorf("%s earned badges %v, want %v", event, got, badges)
	}
	if got := slugs(notice.Degrees); !slices.Equal(got, degrees) {
		l.t.Errorf("%s earned degrees %v, want %v", event, got, degrees)
	}
}

func TestEveryBadgeIsEarnedOnceByWhatItAsksFor(t *testing.T) {
	l := newLearner(t)
	none := []string{}
	l.earns(TriggerLessonCompleted, none, none)

	l.completes("read")
	l.earns(TriggerLessonCompleted, []string{"one-lesson"}, none)
	l.earns(TriggerLessonCompleted, none, none) // once

	l.completes("do")
	l.earns(TriggerExerciseSubmitted, []string{"one-exercise"}, none)

	// 6 of 10 on the track: not enough, until a graded exercise brings 10 of 10.
	l.quiz(0.6, `{"rope":{"correct":6,"total":10}}`)
	l.earns(TriggerQuizAttempted, none, none)
	l.exec(`with s as (insert into exercise_submissions (user_id, lesson_id, status, snapshot, snapshot_hash, submitted_at, returned_at)
	          select $1, id, 'returned', '{}', 'x', now(), now() from lessons where slug = 'do' and source_path = 'do' returning id)
	        insert into rubric_scores (submission_id, criterion, points, max, track) select id, 'Neat', 10, 10, 'rope' from s`, l.id)
	l.earns(TriggerSubmissionGraded, []string{"good-at-rope"}, none)

	l.quiz(1, `{"rope":{"correct":10,"total":10}}`)
	l.earns(TriggerQuizAttempted, []string{"perfect"}, none)

	// The last lesson finishes the course, the degree it is all of, and the badge for that degree.
	l.completes("quiz")
	l.earns(TriggerLessonCompleted, []string{"a-degree", "any-course", "the-course"}, []string{"sailor"})

	for _, days := range []int{0, 1} {
		l.exec("insert into activity_events (user_id, type, occurred_at) values ($1, 'lesson_completed', $2)", l.id, time.Now().AddDate(0, 0, -days))
	}
	l.earns(TriggerLessonCompleted, []string{"two-days"}, none)

	if n := l.one("select count(*)::text from activity_events where user_id = $1 and type in ('badge_awarded', 'degree_earned')", l.id); n != "9" {
		t.Errorf("%s awards in the activity, want 9", n)
	}
	badges, err := ListBadgeProgress(context.Background(), l.tx, l.id)
	if err != nil || len(badges) != 8 { // the broken one is left out
		t.Fatalf("%d badges shown (%v), want 8", len(badges), err)
	}
	for _, b := range badges {
		if !b.Earned || b.Progress.Percent != 100 {
			t.Errorf("%s: earned %v at %d%%", b.Slug, b.Earned, b.Progress.Percent)
		}
	}
	degrees, err := ListDegreeProgress(context.Background(), l.tx, l.id)
	if err != nil || len(degrees) != 2 {
		t.Fatalf("%d degrees shown (%v), want 2", len(degrees), err)
	}
}

// What somebody else's repository declares is neither shown nor earned until
// a course of that repository is shared.
func TestBadgesOfARepositoryNeedACourseOfIt(t *testing.T) {
	l := newLearner(t)
	l.exec("delete from badges")
	l.exec("delete from degrees")
	repo := l.one("insert into content_repos (url) values ('https://git.example/award') returning id")
	l.exec("insert into badges (slug, title, source, criteria, repo_id) values ('theirs', 'Theirs', 'git', '{\"type\":\"lessons_completed\",\"count\":1}', $1)", repo)
	l.exec("insert into degrees (slug, title, required_slugs, repo_id) values ('theirs', 'Theirs', '{award-knots}', $1)", repo)
	l.exec("update courses set repo_id = $1 where slug = 'award-knots'", repo)
	for _, lesson := range []string{"read", "do", "quiz"} {
		l.completes(lesson)
	}
	shown := func() int {
		t.Helper()
		badges, err := ListBadgeProgress(context.Background(), l.tx, l.id)
		if err != nil {
			t.Fatal(err)
		}
		degrees, err := ListDegreeProgress(context.Background(), l.tx, l.id)
		if err != nil {
			t.Fatal(err)
		}
		return len(badges) + len(degrees)
	}

	l.earns(TriggerLessonCompleted, []string{}, []string{})
	if n := shown(); n != 0 {
		t.Errorf("%d shown before the course is shared, want none", n)
	}
	l.exec("insert into enrollments (user_id, course_id) select $1, id from courses where slug = 'award-knots'", l.id)
	if n := shown(); n != 2 {
		t.Errorf("%d shown once it is shared, want both", n)
	}
	l.earns(TriggerLessonCompleted, []string{"theirs"}, []string{"theirs"})
	l.exec("update enrollments set status = 'withdrawn' where user_id = $1", l.id)
	if n := shown(); n != 2 {
		t.Errorf("%d shown after leaving, want what was earned", n)
	}
}
