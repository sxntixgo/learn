// Package search ports api/src/routes/search.ts and api/src/search/query.ts:
// full-text lesson search whose SQL WHERE clause is a second expression of
// lesson:read's rule (see the module comment in query.ts — that duplication
// is deliberate, guarded there by matrix-agreement tests). The sentinel dance
// around ts_headline is ported byte for byte.
package search

import (
	"context"
	"net/http"
	"strings"

	"github.com/sxntixgo/learn/api-go/internal/auth"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// Register adds the search route to r.
func Register(r *httpx.Router, pool *db.Pool, keys *auth.Keys) {
	r.GET("/api/v1/search", searchHandler(pool, keys))
}

const (
	maxQueryLength = 200 // the contract's maxLength on q
	defaultLimit   = 20
	maxLimit       = 50
	markStart      = "\x01" // ts_headline markers as control characters: prose cannot contain them,
	markEnd        = "\x02" // so escaping the finished snippet cannot confuse them with author text
)

// searchSQL is SEARCH_SQL from query.ts verbatim, VISIBLE_COURSE_PREDICATE
// inlined. $2 is the actor id; the predicate mirrors STUDENT_VISIBLE_OR_OWN
// line for line — owner first, independent of visibility.
const searchSQL = `
  with q as (select websearch_to_tsquery('english', $1) as query)
  select c.slug  as course_slug,
         c.title as course_title,
         l.slug  as lesson_slug,
         l.title as title,
         ts_headline(
           'english',
           lesson_prose_text(l.blocks),
           q.query,
           'StartSel=' || $4 || ', StopSel=' || $5 || ', MaxFragments=1, MaxWords=28, MinWords=12, ShortWord=2, HighlightAll=FALSE'
         ) as snippet
    from lessons l
    join modules m on m.id = l.module_id
    join courses c on c.id = l.course_id
   cross join q
   where l.search_vector @@ q.query
     and l.archived_at is null
     and m.archived_at is null
     and (c.owner_id = $2 or c.visibility in ('open', 'restricted'))
   order by ts_rank(l.search_vector, q.query) desc, l.title asc, l.slug asc
   limit $3
`

type searchRow struct {
	courseSlug  string
	courseTitle string
	lessonSlug  string
	title       string
	snippet     string
}

// Output shapes: SearchCourseGroup / SearchResults key order.
type hitOut struct {
	LessonSlug string `json:"lessonSlug"`
	Title      string `json:"title"`
	Snippet    string `json:"snippet"`
}

type courseGroup struct {
	CourseSlug  string   `json:"courseSlug"`
	CourseTitle string   `json:"courseTitle"`
	Lessons     []hitOut `json:"lessons"`
}

func searchHandler(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, keys)

		// The floor check, exactly as course:list does it: search spans
		// courses, so there is no single resource to scope this to. Per-result
		// visibility is enforced inside the SQL.
		if !policy.Can(actor, "search:query", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		query := r.URL.Query()

		// A missing q is the same as an empty one; a REPEATED q (which Node's
		// query parser turns into an array, failing the typeof check) too.
		q := ""
		if vals := query["q"]; len(vals) == 1 {
			q = truncateRunes(vals[0], maxQueryLength) // slice(0, MAX_QUERY_LENGTH)
		}

		var limit *int
		if vals := query["limit"]; len(vals) == 1 {
			if n, ok := parseQueryLimit(vals[0]); ok { // parseInt + Number.isFinite
				limit = &n
			}
		}

		results, err := searchLessons(r.Context(), pool, actor.ID, q, limit)
		if err != nil {
			httpx.WriteError(w, httpx.NewFrameworkError(http.StatusInternalServerError, err.Error()))
			return
		}
		httpx.WriteJSON(w, http.StatusOK, results)
	}
}

type searchResults struct {
	Query  string        `json:"query"`
	Groups []courseGroup `json:"groups"`
}

