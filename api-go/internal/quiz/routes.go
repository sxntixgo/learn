// Package quiz is the Go port of api/src/routes/quiz.ts: POST a graded answer
// sheet, get back per-question results, per-track scores and the pass/fail
// decision. Grading happens server-side against the lesson's STORED blocks —
// which carry `correct`, stripped from every content response — so this route
// reads the raw row on purpose; trusting the client's notion of a right answer
// is not available to it, exactly as in the TS original.
package quiz

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/auth"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// Register mounts the quiz scoring route. Declared in openapi/openapi.yaml as
// POST /courses/{courseSlug}/lessons/{lessonSlug}/quiz.
func Register(r *httpx.Router, pool *db.Pool, keys *auth.Keys) {
	r.POST("/api/v1/courses/:courseSlug/lessons/:lessonSlug/quiz", submitHandler(pool, keys))
}

func fail(w http.ResponseWriter, err error) {
	httpx.WriteError(w, httpx.NewFrameworkError(http.StatusInternalServerError, err.Error()))
}

// awardedNotice is the OpenAPI AwardNotice: what THIS request earned. Empty on
// the overwhelming majority of writes (progress.ts defines the same shape; a
// third copy lands in submissions).
type awardedNotice struct {
	Badges  []any `json:"badges"`
	Degrees []any `json:"degrees"`
}

func noAwards() awardedNotice {
	return awardedNotice{Badges: []any{}, Degrees: []any{}} // quiz.ts's noAwards()
}

// evaluateAndAward is the G5 hook: badges and degrees evaluated on the same
// transaction as the write that earned them, after that write — so a failed
// attempt (which still moves a track score) and a `perfect_quiz` retake can be
// seen. Until then it answers "nothing", which is what quiz.ts's noAwards()
// placeholder does today. Kept as a named function rather than inlined so G5
// replaces one call site per route instead of hunting for literals.
func evaluateAndAward(context.Context, pgx.Tx, string, string) awardedNotice {
	return noAwards()
}

type lessonRow struct {
	ID, Slug, Kind string
	Blocks         []byte
}

// fieldsOf is request.body ?? {} — the decoded JSON object, or nothing for an
// absent body or a non-object one (Fastify routes read properties of whatever
// survived parsing; a scalar body simply has none).
func fieldsOf(b httpx.Body) map[string]any {
	m, _ := b.Value.(map[string]any)
	return m
}

