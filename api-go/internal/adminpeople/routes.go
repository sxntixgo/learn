// Package adminpeople ports internal/adminpeople — the roster, the
// role grant/revoke, the platform invite-budget write and the audit log (design
// §5, §5.1, §12) — plus GET /api/v1/admin/degrees from admin-badges.ts.
//
// Every route re-reads the actor's roles from the database before deciding
// (auth.ActorWithFreshRoles, design §13) — a JWT is not a live record of who
// someone is. Role exclusivity (§5.1) is NOT checked here — it is migration
// 0005's exclusion constraint; this route only translates its violation code
// into the 409. Every role decision lands in audit_log under role.granted /
// role.revoked, refused changes included (rows written before the split as
// role.assigned stay readable history). Removing the last remaining admin is
// itself a refusal with a 409: on a self-hosted instance a lockout is final.
package adminpeople

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sxntixgo/learn/api-go/internal/auth"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
	"github.com/sxntixgo/learn/api-go/internal/progression"
)

const (
	defaultLimit = 50
	maxLimit     = 200
	maxBudget    = 1000
)

// exclusionViolation is migration 0005's user_roles_admin_is_exclusive.
const exclusionViolation = "23P01"

// Register mounts the admin people, audit and degree routes. Same shape as
// every other package: caller builds the router and passes it in.
func Register(rt *httpx.Router, pool *db.Pool, keys *auth.Keys) {
	rt.GET("/api/v1/admin/audit", listAudit(pool, keys))
	rt.GET("/api/v1/admin/users", listUsers(pool, keys))
	rt.POST("/api/v1/admin/users/:userId/roles", assignRole(pool, keys))
	rt.POST("/api/v1/admin/users/:userId/invite-budget", grantBudget(pool, keys))
	rt.GET("/api/v1/admin/degrees", listDegrees(pool, keys))
}

// ---------------------------------------------------------------------------
// shared helpers (fail/clampLimit/bodyObject duplicate the invites package on
// purpose: each route package keeps its own copy of these tiny helpers)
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

// numberFromString is JS Number(str) for a query parameter: trim, empty is 0,
// a full parse otherwise, NaN for anything else. "Infinity"/"1e999" come back
// as ±Inf exactly like JS does; every caller tests finiteness itself.
func numberFromString(s string) float64 {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return 0
	}
	n, err := strconv.ParseFloat(trimmed, 64)
	if errors.Is(err, strconv.ErrSyntax) {
		return math.NaN()
	}
	return n // ErrRange still hands back the ±Inf JS would produce
}

// clampLimit is admin-people.ts's clampLimit: an absent parameter (or anything
// Number() turns into NaN or Infinity — including "Infinity") means 50, the
// rest floors into [1, 200]. Note "?limit=": Number("") is 0 and clamps UP to
// 1, NOT back to the default. Go's Query() cannot tell "" from absent, hence
// the present flag (Query().Has), same as invites.
func clampLimit(raw string, present bool) int {
	if !present {
		return defaultLimit
	}
	n := numberFromString(raw)
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return defaultLimit
	}
	floor := math.Floor(n)
	if floor < 1 {
		return 1
	}
	if floor > maxLimit {
		return maxLimit
	}
	return int(floor)
}

// bodyObject returns the parsed JSON body or an empty object (Fastify's own
// malformed-body 400 is httpx-wide and out of scope here).
func bodyObject(r *http.Request) map[string]any {
	body := httpx.BodyOf(r)
	if obj, ok := body.Value.(map[string]any); body.Kind == httpx.BodyJSON && ok {
		return obj
	}
	return map[string]any{}
}

