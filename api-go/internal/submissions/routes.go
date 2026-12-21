// Package submissions is the Go port of the retired Node implementation: the
// student's half (read / save a draft / hand it in) and the teacher's half
// (view one student's submission, grade it, work the queue). Design §9.4's
// rule everything below serves: "Submissions snapshot the block content as
// presented, and annotations anchor to the snapshot — never to the live
// lesson." Grading is an ADDITIVE layer on the same rows (rubric scores
// upsert, annotations only ever insert).
package submissions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/sxntixgo/learn/api-go/internal/auth"
	"github.com/sxntixgo/learn/api-go/internal/content"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
	"github.com/sxntixgo/learn/api-go/internal/progression"
)

// Sanity bounds on user input (submissions.ts's module constants). A
// submission is a code review, not a data store.
const (
	maxAnnotations = 500
	maxBodyLength  = 10_000 // JS body.length semantics — see httpx.UTF16Len
)

// Register mounts the exercise-submission + grading routes. Declared in
// openapi/openapi.yaml under /courses/{courseSlug}/lessons/{lessonSlug}/* and
// /grading/queue.
func Register(r *httpx.Router, pool *db.Pool, keys *auth.Keys) {
	r.GET("/api/v1/courses/:courseSlug/lessons/:lessonSlug/submission", getSelfHandler(pool, keys))
	r.PUT("/api/v1/courses/:courseSlug/lessons/:lessonSlug/submission", putDraftHandler(pool, keys))
	r.POST("/api/v1/courses/:courseSlug/lessons/:lessonSlug/submission/submit", submitHandler(pool, keys))
	r.GET("/api/v1/courses/:courseSlug/lessons/:lessonSlug/submissions/:userId", teacherGetHandler(pool, keys))
	r.POST("/api/v1/courses/:courseSlug/lessons/:lessonSlug/submissions/:userId/grade", gradeHandler(pool, keys))
	r.GET("/api/v1/grading/queue", queueHandler(pool, keys))
}

func fail(w http.ResponseWriter, err error) {
	httpx.WriteError(w, httpx.NewFrameworkError(http.StatusInternalServerError, err.Error()))
}

// awardedNotice is the OpenAPI AwardNotice (the shape progress.ts, quiz.ts and
// submissions.ts all return); noAwards is "nothing was earned".
type awardedNotice = progression.Notice

func noAwards() awardedNotice { return progression.NoAwards() }

// querier lets the child-row loaders run on the pool (plain reads) or on a tx
// (inside a write), exactly as submissions.ts passes Pool | PoolClient.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// ── resolution ───────────────────────────────────────────────────────────

type resolvedLesson struct {
	courseID string
	ownerID  *string // nil for a public course; policy reads that as "no owner"
	lesson   string
	slug     string
	kind     string
	blocks   []byte // raw jsonb text — the snapshot is taken from it
}

// resolveLesson: findCourse then findLiveLesson, or the reply to send instead.
// Shared by all six routes so they cannot drift apart on what "this lesson is
// reachable" means (same two-query shape as quiz.ts, so a wrong slug says
// WHICH one 404ed). A miss becomes lookupFailure — the route replies with a
// PLAIN {message} body (TS: reply.code(err.code).send({ message })), unlike a
// database error, which throws and gets Fastify's full error envelope.
type lookupFailure struct {
	status  int
	message string
}

func resolveLesson(ctx context.Context, pool *db.Pool, courseSlug, lessonSlug string) (*resolvedLesson, *lookupFailure, error) {
	var courseID string
	var owner pgtype.Text
	err := pool.QueryRow(ctx, "select id, owner_id from courses where slug = $1", courseSlug).Scan(&courseID, &owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, &lookupFailure{http.StatusNotFound, "Course not found: " + courseSlug}, nil
	}
	if err != nil {
		return nil, nil, err
	}

	out := &resolvedLesson{courseID: courseID}
	if owner.Valid {
		out.ownerID = &owner.String
	}
	err = pool.QueryRow(ctx, `
    select l.id, l.slug, l.kind, l.blocks
      from lessons l
      join modules m on m.id = l.module_id
     where l.course_id = $1 and l.slug = $2 and l.archived_at is null and m.archived_at is null`,
		courseID, lessonSlug).Scan(&out.lesson, &out.slug, &out.kind, &out.blocks)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, &lookupFailure{http.StatusNotFound, "Lesson not found: " + lessonSlug}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return out, nil, nil
}

// wrongKind is one rule per lesson kind (design §9.1): anything but exercise
// here is the caller at the wrong endpoint — 409.
func wrongKind(kind string) string {
	if kind == "exercise" {
		return ""
	}
	return `Only lessons of kind "exercise" have submissions; this lesson is kind "` + kind + `".`
}

// notEnrolled: the save/submit cells are student SELF, so policy alone lets any
// logged-in student write work on a course they never joined. Design §9.4 scopes
// exercise work to learners of the course, and enrolment is a fact about the
// CALLER the matrix cannot express — checked here after policy with the same
// `status = 'active'` reading courses detail uses (invited/withdrawn are not
// active). Anonymous actors never reach it: dSelf denies them at Can().
func notEnrolled(ctx context.Context, pool *db.Pool, actorID, courseID string) (bool, error) {
	var enrolled bool
	err := pool.QueryRow(ctx, `
      select exists(
         select 1 from enrollments where user_id = $1 and course_id = $2 and status = 'active'
       ) as exists`, actorID, courseID).Scan(&enrolled)
	return !enrolled, err
}

// ── rows ─────────────────────────────────────────────────────────────────

// submissionColumns is SUBMISSION_COLUMNS, verbatim.
const submissionColumns = `id, status, snapshot, snapshot_hash, submitted_at, returned_at, created_at, updated_at`

// storedSubmission: a row of exercise_submissions. snapshot keeps the jsonb
// TEXT — responses re-emit it byte for byte and creation hashes exactly the
// bytes inserted.
type storedSubmission struct {
	id          string
	status      string
	snapshot    json.RawMessage
	hash        string
	submittedAt *time.Time
	returnedAt  *time.Time
	createdAt   time.Time
	updatedAt   time.Time
}

