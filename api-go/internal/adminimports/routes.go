// Package adminimports ports the retired Node API — the streamed
// content-import endpoint and its run history (design §8, §14 item 6).
//
// THE STREAM IS THE CONTRACT (§8's "no job queue"): an import is a seconds-
// long synchronous operation, so the response is newline-delimited JSON, one
// ImportProgressEvent per line, flushed as each stage starts. The status code
// is always 200 once policy allowed the attempt — including for imports that
// fail; the terminal 'failed' event carries why. Refusing an unauthenticated
// or insufficient request stays can()'s job (CLAUDE.md rule 2), before any
// stream starts.
package adminimports

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sxntixgo/learn/api-go/internal/auth"
	"github.com/sxntixgo/learn/api-go/internal/content"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

func Register(rt *httpx.Router, pool *db.Pool, keys *auth.Keys) {
	rt.POST("/api/v1/admin/imports", importRepo(pool, keys))
	rt.GET("/api/v1/admin/import-runs", listImportRuns(pool, keys))
}

// ---------------------------------------------------------------------------
// shared helpers (package-local by precedent: every admin route package keeps
// its own copy of this transport vocabulary)
// ---------------------------------------------------------------------------

func fail(w http.ResponseWriter, err error) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code != "" {
		httpx.WriteError(w, &httpx.FrameworkError{
			StatusCode: http.StatusInternalServerError,
			Code:       pgErr.Code,
			Error:      "Internal Server Error",
			Message:    pgErr.Message,
		})
		return
	}
	httpx.WriteError(w, httpx.NewFrameworkError(http.StatusInternalServerError, err.Error()))
}

// bodyObject returns the parsed JSON body or an empty object (Node's
// `request.body ?? {}`). A non-object JSON body destructures to all-undefined
// in JavaScript; treating it as `{}` reproduces exactly that.
func bodyObject(r *http.Request) map[string]any {
	body := httpx.BodyOf(r)
	if obj, ok := body.Value.(map[string]any); body.Kind == httpx.BodyJSON && ok {
		return obj
	}
	return map[string]any{}
}

// ---------------------------------------------------------------------------
// POST /api/v1/admin/imports
// ---------------------------------------------------------------------------

func importRepo(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body := bodyObject(r)

		// Resolved per request from the access-token cookie — anonymous when
		// there is none — and then re-roled from user_roles because this is a
		// privileged mutation (design §13). The token's own role claim is
		// discarded here; can() sees only what the database says right now.
		// Authorization runs BEFORE any body validation: like every other
		// admin route, an unauthorized caller learns only that they are
		// refused, never what a valid body would have looked like.
		actor, err := auth.ActorWithFreshRoles(r.Context(), pool, auth.ResolveActor(r, keys))
		if err != nil {
			fail(w, err)
			return
		}
		if !policy.Can(actor, "repo:import", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		urlStr, isString := body["url"].(string)
		if !isString || strings.TrimSpace(urlStr) == "" {
			httpx.WriteMessage(w, http.StatusBadRequest, "url is required and must be a non-empty string.")
			return
		}
		// `ref !== undefined && typeof ref !== 'string'` — an explicit null
		// fails in JavaScript too, so presence (not non-nilness) gates it.
		var ref *string
		if raw, present := body["ref"]; present {
			refStr, isRefString := raw.(string)
			if !isRefString {
				httpx.WriteMessage(w, http.StatusBadRequest, "ref must be a string when provided.")
				return
			}
			ref = &refStr
		}

		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK) // Fastify's reply.send(stream): 200 even for imports that fail
		flusher, _ := w.(http.Flusher)

		conn, err := pool.Acquire(r.Context())
		if err != nil {
			return // the stream simply ends; there is no status code left to set
		}
		defer conn.Release()

		// allowFileUrl is NEVER passed through — `url` is attacker-influenced
		// input straight from the request body (see content.CloneOptions).
		_, _ = content.RunImportPipeline(r.Context(), conn.Conn(), urlStr, ref, func(ev content.ImportProgressEvent) {
			writeEvent(w, flusher, ev)
		})
	}
}

// writeEvent writes one newline-delimited JSON event and pushes it out — the
// client splits on '\n' as lines arrive. A write failure (client gone) just
// stops the stream; the pipeline's own defer still removes the clone.
func writeEvent(w io.Writer, flusher http.Flusher, ev content.ImportProgressEvent) {
	raw, err := json.Marshal(ev)
	if err != nil {
		return // unreachable for this struct; an event must never panic mid-stream
	}
	if _, err := fmt.Fprintf(w, "%s\n", raw); err == nil && flusher != nil {
		flusher.Flush()
	}
}