// isoMillis formats an instant the way a JS Date serialises in JSON: always
// UTC, always exactly three fractional digits.
func isoMillis(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// ---------------------------------------------------------------------------
// the user row USER_COLUMNS/serializeUser load, and its JSON shape
// ---------------------------------------------------------------------------

const userColumns = `u.id, u.email, u.handle, u.display_name, u.platform_invite_budget, u.created_at,
        array_remove(array_agg(r.role order by r.role), null) as roles`

type adminUserRow struct {
	id          string
	email       *string
	handle      *string
	displayName *string
	budget      int
	createdAt   time.Time
	roles       []string
}

// userJSON is serializeUser — field order IS the response's key order.
type userJSON struct {
	ID           string   `json:"id"`
	Email        *string  `json:"email"`
	Handle       *string  `json:"handle"`
	DisplayName  *string  `json:"displayName"`
	Roles        []string `json:"roles"`
	InviteBudget int      `json:"inviteBudget"`
	CreatedAt    string   `json:"createdAt"`
}

func serializeUser(row adminUserRow) userJSON {
	roles := row.roles // array_remove never yields NULL in SQL, but an empty text[] can scan as nil
	if roles == nil {
		roles = []string{}
	}
	return userJSON{
		ID: row.id, Email: row.email, Handle: row.handle, DisplayName: row.displayName,
		Roles: roles, InviteBudget: row.budget, CreatedAt: isoMillis(row.createdAt),
	}
}

// loadUser is admin-people.ts's loadUser. A missing row is (zero, false); a
// non-uuid id fails in Postgres ($1's inferred uuid cast) and propagates like
// every other error — Fastify leaks that 500 too.
func loadUser(ctx context.Context, q db.Querier, userID string) (adminUserRow, bool, error) {
	var row adminUserRow
	err := q.QueryRow(ctx,
		`select `+userColumns+`
           from users u
           left join user_roles r on r.user_id = u.id
          where u.id = $1
          group by u.id`,
		userID).
		Scan(&row.id, &row.email, &row.handle, &row.displayName, &row.budget, &row.createdAt, &row.roles)
	if errors.Is(err, pgx.ErrNoRows) {
		return adminUserRow{}, false, nil
	}
	if err != nil {
		return adminUserRow{}, false, err
	}
	return row, true, nil
}

// ---------------------------------------------------------------------------
// GET /api/v1/admin/users — the roster the two mutations below act on
// ---------------------------------------------------------------------------

func listUsers(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Roles are re-read from the database, not trusted from the JWT: a
		// demoted admin must lose this route with their role, not when their
		// token expires (design §13 applied to reads too).
		actor, err := auth.ActorWithFreshRoles(r.Context(), pool, auth.ResolveActor(r, keys))
		if err != nil { // never fall back to the token's roles
			fail(w, err)
			return
		}
		if !policy.Can(actor, "user:list", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		limit := clampLimit(r.URL.Query().Get("limit"), r.URL.Query().Has("limit"))
		rows, err := pool.Query(r.Context(),
			`select `+userColumns+`
           from users u
           left join user_roles r on r.user_id = u.id
          group by u.id
          order by u.created_at desc
          limit $1`, limit)
		if err != nil {
			fail(w, err)
			return
		}
		defer rows.Close()

		out := []userJSON{} // [], never null
		for rows.Next() {
			var row adminUserRow
			if err := rows.Scan(&row.id, &row.email, &row.handle, &row.displayName,
				&row.budget, &row.createdAt, &row.roles); err != nil {
				fail(w, err)
				return
			}
			out = append(out, serializeUser(row))
		}
		if err := rows.Err(); err != nil {
			fail(w, err)
			return
		}

		httpx.WriteJSON(w, http.StatusOK, out) // a bare array, as in Node
	}
}

// ---------------------------------------------------------------------------
// POST /api/v1/admin/users/:userId/roles — grant or revoke (§5.1)
// ---------------------------------------------------------------------------

var knownRoles = map[string]bool{"student": true, "teacher": true, "admin": true} // KNOWN_ROLES from can.ts

func knownRole(v any) (string, bool) {
	s, ok := v.(string)
	if !ok || !knownRoles[s] {
		return "", false
	}
	return s, true
}

// parseGranted accepts only a real JSON boolean — Node checks
// `typeof body.granted !== "boolean"`.
func parseGranted(v any) (bool, bool) {
	b, ok := v.(bool)
	return b, ok
}

// isExclusionViolation translates migration 0005's constraint code and nothing
// else: a bad uuid (22P02) or a unique violation still surfaces as the
// framework's own 500, exactly as it does under Node.
func isExclusionViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == exclusionViolation
}

type roleMetaJSON struct {
	Role    string  `json:"role"`
	Granted bool    `json:"granted"`
	Handle  *string `json:"handle"`
	Email   *string `json:"email"`
}