func scanSubmission(row pgx.Row) (*storedSubmission, error) {
	var s storedSubmission
	err := row.Scan(&s.id, &s.status, &s.snapshot, &s.hash, &s.submittedAt, &s.returnedAt, &s.createdAt, &s.updatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// lockSubmission: `user_id = $1 and lesson_id = $2` is the only way this table
// is ever read here — for the student routes user_id is the ACTOR's own id (so
// "a student reaches only their own submission" lives in the SQL, not just the
// policy call), and the teacher routes pass the named student with a
// submission:grade check above it. FOR UPDATE holds the row for the whole
// transaction.
func lockSubmission(ctx context.Context, tx pgx.Tx, userID, lessonID string) (*storedSubmission, error) {
	return scanSubmission(tx.QueryRow(ctx,
		`select `+submissionColumns+` from exercise_submissions where user_id = $1 and lesson_id = $2 for update`,
		userID, lessonID))
}

// createSubmission freezes the snapshot from the lesson AS PRESENTED —
// content.StripQuizAnswers is this codebase's presentBlocks — and happens
// exactly once per submission. The hash names those exact bytes; migration
// 0011's annotation FK points at them.
func createSubmission(ctx context.Context, tx pgx.Tx, userID string, lesson *resolvedLesson) (*storedSubmission, error) {
	presented, err := content.StripQuizAnswers(lesson.blocks)
	if err != nil {
		return nil, err
	}
	snapshotJSON, err := json.Marshal(presented) // not json.Marshal(raw): see content pkg note
	if err != nil {
		return nil, err
	}
	s, err := scanSubmission(tx.QueryRow(ctx,
		`insert into exercise_submissions (user_id, lesson_id, status, snapshot, snapshot_hash)
     values ($1, $2, 'draft', $3::jsonb, $4)
     returning `+submissionColumns,
		userID, lesson.lesson, string(snapshotJSON), hashSnapshot(snapshotJSON)))
	return s, err
}

func hashSnapshot(snapshot []byte) string {
	sum := sha256.Sum256(snapshot)
	return hex.EncodeToString(sum[:])
}

type storedAnnotation struct {
	id         string
	blockIndex int32
	startLine  int32
	endLine    int32
	body       string
	track      *string
	parentID   *string
	// NULL after the author's account is deleted (annotations.author_id is
	// on delete set null — migration 0018): the feedback stays, attribution
	// goes. Nullable here means "scans without erroring", nothing else.
	authorID  *string
	createdAt time.Time
}

// loadAnnotations: the teacher sees replies and all; ordering is by ANCHOR,
// then arrival (the client groups replies under their parent).
func loadAnnotations(ctx context.Context, q querier, submissionID string) ([]storedAnnotation, error) {
	rows, err := q.Query(ctx, `select id, block_index, start_line, end_line, body, track, parent_id, author_id, created_at
    from annotations where submission_id = $1
    order by block_index, start_line, end_line, created_at, id`, submissionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []storedAnnotation{}
	for rows.Next() {
		var a storedAnnotation
		if err := rows.Scan(&a.id, &a.blockIndex, &a.startLine, &a.endLine, &a.body, &a.track, &a.parentID, &a.authorID, &a.createdAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

type storedRubricScore struct {
	id        string
	criterion string
	points    string // numeric arrives as text (no pg type parser in TS either); Number() happens at serialize time
	max       string
	track     *string
	scoredBy  *string // set null when the grader's account is deleted (0018)
	createdAt time.Time
	updatedAt time.Time
}

func loadRubricScores(ctx context.Context, q querier, submissionID string) ([]storedRubricScore, error) {
	rows, err := q.Query(ctx, `select id, criterion, points, max, track, scored_by, created_at, updated_at
    from rubric_scores where submission_id = $1 order by criterion`, submissionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []storedRubricScore{}
	for rows.Next() {
		var s storedRubricScore
		if err := rows.Scan(&s.id, &s.criterion, &s.points, &s.max, &s.track, &s.scoredBy, &s.createdAt, &s.updatedAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ── serialize ────────────────────────────────────────────────────────────

// serializePayload's field order IS the wire key order (submissions.ts's
// serialize builds this literal in exactly this sequence and its test asserts
// Object.keys of it). Awarded is a pointer so "only submit sends it" is an
// omitted key, not a null.
type serializePayload struct {
	Awarded      *awardedNotice   `json:"awarded,omitempty"`
	ID           string           `json:"id"`
	LessonSlug   string           `json:"lessonSlug"`
	Status       string           `json:"status"`
	Snapshot     json.RawMessage  `json:"snapshot"`
	SnapshotHash string           `json:"snapshotHash"`
	Annotations  []annotationWire `json:"annotations"`
	RubricScores []rubricWire     `json:"rubricScores"`
	SubmittedAt  *time.Time       `json:"submittedAt"`
	ReturnedAt   *time.Time       `json:"returnedAt"`
	CreatedAt    time.Time        `json:"createdAt"`
	UpdatedAt    time.Time        `json:"updatedAt"`
}

type annotationWire struct {
	ID         string    `json:"id"`
	BlockIndex int32     `json:"blockIndex"`
	StartLine  int32     `json:"startLine"`
	EndLine    int32     `json:"endLine"`
	Body       string    `json:"body"`
	Track      *string   `json:"track"`
	ParentID   *string   `json:"parentId"`
	AuthorID   *string   `json:"authorId"`
	CreatedAt  time.Time `json:"createdAt"`
}

type rubricWire struct {
	ID        string      `json:"id"`
	Criterion string      `json:"criterion"`
	Points    json.Number `json:"points"`
	Max       json.Number `json:"max"`
	Track     *string     `json:"track"`
	ScoredBy  *string     `json:"scoredBy"`
	CreatedAt time.Time   `json:"createdAt"`
	UpdatedAt time.Time   `json:"updatedAt"`
}

func serialize(lessonSlug string, row *storedSubmission, annotations []storedAnnotation, rubricScores []storedRubricScore, awarded *awardedNotice) serializePayload {
	out := serializePayload{
		Awarded:      awarded,
		ID:           row.id,
		LessonSlug:   lessonSlug,
		Status:       row.status,
		Snapshot:     row.snapshot,
		SnapshotHash: row.hash,
		Annotations:  make([]annotationWire, 0, len(annotations)),
		RubricScores: make([]rubricWire, 0, len(rubricScores)),
		SubmittedAt:  row.submittedAt,
		ReturnedAt:   row.returnedAt,
		CreatedAt:    row.createdAt,
		UpdatedAt:    row.updatedAt,
	}
	for _, a := range annotations {
		out.Annotations = append(out.Annotations, annotationWire{
			ID: a.id, BlockIndex: a.blockIndex, StartLine: a.startLine, EndLine: a.endLine,
			Body: a.body, Track: a.track, ParentID: a.parentID, AuthorID: a.authorID, CreatedAt: a.createdAt,
		})
	}
	for _, s := range rubricScores {
		out.RubricScores = append(out.RubricScores, rubricWire{
			ID: s.id, Criterion: s.criterion, Points: jsNumber(s.points), Max: jsNumber(s.max),
			Track: s.track, ScoredBy: s.scoredBy, CreatedAt: s.createdAt, UpdatedAt: s.updatedAt,
		})
	}
	return out
}

// ── shape validation ─────────────────────────────────────────────────────
//
// Every message below is quoted verbatim by e2e-api/submissions.test.ts, so
// the validators are ports of submissions.ts's down to punctuation. Bodies
// decode through httpx.ParseBody with UseNumber, so a JSON number arrives as
// json.Number and "typeof x === 'number'" becomes a json.Number check.

type annotationInput struct { // AnnotationInput — the student's shape
	blockIndex float64
	startLine  float64
	endLine    float64
	body       string
	track      *string
}

// gradeAnnotationInput — a reply (parentID set) carries no anchor of its own;
// the anchor fields below are meaningless then, as in TS.
type gradeAnnotationInput struct {
	parentID   *string
	blockIndex float64
	startLine  float64
	endLine    float64
	body       string
	track      *string
}

type rubricScoreInput struct {
	criterion string
	points    float64
}

// jsIsInteger is Number.isInteger: a JSON number whose value has no fractional
// part. Inf/NaN ("1e999") are not integers; non-numbers never are.
func jsIsInteger(v any) (float64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(n.String(), 64)
	if err != nil || math.IsInf(f, 0) {
		return 0, false
	}
	return f, f == math.Trunc(f)
}

// jsFinite is typeof === "number" && Number.isFinite.
func jsFinite(v any) (float64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(n.String(), 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return 0, false
	}
	return f, true
}

func jsNum(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// jsNumber re-emits a numeric column's text the way serialize's Number() does
// (progress.ts established this for track scores: pg hands numbers over as
// strings and the wire must carry JS formatting).
func jsNumber(text string) json.Number {
	if f, err := strconv.ParseFloat(text, 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
		return json.Number(jsNum(f))
	}
	return json.Number(text)
}

func trimJS(s string) string { return strings.TrimSpace(s) }

// inputError: shape validation for a save-draft's annotations, before any
// database work. Anchors are checked separately against the snapshot.
func inputError(value any) string {
	items, ok := value.([]any)
	if !ok {
		return "annotations must be an array of { blockIndex, startLine, endLine, body }."
	}
	if len(items) > maxAnnotations {
		return "A submission may carry at most " + strconv.Itoa(maxAnnotations) + " annotations."
	}

	for i, raw := range items {
		obj, ok := raw.(map[string]any)
		if !ok {
			return "annotations[" + strconv.Itoa(i) + "] must be an object."
		}
		blockIndex, okBlock := jsIsInteger(obj["blockIndex"])
		if !okBlock || blockIndex < 0 {
			return "annotations[" + strconv.Itoa(i) + "].blockIndex must be a non-negative integer."
		}
		startLine, okStart := jsIsInteger(obj["startLine"])
		if !okStart || startLine < 1 {
			return "annotations[" + strconv.Itoa(i) + "].startLine must be an integer of at least 1."
		}
		endLine, okEnd := jsIsInteger(obj["endLine"])
		if !okEnd || endLine < 1 {
			return "annotations[" + strconv.Itoa(i) + "].endLine must be an integer of at least 1."
		}
		// Refused, never reordered: a backwards range is a caller bug, and
		// swapping the ends would anchor the comment to a span nobody chose.
		if endLine < startLine {
			return "annotations[" + strconv.Itoa(i) + "]: endLine (" + jsNum(endLine) + ") is before startLine (" + jsNum(startLine) + ")."
		}
		body, okBody := obj["body"].(string)
		if !okBody || trimJS(body) == "" {
			return "annotations[" + strconv.Itoa(i) + "].body must be a non-empty string."
		}
		if httpx.UTF16Len(body) > maxBodyLength {
			return "annotations[" + strconv.Itoa(i) + "].body exceeds " + strconv.Itoa(maxBodyLength) + " characters."
		}
		if msg := trackError(obj, i); msg != "" {
			return msg
		}
	}
	return ""
}

// trackError is the shared `track !== undefined && track !== null && (typeof
// track !== 'string' || track.trim() === ”)` clause.
func trackError(obj map[string]any, i int) string {
	raw, present := obj["track"]
	if !present || raw == nil {
		return ""
	}
	track, ok := raw.(string)
	if !ok || trimJS(track) == "" {
		return "annotations[" + strconv.Itoa(i) + "].track must be a non-empty string when present."
	}
	return ""
}

func normalizeInput(value any) []annotationInput {
	items, _ := value.([]any)
	out := make([]annotationInput, 0, len(items))
	for _, raw := range items {
		obj, ok := raw.(map[string]any)
		if !ok {
			continue // unreachable after inputError
		}
		blockIndex, _ := jsIsInteger(obj["blockIndex"])
		startLine, _ := jsIsInteger(obj["startLine"])
		endLine, _ := jsIsInteger(obj["endLine"])
		body, _ := obj["body"].(string)
		out = append(out, annotationInput{
			blockIndex: blockIndex, startLine: startLine, endLine: endLine,
			body: trimJS(body), track: normalizeTrack(obj["track"]),
		})
	}
	return out
}

func normalizeTrack(raw any) *string {
	if s, ok := raw.(string); ok && trimJS(s) != "" {
		t := trimJS(s)
		return &t
	}
	return nil
}

// THE ANCHOR CHECK. Every annotation must land on a real code block of THE
// SNAPSHOT, within its real line count — against the snapshot and never the
// lesson, which is what makes an anchor stable for the life of the submission.
// Out of range is refused, not clamped.
func anchorError(blocks []any, annotations []anchor) string {
	for i, a := range annotations {
		var block map[string]any
		idx := int(a.blockIndex)
		if idx >= 0 && idx < len(blocks) {
			block, _ = blocks[idx].(map[string]any)
		}
		source, isSource := "", false
		if block != nil && block["type"] == "code" {
			source, isSource = block["source"].(string)
		}
		if !isSource {
			return "annotations[" + strconv.Itoa(i) + "]: block " + jsNum(a.blockIndex) +
				" of this submission is not an annotatable code block."
		}
		lines := codeLineCount(source)
		if a.endLine > float64(lines) {
			return "annotations[" + strconv.Itoa(i) + "]: lines " + jsNum(a.startLine) + "-" + jsNum(a.endLine) +
				" fall outside block " + jsNum(a.blockIndex) + ", which has " + strconv.Itoa(lines) + " lines."
		}
	}
	return ""
}

type anchor struct{ blockIndex, startLine, endLine float64 }

func anchorsOfStudent(annotations []annotationInput) []anchor {
	out := make([]anchor, 0, len(annotations))
	for _, a := range annotations {
		out = append(out, anchor{a.blockIndex, a.startLine, a.endLine})
	}
	return out
}

// codeLineCount counts source lines the way spa/src/lib/annotations.ts does —
// a trailing newline does not add a line (shiki emits a final empty span; the
// web splitter drops it).
func codeLineCount(source string) int {
	lines := strings.Split(source, "\n")
	if len(lines) > 1 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return max(1, len(lines))
}

// snapshotBlocks parses a jsonb array defensively: anything this function does
// not recognise means "no blocks", never a 500 (the snapshot is unknown off
// jsonb — same posture as presentBlocks).
func snapshotBlocks(raw json.RawMessage) []any {
	var out []any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

// rubricScoreInputError: shape validation for a grade call's rubricScores.
// Semantics (does this criterion exist, is points within range) happen in
// matchRubricScores against the snapshot.
func rubricScoreInputError(value any) string {
	items, ok := value.([]any)
	if !ok {
		return "rubricScores must be an array of { criterion, points }."
	}
	for i, raw := range items {
		obj, ok := raw.(map[string]any)
		if !ok {
			return "rubricScores[" + strconv.Itoa(i) + "] must be an object."
		}
		criterion, isStr := obj["criterion"].(string)
		if !isStr || trimJS(criterion) == "" {
			return "rubricScores[" + strconv.Itoa(i) + "].criterion must be a non-empty string."
		}
		points, okPoints := jsFinite(obj["points"])
		if !okPoints || points < 0 {
			return "rubricScores[" + strconv.Itoa(i) + "].points must be a non-negative number."
		}
	}
	return ""
}

func normalizeRubricScoreInput(value any) []rubricScoreInput {
	items, _ := value.([]any)
	out := make([]rubricScoreInput, 0, len(items))
	for _, raw := range items {
		obj, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		criterion, _ := obj["criterion"].(string)
		points, _ := jsFinite(obj["points"])
		out = append(out, rubricScoreInput{criterion: trimJS(criterion), points: points})
	}
	return out
}

// gradeAnnotationInputError mirrors inputError for a grade call, but a reply
// (parentId set) must NOT carry an anchor — refused rather than silently
// ignored, so a caller never believes it chose an anchor that was discarded.
func gradeAnnotationInputError(value any) string {
	items, ok := value.([]any)
	if !ok {
		return "annotations must be an array of { parentId?, blockIndex?, startLine?, endLine?, body, track? }."
	}
	if len(items) > maxAnnotations {
		return "A single grade call may add at most " + strconv.Itoa(maxAnnotations) + " annotations."
	}

	for i, raw := range items {
		obj, ok := raw.(map[string]any)
		if !ok {
			return "annotations[" + strconv.Itoa(i) + "] must be an object."
		}
		at := strconv.Itoa(i)
		parentID, isStr := obj["parentId"].(string)
		hasParent := false
		if rawParent, present := obj["parentId"]; present && rawParent != nil {
			if !isStr || trimJS(parentID) == "" {
				return "annotations[" + at + "].parentId must be a string or null."
			}
			hasParent = true
		}

		if hasParent {
			_, hasBlock := obj["blockIndex"]
			_, hasStart := obj["startLine"]
			_, hasEnd := obj["endLine"]
			if hasBlock || hasStart || hasEnd {
				return "annotations[" + at + "] is a reply (parentId set) — blockIndex/startLine/endLine are derived from the annotation it replies to and must not be sent."
			}
		} else {
			blockIndex, okBlock := jsIsInteger(obj["blockIndex"])
			if !okBlock || blockIndex < 0 {
				return "annotations[" + at + "].blockIndex must be a non-negative integer (required on a top-level annotation)."
			}
			startLine, okStart := jsIsInteger(obj["startLine"])
			if !okStart || startLine < 1 {
				return "annotations[" + at + "].startLine must be an integer of at least 1."
			}
			endLine, okEnd := jsIsInteger(obj["endLine"])
			if !okEnd || endLine < 1 {
				return "annotations[" + at + "].endLine must be an integer of at least 1."
			}
			if endLine < startLine {
				return "annotations[" + at + "]: endLine (" + jsNum(endLine) + ") is before startLine (" + jsNum(startLine) + ")."
			}
		}

		body, okBody := obj["body"].(string)
		if !okBody || trimJS(body) == "" {
			return "annotations[" + at + "].body must be a non-empty string."
		}
		if httpx.UTF16Len(body) > maxBodyLength {
			return "annotations[" + at + "].body exceeds " + strconv.Itoa(maxBodyLength) + " characters."
		}
		if msg := trackError(obj, i); msg != "" {
			return msg
		}
	}
	return ""
}

func normalizeGradeAnnotationInput(value any) []gradeAnnotationInput {
	items, _ := value.([]any)
	out := make([]gradeAnnotationInput, 0, len(items))
	for _, raw := range items {
		obj, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		var parentID *string
		if s, isStr := obj["parentId"].(string); isStr && trimJS(s) != "" {
			t := trimJS(s)
			parentID = &t
		}
		blockIndex, _ := jsIsInteger(obj["blockIndex"])
		startLine, _ := jsIsInteger(obj["startLine"])
		endLine, _ := jsIsInteger(obj["endLine"])
		body, _ := obj["body"].(string)
		out = append(out, gradeAnnotationInput{
			parentID: parentID, blockIndex: blockIndex, startLine: startLine, endLine: endLine,
			body: trimJS(body), track: normalizeTrack(obj["track"]),
		})
	}
	return out
}

// rubricCriteriaOf: the criteria declared on THIS submission, read from its
// frozen snapshot — never the live lesson. Defensive like presentBlocks: an
// unrecognised shape means "no rubric", not a 500. The first rubric block with
// array criteria wins, exactly as in TS.
type rubricCriterion struct {
	name  string
	max   float64
	track *string
}

func rubricCriteriaOf(snapshot json.RawMessage) []rubricCriterion {
	for _, block := range snapshotBlocks(snapshot) {
		b, ok := block.(map[string]any)
		if !ok || b["type"] != "rubric" {
			continue
		}
		criteria, ok := b["criteria"].([]any)
		if !ok {
			continue
		}
		out := make([]rubricCriterion, 0, len(criteria))
		for _, c := range criteria {
			cm, ok := c.(map[string]any)
			if !ok {
				continue
			}
			maxRaw, maxPresent := cm["max"]
			nameRaw, namePresent := cm["name"]
			out = append(out, rubricCriterion{
				name:  jsString(nameRaw, namePresent),
				max:   jsNumberOrNaN(maxRaw, maxPresent),
				track: stringOrNil(cm["track"]),
			})
		}
		return out
	}
	return nil
}

func stringOrNil(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

// jsString is String(x) over a parsed JSON scalar (names interpolated into
// messages). An absent key is undefined in TS and prints "undefined"; objects/
// arrays stringify via their JSON text — never produced by real rubrics,
// covered anyway rather than panicking.
func jsString(v any, present bool) string {
	if !present {
		return "undefined"
	}
	switch x := v.(type) {
	case nil:
		return "null" // a MISSING key is undefined in TS; callers check presence first
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case json.Number:
		if f, err := strconv.ParseFloat(x.String(), 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
			return jsNum(f)
		}
		return x.String()
	default:
		raw, _ := json.Marshal(v)
		return string(raw)
	}
}

// jsNumberOrNaN is Number(x): an ABSENT key (undefined in TS) is NaN, a JSON
// null is 0. Comparisons against a NaN max are false in Go exactly as in JS,
// which reproduces matchRubricScores' range check for malformed criteria with
// no special cases. (Rubric content is schema-validated upstream; the exotic
// branches exist so a hand-edited row cannot 500.)
func jsNumberOrNaN(v any, present bool) float64 {
	if !present {
		return math.NaN()
	}
	switch x := v.(type) {
	case nil:
		return 0 // Number(null) === 0
	case string:
		t := strings.TrimSpace(x)
		if t == "" {
			return 0 // Number("") === 0
		}
		f, err := strconv.ParseFloat(t, 64)
		if err != nil && f != math.Inf(1) && f != math.Inf(-1) { // "1e999" → +Inf in JS too (ErrRange keeps ±Inf)
			return math.NaN()
		}
		return f
	case bool:
		if x {
			return 1
		}
		return 0
	case json.Number:
		f, _ := strconv.ParseFloat(x.String(), 64) // valid JSON parses; overflow yields ±Inf like JS
		return f
	case float64:
		// snapshotBlocks decodes jsonb with plain Unmarshal (like JSON.parse),
		// so a stored rubric's "max" arrives here as float64, not json.Number.
		return x
	default:
		return math.NaN()
	}
}

// matchRubricScores matches a grade call's scores against the exercise's
// declared criteria — every one scored EXACTLY once, no extras. max/track come
// from the criterion definition, never the caller.
type matchedRubricScore struct {
	criterion string
	points    float64
	max       float64
	track     *string
}

func matchRubricScores(criteria []rubricCriterion, inputs []rubricScoreInput) ([]matchedRubricScore, string) {
	if len(criteria) == 0 {
		if len(inputs) > 0 {
			return nil, "This exercise has no rubric block; rubricScores must be empty."
		}
		return []matchedRubricScore{}, ""
	}

	byName := map[string]rubricCriterion{}
	for _, c := range criteria {
		if _, dup := byName[c.name]; !dup {
			byName[c.name] = c
		}
	}
	seen := map[string]bool{}
	rows := []matchedRubricScore{}

	for _, input := range inputs {
		def, ok := byName[input.criterion]
		if !ok {
			names := make([]string, 0, len(criteria))
			for _, c := range criteria {
				names = append(names, c.name)
			}
			return nil, "rubricScores: \"" + input.criterion + "\" is not a criterion declared on this exercise (declared: " + strings.Join(names, ", ") + ")."
		}
		if seen[input.criterion] {
			return nil, "rubricScores: \"" + input.criterion + "\" is scored twice in the same request."
		}
		seen[input.criterion] = true
		if input.points > def.max {
			return nil, "rubricScores: \"" + input.criterion + "\" must score between 0 and " + jsNum(def.max) + ", got " + jsNum(input.points) + "."
		}
		rows = append(rows, matchedRubricScore{criterion: def.name, points: input.points, max: def.max, track: def.track})
	}

	if len(seen) != len(criteria) {
		var missing []string
		for _, c := range criteria {
			if !seen[c.name] {
				missing = append(missing, c.name)
			}
		}
		return nil, "rubricScores must cover every declared criterion; missing: " + strings.Join(missing, ", ") + "."
	}
	return rows, ""
}

// ── student routes ───────────────────────────────────────────────────────

// GET — the actor's own submission. "You have not started this exercise" is a
// 404 on the SUBMISSION (the web client maps it to null), never an empty
// object.
func getSelfHandler(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, keys)
		courseSlug, lessonSlug := httpx.Param(r, "courseSlug"), httpx.Param(r, "lessonSlug")

		resolved, nf, err := resolveLesson(r.Context(), pool, courseSlug, lessonSlug)
		if err != nil {
			fail(w, err)
			return
		}
		if nf != nil {
			httpx.WriteMessage(w, nf.status, nf.message)
			return
		}

		// Same SELF ownership context as lesson:progress:write — a submission
		// is about the actor's own work. A teacher reads a student's through
		// submission:grade below, which is OWN_COURSE-scoped.
		if !policy.Can(actor, "lesson:exercise:read", policy.SelfContext(actor.ID)) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		submission, err := scanSubmission(pool.QueryRow(r.Context(),
			`select `+submissionColumns+` from exercise_submissions where user_id = $1 and lesson_id = $2`,
			actor.ID, resolved.lesson))
		if err != nil {
			fail(w, err)
			return
		}
		if submission == nil {
			httpx.WriteMessage(w, http.StatusNotFound, "No submission yet for lesson: "+lessonSlug)
			return
		}

		annotations, err := loadAnnotations(r.Context(), pool, submission.id)
		if err != nil {
			fail(w, err)
			return
		}
		rubricScores, err := loadRubricScores(r.Context(), pool, submission.id)
		if err != nil {
			fail(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, serialize(resolved.slug, submission, annotations, rubricScores, nil))
	}
}

// replaceAnnotations: a draft is the current state of the student's work, not
// an append log, so a save replaces the set wholesale. snapshot_hash comes from
// the submission row rather than anything the caller supplied — migration
// 0011's composite FK makes an annotation name THE snapshot it was written
// against, and that name must come from the snapshot itself.
func replaceAnnotations(ctx context.Context, tx pgx.Tx, submission *storedSubmission, authorID string, annotations []annotationInput) error {
	if _, err := tx.Exec(ctx, "delete from annotations where submission_id = $1", submission.id); err != nil {
		return err
	}
	for _, a := range annotations {
		if _, err := tx.Exec(ctx, `insert into annotations
         (submission_id, snapshot_hash, author_id, block_index, start_line, end_line, body, track)
       values ($1, $2, $3, $4, $5, $6, $7, $8)`,
			submission.id, submission.hash, authorID, int(a.blockIndex), int(a.startLine), int(a.endLine), a.body, a.track); err != nil {
			return err
		}
	}
	return nil
}

// PUT — save a draft.
func putDraftHandler(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, keys)
		courseSlug, lessonSlug := httpx.Param(r, "courseSlug"), httpx.Param(r, "lessonSlug")

		resolved, nf, err := resolveLesson(r.Context(), pool, courseSlug, lessonSlug)
		if err != nil {
			fail(w, err)
			return
		}
		if nf != nil {
			httpx.WriteMessage(w, nf.status, nf.message)
			return
		}
		if !policy.Can(actor, "lesson:exercise:save", policy.SelfContext(actor.ID)) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}
		if out, err := notEnrolled(r.Context(), pool, actor.ID, resolved.courseID); err != nil {
			fail(w, err)
			return
		} else if out {
			httpx.WriteMessage(w, http.StatusForbidden, "You are not enrolled in this course.")
			return
		}
		if msg := wrongKind(resolved.kind); msg != "" {
			httpx.WriteMessage(w, http.StatusConflict, msg)
			return
		}

		body := fieldsOf(httpx.BodyOf(r))
		if msg := inputError(body["annotations"]); msg != "" {
			httpx.WriteMessage(w, http.StatusBadRequest, msg)
			return
		}
		annotations := normalizeInput(body["annotations"])

		tx, err := pool.Begin(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		defer tx.Rollback(r.Context()) // no-op after Commit; covers every early return below

		submission, err := lockSubmission(r.Context(), tx, actor.ID, resolved.lesson)
		if err != nil {
			fail(w, err)
			return
		}

		// THE REFUSAL THAT MATTERS: a submitted or returned submission is
		// finished work — the student's, and by then possibly the teacher's
		// too. A draft save must not quietly become an edit of it. 409 with
		// the state named, never a silent no-op.
		if submission != nil && submission.status != "draft" {
			msg := "This submission has already been submitted; it can no longer be edited."
			if submission.status == "returned" {
				msg = "This submission has been graded and returned; it can no longer be edited."
			}
			httpx.WriteMessage(w, http.StatusConflict, msg)
			return
		}

		// The snapshot to validate against: the STORED one for an existing
		// draft (never re-read from the lesson — that is the whole rule), and
		// the lesson as presented only when there is nothing yet.
		snapshot := snapshotBlocks(submission.snapshotOrPresent(resolved))
		if msg := anchorError(snapshot, anchorsOfStudent(annotations)); msg != "" {
			// Rolls back before the row is created, so a rejected first save
			// leaves no half-started submission behind.
			httpx.WriteMessage(w, http.StatusBadRequest, msg)
			return
		}

		if submission == nil {
			submission, err = createSubmission(r.Context(), tx, actor.ID, resolved)
			if err != nil {
				fail(w, err)
				return
			}
		}

		if err := replaceAnnotations(r.Context(), tx, submission, actor.ID, annotations); err != nil {
			fail(w, err)
			return
		}
		saved, err := scanSubmission(tx.QueryRow(r.Context(),
			`update exercise_submissions set updated_at = now() where id = $1 returning `+submissionColumns,
			submission.id))
		if err != nil {
			fail(w, err)
			return
		}

		stored, err := loadAnnotations(r.Context(), tx, saved.id)
		if err != nil {
			fail(w, err)
			return
		}
		// A draft is never graded (grade 409s on status 'draft'), so this is
		// always empty here — loaded anyway so the response shape is identical
		// across every submission route.
		storedRubricScores, err := loadRubricScores(r.Context(), tx, saved.id)
		if err != nil {
			fail(w, err)
			return
		}

		if err := tx.Commit(r.Context()); err != nil {
			fail(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, serialize(resolved.slug, saved, stored, storedRubricScores, nil))
	}
}

// snapshotOrPresent is the PUT route's snapshot choice: the frozen bytes of an
// existing draft, else the lesson as presented.
func (s *storedSubmission) snapshotOrPresent(lesson *resolvedLesson) json.RawMessage {
	if s != nil {
		return s.snapshot
	}
	presented, err := content.StripQuizAnswers(lesson.blocks)
	if err != nil {
		return nil // defensive: an unparseable lesson means "no annotatable blocks"
	}
	return presented
}

// POST .../submission/submit — hand it in. Deliberately takes NO annotations:
// drafts are written through PUT, and keeping the two apart is what makes both
// "submitting is idempotent" and "a submitted submission cannot be edited by
// any request at all" provable at once.
func submitHandler(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, keys)
		courseSlug, lessonSlug := httpx.Param(r, "courseSlug"), httpx.Param(r, "lessonSlug")

		resolved, nf, err := resolveLesson(r.Context(), pool, courseSlug, lessonSlug)
		if err != nil {
			fail(w, err)
			return
		}
		if nf != nil {
			httpx.WriteMessage(w, nf.status, nf.message)
			return
		}
		if !policy.Can(actor, "lesson:exercise:submit", policy.SelfContext(actor.ID)) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}
		if out, err := notEnrolled(r.Context(), pool, actor.ID, resolved.courseID); err != nil {
			fail(w, err)
			return
		} else if out {
			httpx.WriteMessage(w, http.StatusForbidden, "You are not enrolled in this course.")
			return
		}
		if msg := wrongKind(resolved.kind); msg != "" {
			httpx.WriteMessage(w, http.StatusConflict, msg)
			return
		}

		tx, err := pool.Begin(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		defer tx.Rollback(r.Context()) // no-op after Commit

		// Lock-then-read, the same idempotence technique as progress.ts and
		// quiz.ts: the state is decided BEFORE the write, so a second submit
		// sees alreadySubmitted and emits no second event.
		submission, err := lockSubmission(r.Context(), tx, actor.ID, resolved.lesson)
		if err != nil {
			fail(w, err)
			return
		}
		if submission != nil && submission.status != "draft" {
			stored, err := loadAnnotations(r.Context(), tx, submission.id)
			if err != nil {
				fail(w, err)
				return
			}
			storedRubricScores, err := loadRubricScores(r.Context(), tx, submission.id)
			if err != nil {
				fail(w, err)
				return
			}
			if err := tx.Commit(r.Context()); err != nil {
				fail(w, err)
				return
			}
			// Nothing changed, so nothing was earned: a retried submit reports
			// no awards, exactly as it emits no second activity event.
			awarded := noAwards()
			httpx.WriteJSON(w, http.StatusOK, serialize(resolved.slug, submission, stored, storedRubricScores, &awarded))
			return
		}

		// Submitting an exercise never opened is legitimate — it may be
		// answered with no annotations at all — and still needs a snapshot of
		// what was on screen.
		if submission == nil {
			submission, err = createSubmission(r.Context(), tx, actor.ID, resolved)
			if err != nil {
				fail(w, err)
				return
			}
		}

		saved, err := scanSubmission(tx.QueryRow(r.Context(), `
        update exercise_submissions
            set status = 'submitted', submitted_at = now(), updated_at = now()
          where id = $1
      returning `+submissionColumns, submission.id))
		if err != nil {
			fail(w, err)
			return
		}

		// Design §9.1: an exercise completes on SUBMIT — not markable through
		// the progress route (which 409s a kind:"exercise" completion), and
		// not dependent on a teacher ever looking at it.
		if _, err := tx.Exec(r.Context(), `
        insert into lesson_progress (user_id, lesson_id, state, completed_at, updated_at)
        values ($1, $2, 'complete', now(), now())
        on conflict (user_id, lesson_id) do update set
          state = 'complete',
          completed_at = coalesce(lesson_progress.completed_at, now()),
          updated_at = now()`,
			actor.ID, resolved.lesson); err != nil {
			fail(w, err)
			return
		}

		meta, err := json.Marshal(struct {
			SubmissionID string `json:"submissionId"`
			SnapshotHash string `json:"snapshotHash"`
		}{saved.id, saved.hash})
		if err != nil {
			fail(w, err)
			return
		}
		if _, err := tx.Exec(r.Context(), `
          insert into activity_events (user_id, type, course_id, lesson_id, meta)
          values ($1, 'exercise_submitted', $2, $3, $4::jsonb)`,
			actor.ID, resolved.courseID, resolved.lesson, string(meta)); err != nil {
			fail(w, err)
			return
		}

		// §9.3's synchronous evaluation applies to this progress write: same
		// tx, after the lesson_progress row above, so the exercise just handed
		// in counts toward exercises_passed.
		awarded, err := progression.EvaluateAndAward(r.Context(), tx, actor.ID, progression.TriggerExerciseSubmitted)
		if err != nil {
			fail(w, err)
			return
		}

		stored, err := loadAnnotations(r.Context(), tx, saved.id)
		if err != nil {
			fail(w, err)
			return
		}
		storedRubricScores, err := loadRubricScores(r.Context(), tx, saved.id)
		if err != nil {
			fail(w, err)
			return
		}

		if err := tx.Commit(r.Context()); err != nil {
			fail(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, serialize(resolved.slug, saved, stored, storedRubricScores, &awarded))
	}
}

// ── teacher routes ───────────────────────────────────────────────────────

// courseContext is the OWN_COURSE resource both grading gates check: ownerId
// comes from courses.owner_id via resolveLesson.
func courseContext(ownerID *string) policy.Resource {
	return policy.Resource{Course: &policy.Course{OwnerID: ownerID}}
}

// GET .../submissions/:userId — a teacher's view of one student's submission.
func teacherGetHandler(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, keys)
		courseSlug, lessonSlug, userId := httpx.Param(r, "courseSlug"), httpx.Param(r, "lessonSlug"), httpx.Param(r, "userId")

		resolved, nf, err := resolveLesson(r.Context(), pool, courseSlug, lessonSlug)
		if err != nil {
			fail(w, err)
			return
		}
		if nf != nil {
			httpx.WriteMessage(w, nf.status, nf.message)
			return
		}

		// §9.4: "visible to ... teachers of the owning course". OWN_COURSE,
		// not a role check — lesson:exercise:read deliberately has no teacher
		// cell so this is the only door.
		if !policy.Can(actor, "submission:grade", courseContext(resolved.ownerID)) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}
		if msg := wrongKind(resolved.kind); msg != "" {
			httpx.WriteMessage(w, http.StatusConflict, msg)
			return
		}

		submission, err := scanSubmission(pool.QueryRow(r.Context(),
			`select `+submissionColumns+` from exercise_submissions where user_id = $1 and lesson_id = $2`,
			userId, resolved.lesson))
		if err != nil {
			fail(w, err)
			return
		}
		if submission == nil {
			httpx.WriteMessage(w, http.StatusNotFound, "No submission from this student for lesson: "+lessonSlug)
			return
		}

		annotations, err := loadAnnotations(r.Context(), pool, submission.id)
		if err != nil {
			fail(w, err)
			return
		}
		rubricScores, err := loadRubricScores(r.Context(), pool, submission.id)
		if err != nil {
			fail(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, serialize(resolved.slug, submission, annotations, rubricScores, nil))
	}
}

// gradeWrite is one annotation with its FINAL (parentId, anchor): a top-level
// row keeps what the caller sent; a reply's anchor comes from its parent.
type gradeWrite struct {
	parentID   *string
	blockIndex float64
	startLine  float64
	endLine    float64
	body       string
	track      *string
}

func anchorsOfGrade(writes []gradeWrite) []anchor {
	out := make([]anchor, 0, len(writes))
	for _, a := range writes {
		if a.parentID == nil {
			out = append(out, anchor{a.blockIndex, a.startLine, a.endLine})
		}
	}
	return out
}

// POST .../submissions/:userId/grade — score criteria and add annotations in
// one operation. Grading is an ADDITIVE layer: rubric scores upsert (0012's
// header justifies re-grading in place), annotations only ever INSERT, so a
// grade call can never edit or delete feedback already given — "the student
// cannot silently lose feedback they have read" holds by construction.
func gradeHandler(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, keys)
		courseSlug, lessonSlug, userId := httpx.Param(r, "courseSlug"), httpx.Param(r, "lessonSlug"), httpx.Param(r, "userId")

		resolved, nf, err := resolveLesson(r.Context(), pool, courseSlug, lessonSlug)
		if err != nil {
			fail(w, err)
			return
		}
		if nf != nil {
			httpx.WriteMessage(w, nf.status, nf.message)
			return
		}

		courseCtx := courseContext(resolved.ownerID)
		if !policy.Can(actor, "submission:grade", courseCtx) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		body := fieldsOf(httpx.BodyOf(r))

		// A second, narrower gate: MATRIX carries submission:grade and
		// rubric:score as two cells of the same row, deliberately checked
		// separately so a future TA with rubric:score but not submission:grade
		// needs no route change. Checked against the RAW body — all this needs
		// to know is "did the caller ask to score anything at all".
		rubricRaw := orEmptyArray(body["rubricScores"]) // body.rubricScores ?? []
		if arr, ok := rubricRaw.([]any); ok && len(arr) > 0 && !policy.Can(actor, "rubric:score", courseCtx) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		if msg := wrongKind(resolved.kind); msg != "" {
			httpx.WriteMessage(w, http.StatusConflict, msg)
			return
		}

		if msg := rubricScoreInputError(rubricRaw); msg != "" {
			httpx.WriteMessage(w, http.StatusBadRequest, msg)
			return
		}
		rubricInputs := normalizeRubricScoreInput(rubricRaw)

		annotationsRaw := orEmptyArray(body["annotations"]) // body.annotations ?? []
		if msg := gradeAnnotationInputError(annotationsRaw); msg != "" {
			httpx.WriteMessage(w, http.StatusBadRequest, msg)
			return
		}
		annotationInputs := normalizeGradeAnnotationInput(annotationsRaw)

		tx, err := pool.Begin(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		defer tx.Rollback(r.Context()) // no-op after Commit

		// The same lockSubmission the student routes use — it is generic on
		// whose (user_id, lesson_id) it locks, and a teacher grading is exactly
		// as much "the current state of this row" as a student's draft save.
		submission, err := lockSubmission(r.Context(), tx, userId, resolved.lesson)
		if err != nil {
			fail(w, err)
			return
		}
		if submission == nil {
			httpx.WriteMessage(w, http.StatusNotFound, "No submission from this student for lesson: "+lessonSlug)
			return
		}

		// §9.4's flow is submit -> grading queue -> returned. A draft is still
		// the student's private work in progress; there is nothing to grade
		// until it is handed in, so grading one is refused, not early-returned.
		if submission.status == "draft" {
			httpx.WriteMessage(w, http.StatusConflict,
				"This submission is still a draft; there is nothing to grade until the student submits it.")
			return
		}

		criteria := rubricCriteriaOf(submission.snapshot)
		matched, matchErr := matchRubricScores(criteria, rubricInputs)
		if matchErr != "" {
			httpx.WriteMessage(w, http.StatusBadRequest, matchErr)
			return
		}

		// Top-level annotations are validated against the snapshot with the
		// SAME anchorError the student's PUT uses — one rule for "does this
		// anchor exist", not two that could drift apart.
		if msg := anchorError(snapshotBlocks(submission.snapshot), anchorsOfGrade(topLevelWrites(annotationInputs))); msg != "" {
			httpx.WriteMessage(w, http.StatusBadRequest, msg)
			return
		}

		// Resolve every annotation to its final (parentId, anchor). The WHERE
		// clause below is the structural threading rule (Task B): a parentId
		// belonging to another submission simply is not found here — and 0011's
		// composite FK refuses it a second time at insert if this check were
		// ever bypassed.
		writes := make([]gradeWrite, 0, len(annotationInputs))
		for i, input := range annotationInputs {
			at := strconv.Itoa(i)
			if input.parentID == nil {
				writes = append(writes, gradeWrite{
					parentID: nil, blockIndex: input.blockIndex, startLine: input.startLine, endLine: input.endLine,
					body: input.body, track: input.track,
				})
				continue
			}

			var (
				parentID       string
				blockIndex     int32
				startLine      int32
				endLine        int32
				parentOfParent *string
			)
			err := tx.QueryRow(r.Context(), `select id, block_index, start_line, end_line, parent_id
               from annotations where id = $1 and submission_id = $2`,
				*input.parentID, submission.id).
				Scan(&parentID, &blockIndex, &startLine, &endLine, &parentOfParent)
			if errors.Is(err, pgx.ErrNoRows) {
				httpx.WriteMessage(w, http.StatusBadRequest,
					"annotations["+at+"].parentId does not name an existing annotation on this submission.")
				return
			}
			if err != nil {
				fail(w, err)
				return
			}
			// Threading is one level (Task B): refused, not flattened, so a
			// caller cannot believe it built a thread that does not exist.
			if parentOfParent != nil {
				httpx.WriteMessage(w, http.StatusBadRequest,
					"annotations["+at+"]: cannot reply to a reply — threading is one level.")
				return
			}

			writes = append(writes, gradeWrite{
				parentID: &parentID, blockIndex: float64(blockIndex), startLine: float64(startLine), endLine: float64(endLine),
				body: input.body, track: input.track,
			})
		}

		for _, row := range matched {
			if _, err := tx.Exec(r.Context(), `insert into rubric_scores (submission_id, criterion, points, max, track, scored_by)
             values ($1, $2, $3, $4, $5, $6)
             on conflict (submission_id, criterion) do update set
               points = excluded.points, max = excluded.max, track = excluded.track,
               scored_by = excluded.scored_by, updated_at = now()`,
				submission.id, row.criterion, row.points, row.max, row.track, actor.ID); err != nil {
				fail(w, err)
				return
			}
		}

		for _, row := range writes {
			if _, err := tx.Exec(r.Context(), `insert into annotations
               (submission_id, snapshot_hash, author_id, parent_id, block_index, start_line, end_line, body, track)
             values ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
				submission.id, submission.hash, actor.ID, row.parentID,
				int(row.blockIndex), int(row.startLine), int(row.endLine), row.body, row.track); err != nil {
				fail(w, err)
				return
			}
		}

		// THE RETURN FLOW. returned_at is stamped once — coalesce leaves a
		// prior value untouched, so a re-grade cannot pretend the feedback
		// arrived again — and status moves to 'returned' unconditionally
		// (idempotent). Whether THIS call returns it, decided from state read
		// before any write above, gates the activity event next.
		wasReturned := submission.status == "returned"
		saved, err := scanSubmission(tx.QueryRow(r.Context(), `
        update exercise_submissions
            set status = 'returned', returned_at = coalesce(returned_at, now()), updated_at = now()
          where id = $1
      returning `+submissionColumns, submission.id))
		if err != nil {
			fail(w, err)
			return
		}

		// Exactly one exercise_returned event per submission, ever. Owned by
		// the STUDENT (§10: "what tells a student their feedback has
		// arrived"), not the grading teacher.
		if !wasReturned {
			meta, err := json.Marshal(struct {
				SubmissionID string `json:"submissionId"`
				GradedBy     string `json:"gradedBy"`
			}{saved.id, actor.ID})
			if err != nil {
				fail(w, err)
				return
			}
			if _, err := tx.Exec(r.Context(), `
            insert into activity_events (user_id, type, course_id, lesson_id, meta)
            values ($1, 'exercise_returned', $2, $3, $4::jsonb)`,
				userId, resolved.courseID, resolved.lesson, string(meta)); err != nil {
				fail(w, err)
				return
			}
		}

		// A returned submission with rubric_scores is half of a track score —
		// the submission_graded row's trigger. Evaluated for the STUDENT, never
		// the grading teacher, and deliberately NOT reported here: an
		// AwardNotice says what the CALLER earned.
		if _, err := progression.EvaluateAndAward(r.Context(), tx, userId, progression.TriggerSubmissionGraded); err != nil {
			fail(w, err)
			return
		}

		stored, err := loadAnnotations(r.Context(), tx, saved.id)
		if err != nil {
			fail(w, err)
			return
		}
		storedRubricScores, err := loadRubricScores(r.Context(), tx, saved.id)
		if err != nil {
			fail(w, err)
			return
		}

		if err := tx.Commit(r.Context()); err != nil {
			fail(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, serialize(resolved.slug, saved, stored, storedRubricScores, nil))
	}
}

// topLevelWrites keeps the rows whose anchor the caller chose (parentId unset)
// — exactly annotationInputs.filter((a) => a.parentId === null).
func topLevelWrites(inputs []gradeAnnotationInput) []gradeWrite {
	out := make([]gradeWrite, 0, len(inputs))
	for _, a := range inputs {
		if a.parentID == nil {
			out = append(out, gradeWrite{blockIndex: a.blockIndex, startLine: a.startLine, endLine: a.endLine})
		}
	}
	return out
}

// orEmptyArray is the `?? []` of body reading: an absent key OR a JSON null
// both become the empty array.
func orEmptyArray(v any) any {
	if v == nil {
		return []any{}
	}
	return v
}

// ── queue ────────────────────────────────────────────────────────────────

type queueEntry struct {
	SubmissionID       string    `json:"submissionId"`
	CourseSlug         string    `json:"courseSlug"`
	CourseTitle        string    `json:"courseTitle"`
	LessonSlug         string    `json:"lessonSlug"`
	LessonTitle        string    `json:"lessonTitle"`
	UserID             string    `json:"userId"`
	StudentDisplayName *string   `json:"studentDisplayName"`
	StudentHandle      *string   `json:"studentHandle"`
	SubmittedAt        time.Time `json:"submittedAt"`
}

// GET /api/v1/grading/queue — submissions awaiting review across every course
// the actor owns. Gated by submission:queue:read (a role floor); the real
// scoping is c.owner_id = actor.id below, because there is no single course to
// name for can(). Only 'submitted' is "awaiting review" — a returned one has
// already been graded. Joined through modules to exclude archived content (so
// an entry always resolves when the teacher clicks into it), oldest submitted
// first with submission id as stable tiebreaker.
func queueHandler(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, keys)

		if !policy.Can(actor, "submission:queue:read", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		rows, err := pool.Query(r.Context(), `
        select es.id as submission_id,
               c.slug as course_slug, c.title as course_title,
               l.slug as lesson_slug, l.title as lesson_title,
               u.id as user_id, u.display_name, u.handle,
               es.submitted_at
          from exercise_submissions es
          join lessons l on l.id = es.lesson_id
          join modules m on m.id = l.module_id
          join courses c on c.id = l.course_id
          join users u on u.id = es.user_id
         where c.owner_id = $1
           and es.status = 'submitted'
           and l.archived_at is null
           and m.archived_at is null
         order by es.submitted_at asc, es.id asc`, actor.ID)
		if err != nil {
			fail(w, err)
			return
		}
		defer rows.Close()

		out := []queueEntry{}
		for rows.Next() {
			var e queueEntry
			if err := rows.Scan(&e.SubmissionID, &e.CourseSlug, &e.CourseTitle, &e.LessonSlug, &e.LessonTitle,
				&e.UserID, &e.StudentDisplayName, &e.StudentHandle, &e.SubmittedAt); err != nil {
				fail(w, err)
				return
			}
			out = append(out, e)
		}
		if err := rows.Err(); err != nil {
			fail(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, out)
	}
}

// fieldsOf is request.body ?? {} — the decoded JSON object, or nothing for an
// absent body or a non-object one (the quiz package's helper, same semantics).
func fieldsOf(b httpx.Body) map[string]any {
	m, _ := b.Value.(map[string]any)
	return m
}