// findCourseId / findLiveLesson are quiz.ts's own two lookups — separate
// queries, so a wrong slug says WHICH one 404ed. The lesson lookup carries the
// same visibility rule as every other lesson-scoped route: neither the lesson
// nor its module archived.
func findCourseId(ctx context.Context, pool *db.Pool, courseSlug string) (string, error) {
	var id string
	err := pool.QueryRow(ctx, "select id from courses where slug = $1", courseSlug).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func findLiveLesson(ctx context.Context, pool *db.Pool, courseId, lessonSlug string) (*lessonRow, error) {
	var row lessonRow
	err := pool.QueryRow(ctx, `
    select l.id, l.slug, l.kind, l.blocks
      from lessons l
      join modules m on m.id = l.module_id
     where l.course_id = $1 and l.slug = $2 and l.archived_at is null and m.archived_at is null`,
		courseId, lessonSlug).Scan(&row.ID, &row.Slug, &row.Kind, &row.Blocks)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// submitResponse's field order IS the response's key order — quiz.ts builds
// this object literal in exactly this sequence and its test asserts
// Object.keys of it.
type submitResponse struct {
	Score       json.Number           `json:"score"`
	Passed      bool                  `json:"passed"`
	Pass        json.Number           `json:"pass"`
	Results     []quizResult          `json:"results"`
	TrackScores map[string]trackScore `json:"trackScores"`
	Attempt     attempt               `json:"attempt"`
	Awarded     awardedNotice         `json:"awarded"`
}

type attempt struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
}

func submitHandler(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, keys)
		courseSlug, lessonSlug := httpx.Param(r, "courseSlug"), httpx.Param(r, "lessonSlug")

		courseId, err := findCourseId(r.Context(), pool, courseSlug)
		if err != nil {
			fail(w, err)
			return
		}
		if courseId == "" {
			httpx.WriteMessage(w, http.StatusNotFound, "Course not found: "+courseSlug)
			return
		}

		lesson, err := findLiveLesson(r.Context(), pool, courseId, lessonSlug)
		if err != nil {
			fail(w, err)
			return
		}
		if lesson == nil {
			httpx.WriteMessage(w, http.StatusNotFound, "Lesson not found: "+lessonSlug)
			return
		}

		// Same SELF ownership context as lesson:progress:write — a quiz
		// attempt is about the actor's own record, nothing else.
		if !policy.Can(actor, "lesson:quiz:submit", policy.SelfContext(actor.ID)) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		// Design §9.1: quizzes are the only kind scored through this route; a
		// lesson/exercise reaching here is the wrong endpoint, not a broken
		// one — 409, mirror image of progress.ts's refusal.
		if lesson.Kind != "quiz" {
			httpx.WriteMessage(w, http.StatusConflict,
				`Only lessons of kind "quiz" can be scored through this endpoint; this lesson is kind "`+lesson.Kind+`".`)
			return
		}

		spec, err := findQuiz(lesson.Blocks)
		if err != nil {
			fail(w, err)
			return
		}
		if spec == nil {
			// Unreachable through validateBlocks; a defensive 422 beats a 500
			// if content and kind ever disagree.
			httpx.WriteMessage(w, http.StatusUnprocessableEntity,
				`Lesson "`+lessonSlug+`" has no quiz block to score against.`)
			return
		}

		body := fieldsOf(httpx.BodyOf(r))
		answers, ok := validateAndParseAnswers(body["answers"])
		if !ok {
			httpx.WriteMessage(w, http.StatusBadRequest,
				"answers must be an array of { questionIndex: number, choiceIndex: number }.")
			return
		}

		results := spec.score(answers)
		score := scoreOf(results)
		passed := score >= spec.passValue
		trackScores := trackScoresOf(results)

		tx, err := pool.Begin(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		defer tx.Rollback(r.Context()) // no-op after Commit

		// The attempt row is written for EVERY submission, passed or not: it
		// is the raw signal later phases use. answers stores RESULTS — the
		// graded sheet, key order included — as jsonb text (::jsonb cast).
		resultsJSON, err := json.Marshal(results)
		if err != nil {
			fail(w, err)
			return
		}
		trackScoresJSON, err := json.Marshal(trackScores)
		if err != nil {
			fail(w, err)
			return
		}

		var attemptID string
		var createdAt time.Time
		err = tx.QueryRow(r.Context(), `
      insert into quiz_attempts (user_id, lesson_id, score, passed, answers, track_scores)
      values ($1, $2, $3, $4, $5::jsonb, $6::jsonb)
      returning id, created_at`,
			actor.ID, lesson.ID, score, passed, string(resultsJSON), string(trackScoresJSON)).
			Scan(&attemptID, &createdAt)
		if err != nil {
			fail(w, err)
			return
		}

		if passed {
			// Same idempotence technique as progress.ts: read the current
			// state BEFORE writing (for update), so a retake that passes again
			// sees wasComplete = true and emits no second event — completion
			// is recorded once (§9.1) while retaking is always allowed.
			var existing *string
			err = tx.QueryRow(r.Context(),
				"select state from lesson_progress where user_id = $1 and lesson_id = $2 for update",
				actor.ID, lesson.ID).Scan(&existing)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				fail(w, err)
				return
			}
			wasComplete := existing != nil && *existing == "complete"

			if _, err = tx.Exec(r.Context(), `
        insert into lesson_progress (user_id, lesson_id, state, completed_at, updated_at)
        values ($1, $2, 'complete', now(), now())
        on conflict (user_id, lesson_id) do update set
          state = 'complete',
          completed_at = coalesce(lesson_progress.completed_at, now()),
          updated_at = now()`,
				actor.ID, lesson.ID); err != nil {
				fail(w, err)
				return
			}

			if !wasComplete {
				meta, err := json.Marshal(struct {
					Score       json.Number           `json:"score"`
					TrackScores map[string]trackScore `json:"trackScores"`
				}{scoreNumber(score), trackScores})
				if err != nil {
					fail(w, err)
					return
				}
				if _, err = tx.Exec(r.Context(), `
          insert into activity_events (user_id, type, course_id, lesson_id, meta)
          values ($1, 'quiz_passed', $2, $3, $4::jsonb)`,
					actor.ID, courseId, lesson.ID, string(meta)); err != nil {
					fail(w, err)
					return
				}
			}
		}

		// EVERY attempt, passing or not (criteria.ts's `quiz_attempted` row):
		// a failed attempt still moves a track score and a retake that finally
		// scores 100 % earns a `perfect_quiz` badge without completing
		// anything — becameComplete would miss both. The attempt row above is
		// already written on this transaction, so the facts below include it.
		awarded := evaluateAndAward(r.Context(), tx, actor.ID, "quiz_attempted")

		if err := tx.Commit(r.Context()); err != nil {
			fail(w, err)
			return
		}

		httpx.WriteJSON(w, http.StatusOK, submitResponse{
			Score:       scoreNumber(score),
			Passed:      passed,
			Pass:        spec.pass,
			Results:     results,
			TrackScores: trackScores,
			Attempt:     attempt{ID: attemptID, CreatedAt: createdAt},
			Awarded:     awarded,
		})
	}
}

// scoreNumber renders a Go float the way JSON.stringify prints a JS number —
// shortest round-trip decimal. json.Number keeps that text verbatim through
// WriteJSON: 2/3 → 0.6666666666666666, 1 → 1, exactly like Node's output.
func scoreNumber(f float64) json.Number {
	return json.Number(strconv.FormatFloat(f, 'f', -1, 64))
}