// auditRoleChange records one role DECISION — carried out or refused. The
// action names what was attempted: 'role.granted' / 'role.revoked'. (Older
// rows under the pre-split name 'role.assigned' remain in the log; GET
// /admin/audit reads them all.)
func auditRoleChange(ctx context.Context, pool *db.Pool, actorID string, target adminUserRow, role string, granted bool) error {
	metaJSON, err := json.Marshal(roleMetaJSON{Role: role, Granted: granted, Handle: target.handle, Email: target.email})
	if err != nil {
		return err
	}
	action := "role.granted"
	if !granted {
		action = "role.revoked"
	}
	_, err = pool.Exec(ctx,
		`insert into audit_log (actor_id, action, target, meta)
         values ($1, $2, $3, $4::jsonb)`,
		actorID, action, target.id, string(metaJSON))
	return err
}

func assignRole(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Design §13: a privileged mutation re-reads its own roles first. When
		// the actor's row is gone the fresh set is empty and the policy check
		// below denies it — the same deliberate choice as invites.
		actor, _ := auth.ActorWithFreshRoles(r.Context(), pool, auth.ResolveActor(r, keys))
		if !policy.Can(actor, "role:assign", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		body := bodyObject(r)
		// role is checked before granted — a body failing both names only the
		// role (pinned wording from admin-people.ts).
		role, ok := knownRole(body["role"])
		if !ok {
			httpx.WriteMessage(w, http.StatusBadRequest, "role must be one of: student, teacher, admin.")
			return
		}
		granted, ok := parseGranted(body["granted"])
		if !ok {
			httpx.WriteMessage(w, http.StatusBadRequest, "granted must be true or false.")
			return
		}

		target, found, err := loadUser(r.Context(), pool, httpx.Param(r, "userId"))
		if err != nil {
			fail(w, err)
			return
		}
		if !found {
			httpx.WriteMessage(w, http.StatusNotFound, "No such account.")
			return
		}

		// The last remaining admin cannot be removed — not by anyone, and not
		// by themself: a self-hosted instance without an operator is a
		// permanent lockout, so this refuses BEFORE the delete. Revoking admin
		// from an account that does not hold it loses nothing and stays legal.
		if !granted && role == "admin" {
			var lastAdmin bool
			if err := pool.QueryRow(r.Context(),
				`select exists (select 1 from user_roles where role = 'admin' and user_id = $1)
				          and not exists (select 1 from user_roles where role = 'admin' and user_id <> $1)`,
				target.id).Scan(&lastAdmin); err != nil {
				fail(w, err)
				return
			}
			if lastAdmin {
				// The refusal is itself audited (§12): attempted revoke, under role.revoked.
				if err := auditRoleChange(r.Context(), pool, actor.ID, target, role, granted); err != nil {
					fail(w, err)
					return
				}
				httpx.WriteMessage(w, http.StatusConflict,
					"cannot remove the last remaining admin: grant admin to another account first.")
				return
			}
		}

		// §5.1's exclusivity is a DATABASE constraint — two concurrent grants
		// under READ COMMITTED each see a snapshot without the other's row, so
		// this lets the write fail and translates it rather than re-checking an
		// invariant that cannot hold across statements.
		if granted {
			_, err = pool.Exec(r.Context(),
				`insert into user_roles (user_id, role, granted_by) values ($1, $2, $3)
         on conflict (user_id, role) do nothing`,
				target.id, role, actor.ID)
		} else {
			_, err = pool.Exec(r.Context(),
				`delete from user_roles where user_id = $1 and role = $2`, target.id, role)
		}
		if isExclusionViolation(err) {
			// §5.1 refused the change — and a refusal is still a decision worth
			// reading afterwards (§12): audit the ATTEMPT, under the action for
			// what was asked for, before answering 409.
			if auditErr := auditRoleChange(r.Context(), pool, actor.ID, target, role, granted); auditErr != nil {
				fail(w, auditErr)
				return
			}
			httpx.WriteMessage(w, http.StatusConflict,
				"admin is exclusive of student and teacher (design §5.1). Remove the learner roles first, or use a separate operator account.")
			return
		}
		if err != nil {
			fail(w, err)
			return
		}

		if err := auditRoleChange(r.Context(), pool, actor.ID, target, role, granted); err != nil {
			fail(w, err)
			return
		}

		// The response is the roster row AFTER the change; if the account was
		// deleted mid-request Node's non-null assertion crashes into a 500 and
		// this leaks one too.
		fresh, found, err := loadUser(r.Context(), pool, target.id)
		if err != nil {
			fail(w, err)
			return
		}
		if !found {
			fail(w, errors.New("user disappeared during role change"))
			return
		}
		httpx.WriteJSON(w, http.StatusOK, serializeUser(fresh))
	}
}