// ---------------------------------------------------------------------------
// GET /api/v1/admin/import-runs
// ---------------------------------------------------------------------------

const (
	defaultHistoryLimit = 20
	minHistoryLimit     = 1
	maxHistoryLimit     = 100
)

// clampHistoryLimit mirrors Number(raw) plus the clamp. "?limit=" (present but
// empty) is Number(”) === 0 -> clamped to 1, NOT the default — which is why
// presence is tracked separately from parsing.
func clampHistoryLimit(q url.Values) int {
	// Fastify hands the handler a string for one `?limit=`, an ARRAY for a
	// repeated one — and an array is not typeof "number", so any repeat falls
	// to the default here exactly as it does there.
	raws, present := q["limit"]
	if !present || len(raws) != 1 {
		return defaultHistoryLimit
	}
	n, ok := jsNumber(raws[0])
	if !ok {
		return defaultHistoryLimit
	}
	return int(math.Min(maxHistoryLimit, math.Max(minHistoryLimit, math.Floor(n))))
}

// jsNumber is JavaScript's Number() for the strings a query param can hold:
// whitespace-trimmed, empty means 0, anything unparsable or non-finite is the
// NaN case the caller defaults.
func jsNumber(s string) (float64, bool) {
	t := strings.TrimSpace(s)
	if t == "" {
		return 0, true
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// importRunRow is the serialized history row; field order is admin.ts's map
// key order. Nullable columns serialize as null (no omitempty anywhere).
type importRunRow struct {
	ID         string   `json:"id"`
	Status     string   `json:"status"`
	RepoURL    *string  `json:"repoUrl"`
	CourseSlug *string  `json:"courseSlug"`
	CommitSHA  *string  `json:"commitSha"`
	StartedAt  string   `json:"startedAt"`
	FinishedAt *string  `json:"finishedAt"`
	Counts     any      `json:"counts"`
	Error      *string  `json:"error"`
	Problems   []string `json:"problems"`
}

type importRunLog struct {
	Counts json.RawMessage `json:"counts"`
	Error  *struct {
		Message *string `json:"message"`
	} `json:"error"`
	Problems []string `json:"problems"`
}

func listImportRuns(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Reads trust the JWT's roles; only writes re-read them (adminbadges'
		// rule, same here: admin.ts does NOT call actorWithFreshRoles on GET).
		actor := auth.ResolveActor(r, keys)
		if !policy.Can(actor, "import:history:read", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		rows, err := pool.Query(r.Context(),
			`select ir.id, cr.url as repo_url, ir.course_slug, ir.commit_sha, ir.status,
              ir.started_at, ir.finished_at, ir.log
         from import_runs ir
         left join content_repos cr on cr.id = ir.repo_id
        order by ir.started_at desc
        limit $1`, clampHistoryLimit(r.URL.Query()))
		if err != nil {
			fail(w, err)
			return
		}
		defer rows.Close()

		runs := make([]importRunRow, 0) // an empty history is [], never null
		for rows.Next() {
			var (
				row        importRunRow
				startedAt  time.Time
				finishedAt *time.Time
				logRaw     []byte
			)
			if err := rows.Scan(&row.ID, &row.RepoURL, &row.CourseSlug, &row.CommitSHA,
				&row.Status, &startedAt, &finishedAt, &logRaw); err != nil {
				fail(w, err)
				return
			}
			row.StartedAt = isoMillis(startedAt)
			if finishedAt != nil {
				s := isoMillis(*finishedAt)
				row.FinishedAt = &s
			}

			var log importRunLog // `(row.log ?? {})` — a null/absent log is the zero value
			if len(logRaw) > 0 {
				if err := json.Unmarshal(logRaw, &log); err != nil {
					fail(w, err)
					return
				}
			}
			if len(log.Counts) > 0 && string(log.Counts) != "null" {
				row.Counts = log.Counts // `log.counts ?? null` — passed through verbatim
			}
			if log.Error != nil {
				row.Error = log.Error.Message
			}
			// Same problem list a failed import returns over the stream:
			// importCourse's own failure rows only carry error.message
			// (possibly multi-line), split exactly like problemsFromError.
			switch {
			case log.Problems != nil:
				row.Problems = log.Problems
			case log.Error != nil && log.Error.Message != nil:
				row.Problems = strings.Split(*log.Error.Message, "\n")
			default:
				row.Problems = []string{}
			}

			runs = append(runs, row)
		}
		if err := rows.Err(); err != nil {
			fail(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, runs)
	}
}

// isoMillis formats an instant the way a JS Date serialises in JSON.
func isoMillis(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}
