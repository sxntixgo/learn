package content

// Go port of the retired Node implementation — clone -> validate -> parse ->
// write as one composed, streamable operation (design §8). The admin route
// supplies the emit callback; each stage reports through it. Like the
// TypeScript, the pipeline never throws for business failures: every such
// failure is reported through `emit`/the returned outcome, so a streaming
// HTTP handler never has an exception to translate after the connection was
// half-written. Only a database failure while RECORDING a pre-write failure —
// exactly the case TypeScript leaves uncaught at its clone stage — surfaces
// as a Go error.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/policy"
)

type ImportStage string

const (
	StageCloning    ImportStage = "cloning"
	StageValidating ImportStage = "validating"
	StageParsing    ImportStage = "parsing"
	StageWriting    ImportStage = "writing"
	StageDone       ImportStage = "done"
	StageFailed     ImportStage = "failed"
)

// ImportProgressEvent mirrors ImportProgressEvent. The field order IS the
// serialization order: TypeScript's JSON.stringify writes declaration order,
// and an omitted optional is `undefined` — Go needs a pointer (ImportRunID)
// or the zero value to mean absent, so no event may carry "" in a field that
// Node would leave out.
type ImportProgressEvent struct {
	Stage   ImportStage `json:"stage"`
	Message string      `json:"message,omitempty"`
	// Present only when stage is 'failed'. Every problem found, file:line
	// formatted where applicable (design §8: "error quality is the authoring
	// experience").
	Problems    []string            `json:"problems,omitempty"`
	ImportRunID *string             `json:"importRunId,omitempty"`
	Slug        string              `json:"slug,omitempty"`
	CommitSHA   string              `json:"commitSha,omitempty"`
	Counts      *ImportEntityCounts `json:"counts,omitempty"`
}

// RunImportOutcome mirrors the resolved value of runImportPipeline().
type RunImportOutcome struct {
	OK          bool
	Problems    []string // when !OK
	ImportRunID string   // when OK
	Slug        string
	CommitSHA   string
	Counts      ImportEntityCounts
}

// problemsFromError splits an error's message on newlines so a multi-line
// "file:line: problem" message (planCourse, loadCourse) becomes the same
// array of problems validateCourseDir would have returned.
func problemsFromError(err error) []string {
	return strings.Split(err.Error(), "\n")
}

// preImportFailureLog builds the failed-row log payload. Key names and order
// are what internal/content writes and admin history reads; an
// untagged inner field would serialize as "Message" — invisible to readers.
func preImportFailureLog(problems []string) ([]byte, error) {
	log := struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Problems []string `json:"problems"`
	}{Problems: problems}
	log.Error.Message = strings.Join(problems, "\n")
	return json.Marshal(log)
}

// recordPreImportFailure writes a `failed` import_runs row directly, for a
// failure that happens BEFORE ImportCourse is ever called (clone, validate,
// parse) — ImportCourse writes its own row for failures at the write stage,
// so this is never called once it has started (that would double the row for
// one attempt). The log keeps both shapes: error.message for generic readers
// and problems[] for the admin history list.
func recordPreImportFailure(ctx context.Context, conn *pgx.Conn, by *policy.Actor, repoID, slug, commit *string, problems []string) (string, error) {
	logJSON, err := preImportFailureLog(problems)
	if err != nil {
		return "", err
	}
	var id string
	err = conn.QueryRow(ctx,
		`insert into import_runs (repo_id, course_slug, commit_sha, status, finished_at, log, started_by)
     values ($1, $2, $3, 'failed', now(), $4::jsonb, $5)
     returning id`,
		repoID, slug, commit, string(logJSON), actorID(by),
	).Scan(&id)
	return id, err
}