// ---------------------------------------------------------------------------
// POST /api/v1/admin/users/:userId/invite-budget — set the total (§12)
// ---------------------------------------------------------------------------

// parseBudget is `typeof budget !== "number" || !Number.isInteger(budget) ||
// budget < 0 || budget > 1000` over UseNumber-decoded JSON: only a JSON number
// gets this far ("7", true, null are not typeof number), and a literal too big
// for a double (1e400 → Infinity in JS) fails the finiteness test.
func parseBudget(v any) (int, bool) {
	n, isNumber := v.(json.Number)
	if !isNumber {
		return 0, false
	}
	f, err := n.Float64() // ErrRange still yields ±Inf, which fails below
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) || f < 0 || f > maxBudget {
		return 0, false
	}
	return int(f), true
}

type budgetMetaJSON struct {
	Handle         *string `json:"handle"`
	Email          *string `json:"email"`
	PreviousBudget int     `json:"previousBudget"`
	Budget         int     `json:"budget"`
}

func grantBudget(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, _ := auth.ActorWithFreshRoles(r.Context(), pool, auth.ResolveActor(r, keys))
		if !policy.Can(actor, "invite:budget:grant", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		budget, ok := parseBudget(bodyObject(r)["budget"])
		if !ok {
			httpx.WriteMessage(w, http.StatusBadRequest, "budget must be a whole number between 0 and 1000.")
			return
		}

		target, found, err := loadUser(r.Context(), pool, httpx.Param(r, "userId"))
		if err != nil {
			fail(w, err)
			return
		}
		if !found {
			httpx.WriteMessage(w, http.StatusNotFound, "No such account.")
			return
		}

		if _, err := pool.Exec(r.Context(),
			`update users set platform_invite_budget = $2 where id = $1`, target.id, budget); err != nil {
			fail(w, err)
			return
		}

		// The previous value goes in the entry alongside the new one: "granted
		// 10" is not the same story as "cut from 40 to 10". It comes from the
		// row loaded above, which predates the UPDATE.
		metaJSON, err := json.Marshal(budgetMetaJSON{Handle: target.handle, Email: target.email,
			PreviousBudget: target.budget, Budget: budget})
		if err != nil {
			fail(w, err)
			return
		}
		if _, err := pool.Exec(r.Context(),
			`insert into audit_log (actor_id, action, target, meta)
         values ($1, 'invite.budget_granted', $2, $3::jsonb)`,
			actor.ID, target.id, string(metaJSON)); err != nil {
			fail(w, err)
			return
		}

		fresh, found, err := loadUser(r.Context(), pool, target.id)
		if err != nil {
			fail(w, err)
			return
		}
		if !found { // same race as above; Node's non-null assertion 500s too
			fail(w, errors.New("user disappeared during budget grant"))
			return
		}
		httpx.WriteJSON(w, http.StatusOK, serializeUser(fresh))
	}
}

// ---------------------------------------------------------------------------
// GET /api/v1/admin/audit — newest first (§12: every privileged action)
// ---------------------------------------------------------------------------

type auditEntryJSON struct {
	ID          string          `json:"id"` // uuid, like every id here — a JSON string under Node too
	Action      string          `json:"action"`
	ActorID     *string         `json:"actorId"`
	ActorHandle *string         `json:"actorHandle"`
	Target      *string         `json:"target"`
	Meta        json.RawMessage `json:"meta"`
	OccurredAt  string          `json:"occurredAt"`
}

func listAudit(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, err := auth.ActorWithFreshRoles(r.Context(), pool, auth.ResolveActor(r, keys))
		if err != nil { // never fall back to the token's roles
			fail(w, err)
			return
		}
		if !policy.Can(actor, "audit:read", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		// Empty is "no filter" in Node (`typeof === 'string' && !== ''`); Go's
		// Get returns "" for absent too, and both become a NULL parameter.
		var action *string
		if raw := r.URL.Query().Get("action"); raw != "" {
			action = &raw
		}

		rows, err := pool.Query(r.Context(),
			`select a.id, a.action, a.actor_id, a.target, a.meta, a.occurred_at, u.handle as actor_handle
           from audit_log a
           left join users u on u.id = a.actor_id
          where ($2::text is null or a.action = $2::text)
          order by a.occurred_at desc, a.id desc
          limit $1`,
			clampLimit(r.URL.Query().Get("limit"), r.URL.Query().Has("limit")), action)
		if err != nil {
			fail(w, err)
			return
		}
		defer rows.Close()

		out := []auditEntryJSON{} // [], never null
		for rows.Next() {
			var (
				entry      auditEntryJSON
				meta       json.RawMessage
				occurredAt time.Time
			)
			if err := rows.Scan(&entry.ID, &entry.Action, &entry.ActorID, &entry.Target,
				&meta, &occurredAt, &entry.ActorHandle); err != nil {
				fail(w, err)
				return
			}
			// meta is jsonb (not null): passing the stored bytes out untouched
			// is byte-identical to what Node parses and re-stringifies.
			if len(meta) == 0 {
				meta = json.RawMessage("{}")
			}
			entry.Meta = meta
			entry.OccurredAt = isoMillis(occurredAt)
			out = append(out, entry)
		}
		if err := rows.Err(); err != nil {
			fail(w, err)
			return
		}

		httpx.WriteJSON(w, http.StatusOK, out) // a bare array, as in Node
	}
}