// searchLessons is query.ts's export of the same name: blank query answers
// without touching the database; otherwise relevance order groups into course
// buckets that first appear at their best lesson's rank.
func searchLessons(ctx context.Context, pool *db.Pool, actorID, q string, limit *int) (searchResults, error) {
	out := searchResults{Query: q, Groups: []courseGroup{}} // never null on the wire

	if strings.TrimSpace(q) == "" { // a blank box is not an error and not "everything"
		return out, nil
	}

	rows, err := pool.Query(ctx, searchSQL, q, actorID, clampLimit(limit), markStart, markEnd)
	if err != nil {
		return out, err
	}
	defer rows.Close()

	var found []searchRow
	for rows.Next() {
		var row searchRow
		if err := rows.Scan(&row.courseSlug, &row.courseTitle, &row.lessonSlug, &row.title, &row.snippet); err != nil {
			return out, err
		}
		found = append(found, row)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}

	out.Groups = groupRows(found)
	return out, nil
}

// groupRows preserves the SQL's relevance order for both levels: a course
// group is created where its best hit lands.
func groupRows(rows []searchRow) []courseGroup {
	groups := []courseGroup{} // never null on the wire
	byCourse := map[string]int{}
	for _, row := range rows {
		i, ok := byCourse[row.courseSlug]
		if !ok {
			groups = append(groups, courseGroup{CourseSlug: row.courseSlug, CourseTitle: row.courseTitle, Lessons: []hitOut{}})
			i = len(groups) - 1
			byCourse[row.courseSlug] = i
		}
		groups[i].Lessons = append(groups[i].Lessons, hitOut{
			LessonSlug: row.lessonSlug,
			Title:      row.title,
			Snippet:    renderSnippet(row.snippet),
		})
	}
	return groups
}

// escapeHtml is query.ts's replaceAll chain in the same order — & first so
// the entities introduced later never double-escape.
func escapeHtml(value string) string {
	v := strings.ReplaceAll(value, "&", "&amp;")
	v = strings.ReplaceAll(v, "<", "&lt;")
	v = strings.ReplaceAll(v, ">", "&gt;")
	v = strings.ReplaceAll(v, `"`, "&quot;")
	v = strings.ReplaceAll(v, "'", "&#39;")
	return v
}

// renderSnippet escapes everything, then the sentinels become the one tag.
func renderSnippet(raw string) string {
	v := escapeHtml(raw)
	v = strings.ReplaceAll(v, markStart, "<mark>")
	v = strings.ReplaceAll(v, markEnd, "</mark>")
	return v
}

// clampLimit: Math.min(MAX_LIMIT, Math.max(1, Math.trunc(limit))), default 20.
func clampLimit(limit *int) int {
	if limit == nil {
		return defaultLimit
	}
	n := *limit // JSON-parsed ints need no truncation
	if n < 1 {
		n = 1
	}
	if n > maxLimit {
		n = maxLimit
	}
	return n
}

// parseQueryLimit is parseInt(v, 10) followed by Number.isFinite: leading
// whitespace and an optional sign, then digits until the first non-digit; no
// digits at all (or a value beyond saturation) reads as NaN.
func parseQueryLimit(s string) (int, bool) {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
		i++ // parseInt skips leading whitespace only
	}
	sign := 1
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		if s[i] == '-' {
			sign = -1
		}
		i++
	}
	start := i
	val := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		if val < 1_000_000_000 { // saturate; clampLimit flattens anything huge anyway
			val = val*10 + int(s[i]-'0')
		}
		i++
	}
	if i == start {
		return 0, false // NaN
	}
	return sign * val, true
}

// truncateRunes is q.slice(0, n). JS counts UTF-16 units; for the BMP text a
// search box produces that matches runes (astral characters would count 2 in
// JS and 1 here — a boundary case with no behavioural contract).
func truncateRunes(s string, n int) string {
	count := 0
	for i := range s { // range over string visits rune boundaries
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}