// RunImportPipeline runs clone -> validate -> parse -> write against `url` on
// one pooled connection (TypeScript's PoolClient), reporting each stage to
// emit as it starts and the terminal 'done'/'failed' once known. It always
// removes the temp clone directory before returning, success or failure
// (design §4: no content left on disk after an import). by is who imports: they
// own a course that is new, and may only update one that is theirs.
func RunImportPipeline(ctx context.Context, conn *pgx.Conn, url string, ref *string, by *policy.Actor, emit func(ImportProgressEvent)) (RunImportOutcome, error) {
	refSuffix := ""
	if ref != nil && *ref != "" { // TS truthiness: an empty ref behaves like none
		refSuffix = fmt.Sprintf(" (ref: %s)", *ref)
	}
	emit(ImportProgressEvent{Stage: StageCloning, Message: fmt.Sprintf("Cloning %s%s...", url, refSuffix)})

	var notOK = RunImportOutcome{}

	repo, err := CloneCourseRepo(url, CloneOptions{Ref: ref, PublicOnly: by != nil && by.Role != policy.RoleAdmin}) // allowFileUrl is NEVER set here — see clone.ts
	if err != nil {
		problems := problemsFromError(err)
		// Not wrapped in the swallow-the-recording-error handling below:
		// run-import.ts does not catch it either, and a failure this early
		// with nowhere to record it is worth surfacing.
		runID, recErr := recordPreImportFailure(ctx, conn, by, nil, nil, nil, problems)
		if recErr != nil {
			return RunImportOutcome{}, recErr
		}
		emit(ImportProgressEvent{Stage: StageFailed, Problems: problems, ImportRunID: &runID})
		notOK.Problems = problems
		return notOK, nil
	}
	defer func() { _ = RemoveClone(repo.Dir) }() // TS finally: always removed

	commit := repo.Commit

	// failBeforeWrite is run-import.ts's catch-all: a failure that was not one
	// of the specific business failures handled inline (the content_repos
	// upsert throwing, say). Record it as a pre-write failed row when that
	// recording itself works; otherwise report the original problems with no
	// run id rather than mask them with a second failure.
	failBeforeWrite := func(repoID, slug *string, problems []string) RunImportOutcome {
		var importRunID *string
		if runID, recErr := recordPreImportFailure(ctx, conn, by, repoID, slug, &commit, problems); recErr == nil {
			importRunID = &runID
		}
		emit(ImportProgressEvent{Stage: StageFailed, Problems: problems, ImportRunID: importRunID})
		notOK.Problems = problems
		return notOK
	}

	// Registered as soon as the clone succeeds — mirrors tools/'s
	// importFromUrl, and means every failure from here on can name the repo
	// it came from. default_ref is `ref ?? 'main'` as in run-import.ts.
	defaultRef := "main"
	if ref != nil {
		defaultRef = *ref
	}
	repoID, err := UpsertContentRepo(ctx, conn, url, defaultRef)
	if err != nil {
		return failBeforeWrite(nil, nil, problemsFromError(err)), nil
	}

	emit(ImportProgressEvent{Stage: StageValidating, Message: "Validating manifest and lessons..."})
	validation := ValidateCourseDir(repo.Dir)
	if !validation.OK {
		runID, recErr := recordPreImportFailure(ctx, conn, by, &repoID, validation.Slug, &commit, validation.Problems)
		if recErr != nil { // TS: this throw lands in the catch-all below
			return failBeforeWrite(&repoID, validation.Slug, problemsFromError(recErr)), nil
		}
		emit(ImportProgressEvent{Stage: StageFailed, Problems: validation.Problems, ImportRunID: &runID})
		notOK.Problems = validation.Problems
		return notOK, nil
	}

	emit(ImportProgressEvent{Stage: StageParsing, Message: "Parsing lessons..."})
	course, err := LoadCourse(repo.Dir)
	if err != nil {
		return failBeforeWrite(&repoID, validation.Slug, problemsFromError(err)), nil
	}

	emit(ImportProgressEvent{Stage: StageWriting, Message: "Writing to the database..."})
	result, err := ImportCourse(ctx, conn, course, ImportOptions{Commit: &commit, RepoID: &repoID, By: by})
	if err != nil {
		// ImportCourse already wrote its own failed import_runs row (see
		// import.go's startImportRun/finishImportRun) — writing a second one
		// here would double-count this attempt in the history list.
		problems := problemsFromError(err)
		emit(ImportProgressEvent{Stage: StageFailed, Problems: problems})
		notOK.Problems = problems
		return notOK, nil
	}

	// Best-effort: last_synced_at is informational (design §7). The import
	// itself already committed and has its own 'success' run row, so a failure
	// here must never be reported as an import failure.
	_ = MarkRepoSynced(ctx, conn, repoID)

	emit(ImportProgressEvent{
		Stage:       StageDone,
		ImportRunID: &result.ImportRunID,
		Slug:        result.Slug,
		CommitSHA:   commit,
		Counts:      &result.Counts,
	})
	return RunImportOutcome{OK: true, ImportRunID: result.ImportRunID, Slug: result.Slug, CommitSHA: commit, Counts: result.Counts}, nil
}