// ---------------------------------------------------------------------------
// GET /api/v1/admin/degrees — the admin's satisfiability view (§6.1)
// ---------------------------------------------------------------------------

type degreeElectivesJSON struct {
	Choose int      `json:"choose"`
	From   []string `json:"from"`
}

type degreeAdminJSON struct {
	Slug           string               `json:"slug"`
	Title          string               `json:"title"`
	Description    *string              `json:"description"`
	RepoURL        *string              `json:"repoUrl"`
	Required       []string             `json:"required"`
	Electives      *degreeElectivesJSON `json:"electives"`
	Satisfiable    bool                 `json:"satisfiable"`
	MissingCourses []string             `json:"missingCourses"`
	AwardCount     int                  `json:"awardCount"`
}

func listDegrees(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, keys)
		if !policy.Can(actor, "degree:list", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		rows, err := pool.Query(r.Context(),
			`select d.slug, d.title, d.description, r.url as repo_url,
              d.required_slugs, d.electives_choose, d.electives_from,
              (select count(*)::int from user_degrees ud where ud.degree_id = d.id) as award_count
           from degrees d
           left join content_repos r on r.id = d.repo_id
          order by d.title`)
		if err != nil {
			fail(w, err)
			return
		}
		defer rows.Close()

		// The instance's whole imported catalogue: satisfiability is about the
		// degrees and what THIS instance has, not about any one learner.
		imported := map[string]string{}
		courses, err := pool.Query(r.Context(), `select slug, title from courses`)
		if err != nil {
			fail(w, err)
			return
		}
		for courses.Next() {
			var slug, title string
			if err := courses.Scan(&slug, &title); err != nil {
				courses.Close()
				fail(w, err)
				return
			}
			imported[slug] = title
		}
		coursesErr := courses.Err()
		courses.Close()
		if coursesErr != nil {
			fail(w, coursesErr)
			return
		}

		out := []degreeAdminJSON{} // [], never null
		for rows.Next() {
			var (
				slug, title   string
				description   *string
				repoURL       *string
				required      []string
				electivesFrom []string
				choose        int
				awardCount    int
			)
			if err := rows.Scan(&slug, &title, &description, &repoURL,
				&required, &choose, &electivesFrom, &awardCount); err != nil {
				fail(w, err)
				return
			}

			definition := progression.DegreeDefinition{
				Slug: slug, Title: title, Description: description,
				RequiredSlugs: required, ElectivesChoose: choose, ElectivesFrom: electivesFrom,
			}
			// An EMPTY completed set — computeDegreeProgress is asked only for
			// satisfiable/missingCourses here (design §6.1's admin screen).
			view := progression.ComputeDegreeProgress(definition, progression.DegreeContext{
				ImportedCourses: imported,
			})

			if required == nil {
				required = []string{}
			}
			electives := (*degreeElectivesJSON)(nil)
			if choose > 0 || len(electivesFrom) > 0 {
				from := electivesFrom
				if from == nil {
					from = []string{}
				}
				electives = &degreeElectivesJSON{Choose: choose, From: from}
			}

			out = append(out, degreeAdminJSON{
				Slug: slug, Title: title, Description: description, RepoURL: repoURL,
				Required: required, Electives: electives,
				Satisfiable: view.Satisfiable, MissingCourses: view.MissingCourses, AwardCount: awardCount,
			})
		}
		if err := rows.Err(); err != nil {
			fail(w, err)
			return
		}

		httpx.WriteJSON(w, http.StatusOK, out) // a bare array, as in Node
	}
}
