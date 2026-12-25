// Routes for invites (internal/invites). The table from §12:
//
//	|                  | Admin     | Teacher          |
//	|------------------|-----------|------------------|
//	| Platform invite  | unlimited | from a budget    |
//	| Course invite    | —         | own courses only |
//
// THE BUDGET IS ABOUT CREATING ACCOUNTS, NOT WHICH SCREEN WAS USED: any
// invite that would create an account goes through invite:platform:create.
// EVERY MUTATION RE-READS ROLES FROM THE DATABASE (design §13); the two
// unauthenticated routes (lookup, accept) are gated by the token itself.
package invites

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/sxntixgo/learn/api-go/internal/auth"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

const defaultLimit = 50
const maxLimit = 200

const (
	minPasswordLength = 12
	maxEmailLength    = 254
	maxDisplayNameLen = 80
)

var (
	handlePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,30}$`)
	emailPattern  = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
)

// RESERVED_HANDLES from account-fields.ts — handles that would shadow a route.
var reservedHandles = map[string]bool{
	"admin": true, "administrator": true, "api": true, "assets": true,
	"help": true, "login": true, "logout": true, "me": true,
	"moderator": true, "public": true, "register": true, "root": true,
	"settings": true, "setup": true, "static": true, "support": true,
	"system": true, "u": true,
}

func Register(rt *httpx.Router, pool *db.Pool) {
	rt.GET("/api/v1/invites", httpx.Handle(pool, listInvites))
	rt.POST("/api/v1/invites", httpx.Handle(pool, createInvite))
	rt.POST("/api/v1/invites/:inviteId/revoke", httpx.Handle(pool, revokeRoute))
	rt.GET("/api/v1/invites/lookup", httpx.Handle(pool, lookupInvite))
	rt.POST("/api/v1/invites/accept", httpx.Handle(pool, acceptRoute))
}

// ---------------------------------------------------------------------------
// GET /api/v1/invites — the admin's whole-instance list, or a teacher's own
// ---------------------------------------------------------------------------

func listInvites(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	if !policy.Can(actor, "invite:list", policy.Resource{}) {
		return httpx.Refuse(http.StatusForbidden, "Forbidden")
	}

	// §12's admin screen shows STATUS, and an expired invite's unit of
	// budget comes back lazily. Sweeping first is what keeps "expired" in
	// the list and "budget restored" from being two different moments.
	scope := (*string)(nil)
	if !isAdmin(actor) {
		scope = &actor.ID
	}
	if _, err := RefundExpiredInvites(r.Context(), pool, scope); err != nil {
		return err
	}

	rows, err := queryInvites(r.Context(), pool,
		`where ($2::uuid is null or i.issued_by = $2::uuid)
		   order by i.created_at desc
		   limit $1`,
		clampLimit(r.URL.Query().Get("limit"), r.URL.Query().Has("limit")), scope)
	if err != nil {
		return err
	}

	now := time.Now()
	out := make([]inviteJSON, 0, len(rows))
	for _, row := range rows {
		out = append(out, serializeInvite(row, now))
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

// ---------------------------------------------------------------------------
// POST /api/v1/invites — issue one
// ---------------------------------------------------------------------------

func createInvite(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	actor, _ := auth.ActorWithFreshRoles(ctx, pool, auth.ResolveActor(r, pool))

	// §5: the CALLER is authorized before anything else runs. A caller who
	// can never create an invite under any body (a student, an anonymous
	// visitor) gets the plain policy refusal immediately, so no validation
	// answer — not the 409 confirming an address has an account, not the
	// 404 naming a course slug — ever reaches them. The contexts here are
	// permissive upper bounds (budget of one, own course): they pass every
	// caller who could succeed with SOME body on to validation, and each
	// step below still makes the real decision with the real budget and
	// ownership.
	budgetUpperBound := 1.0
	if !policy.Can(actor, "invite:platform:create", policy.Resource{BudgetRemaining: &budgetUpperBound}) &&
		!policy.Can(actor, "invite:course:create", policy.Resource{Course: &policy.Course{OwnerID: &actor.ID}}) {
		return httpx.Refuse(http.StatusForbidden, "Forbidden")
	}

	req, err := inviteRequestOf(ctx, pool, actor, bodyObject(r))
	if err != nil {
		return err
	}
	issued, err := IssueInvite(ctx, pool, req)
	if err != nil {
		return err
	}
	if issued == nil {
		// The budget went to zero between the policy check and the
		// decrement. The decrement is the real gate; this is what it looks
		// like from here.
		return httpx.Refuse(http.StatusForbidden, "Your platform-invite budget is exhausted.")
	}

	rows, err := queryInvites(ctx, pool, `where i.id = $1`, issued.ID)
	if err != nil {
		return err
	}
	budget, err := RemainingBudget(ctx, pool, actor.ID)
	if err != nil {
		return err
	}

	// The plaintext token is returned exactly once — it is never stored,
	// and never appears in the list or the audit log.
	httpx.WriteJSON(w, http.StatusCreated, struct {
		Invite          inviteJSON `json:"invite"`
		Token           string     `json:"token"`
		AcceptPath      string     `json:"acceptPath"`
		RemainingBudget int        `json:"remainingBudget"`
	}{serializeInvite(rows[0], time.Now()), issued.Token, "/invite/" + issued.Token, budget})
	return nil
}

// inviteRequestOf checks a create body field by field, then what it asks for.
func inviteRequestOf(ctx context.Context, pool *db.Pool, actor policy.Actor, body map[string]any) (IssueRequest, error) {
	req := IssueRequest{IssuerID: actor.ID}
	kind, _ := body["kind"].(string)
	if kind != "platform" && kind != "course" {
		return req, httpx.Refuse(http.StatusBadRequest, "kind must be one of: platform, course.")
	}
	req.Kind = kind

	rawEmail, isString := body["email"].(string)
	if !isString {
		return req, httpx.Refuse(http.StatusBadRequest, "email is required.")
	}
	req.Email = strings.ToLower(strings.TrimSpace(rawEmail))
	if httpx.UTF16Len(req.Email) > maxEmailLength || !emailPattern.MatchString(req.Email) {
		return req, httpx.Refuse(http.StatusBadRequest, "email is not a valid email address.")
	}

	ttlDays, err := ttlDaysOf(body["expiresInDays"])
	if err != nil {
		return req, err
	}
	req.ExpiresAt = time.Now().UTC().Add(time.Duration(ttlDays) * 24 * time.Hour)

	if kind == "course" {
		req.CourseID, err = invitedCourse(ctx, pool, actor, body["courseSlug"])
		if err != nil {
			return req, err
		}
	} else if body["courseSlug"] != nil {
		return req, httpx.Refuse(http.StatusBadRequest, "A platform invitation may not name a course.")
	}

	var one int
	err = pool.QueryRow(ctx, `select 1 from users where email = $1`, req.Email).Scan(&one)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return req, err
	}
	req.CreatesAccount = err != nil
	if req.CreatesAccount {
		req.ConsumesBudget = !isAdmin(actor)
		return req, mayInviteNewAccount(ctx, pool, actor)
	}
	if kind == "platform" {
		return req, httpx.Refuse(http.StatusConflict, "An account already exists for that address.")
	}
	return req, nil
}

func ttlDaysOf(raw any) (int, error) {
	if raw == nil {
		return DefaultInviteTTLDays, nil
	}
	n := toNumber(raw)
	if math.IsNaN(n) || n != math.Trunc(n) || n < MinInviteTTLDays || n > MaxInviteTTLDays {
		return 0, httpx.Refuse(http.StatusBadRequest, "expiresInDays must be a whole number of days between 1 and 90.")
	}
	return int(n), nil
}

// invitedCourse is the id of the course named in the body, if this caller may
// invite people to it.
func invitedCourse(ctx context.Context, pool *db.Pool, actor policy.Actor, raw any) (*string, error) {
	slug, _ := raw.(string)
	if strings.TrimSpace(slug) == "" {
		return nil, httpx.Refuse(http.StatusBadRequest, "courseSlug is required for a course invitation.")
	}
	var (
		id      string
		ownerID *string
	)
	err := pool.QueryRow(ctx, `select id, owner_id from courses where slug = $1`, slug).Scan(&id, &ownerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.Refuse(http.StatusNotFound, "Course not found: "+slug)
	}
	if err != nil {
		return nil, err
	}
	// §5: "Invite to a course | own courses" — refused by the policy,
	// with the course's real ownership, never by a role check here.
	if !policy.Can(actor, "invite:course:create", policy.Resource{Course: &policy.Course{OwnerID: ownerID}}) {
		return nil, httpx.Refuse(http.StatusForbidden, "Forbidden")
	}
	return &id, nil
}

// mayInviteNewAccount refuses a caller whose platform-invite budget is spent.
func mayInviteNewAccount(ctx context.Context, pool *db.Pool, actor policy.Actor) error {
	budget, err := RemainingBudget(ctx, pool, actor.ID)
	if err != nil {
		return err
	}
	remaining := float64(budget)
	if policy.Can(actor, "invite:platform:create", policy.Resource{BudgetRemaining: &remaining}) {
		return nil
	}
	if isAdmin(actor) {
		return httpx.Refuse(http.StatusForbidden, "Forbidden")
	}
	return httpx.Refuse(http.StatusForbidden,
		"Inviting someone who has no account yet spends a platform-invite budget, and yours is 0. Ask an admin for one.")
}

// ---------------------------------------------------------------------------
// POST /api/v1/invites/:inviteId/revoke
// ---------------------------------------------------------------------------

func revokeRoute(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor, _ := auth.ActorWithFreshRoles(r.Context(), pool, auth.ResolveActor(r, pool))
	if !policy.Can(actor, "invite:revoke", policy.Resource{}) {
		return httpx.Refuse(http.StatusForbidden, "Forbidden")
	}

	// A teacher may revoke only what they issued. The scoping is in the
	// UPDATE's WHERE (issue.go), not a read-then-check here.
	result, err := RevokeInvite(r.Context(), pool, httpx.Param(r, "inviteId"), actor.ID, !isAdmin(actor))
	if err != nil {
		return err // a non-uuid invite id fails in Postgres and leaks like Fastify leaks it
	}
	if !result.OK {
		return httpx.Refuse(http.StatusConflict,
			"That invitation cannot be revoked: it has already been accepted, revoked, or is not yours.")
	}

	rows, err := queryInvites(r.Context(), pool, `where i.id = $1`, httpx.Param(r, "inviteId"))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, struct {
		Invite   inviteJSON `json:"invite"`
		Refunded bool       `json:"refunded"`
	}{serializeInvite(rows[0], time.Now()), result.Refunded})
	return nil
}

// ---------------------------------------------------------------------------
// GET /api/v1/invites/lookup — what a link is for (unauthenticated)
// ---------------------------------------------------------------------------
// THE TOKEN ARRIVES IN A HEADER, not a query parameter: req.url lands in the
// container log and Caddy's access log; headers do not.

func lookupInvite(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	if !policy.Can(actor, "invite:preview", policy.Resource{}) {
		return httpx.Refuse(http.StatusForbidden, "Forbidden")
	}

	headerToken := headerValue(r, "X-Invite-Token")
	headerClaim := headerValue(r, "X-Invite-Claim")
	if headerToken == "" && headerClaim == "" {
		return httpx.Refuse(http.StatusBadRequest, "The X-Invite-Token or X-Invite-Claim header is required.")
	}

	// THE LINK IS SPENT BY BEING OPENED: presenting the URL token consumes
	// it — atomically, in one UPDATE — and mints a claim token in its
	// place. The claim goes back in the response BODY (web stores it in an
	// httpOnly cookie), never in a URL. Presenting the claim instead is a
	// plain read: the page must survive a reload.
	issuedClaim := (*string)(nil)
	if headerClaim == "" {
		claim := GenerateClaimToken()
		issuedClaim = &claim
	}

	type previewRow struct {
		kind           string
		email          string
		expiresAt      time.Time
		createsAccount bool
		courseID       *string
	}
	var row previewRow
	var err error
	if issuedClaim != nil {
		err = pool.QueryRow(r.Context(),
			`update invites i
			    set token_consumed_at = now(),
			        claim_token_hash = $2,
			        -- Never outliving the invite itself: a short
			        -- continuation window cannot extend a link past its own
			        -- expiry.
			        claim_expires_at = least(now() + ($3 || ' minutes')::interval, i.expires_at)
			  where i.token_hash = $1
			    and i.token_consumed_at is null
			    and i.accepted_at is null
			    and i.revoked_at is null
			    and i.expires_at > now()
			  returning i.kind, i.email, i.expires_at, i.creates_account, i.course_id`,
			HashInviteToken(headerToken), HashClaimToken(*issuedClaim), strconv.Itoa(ClaimTokenTTLMinutes)).
			Scan(&row.kind, &row.email, &row.expiresAt, &row.createsAccount, &row.courseID)
	} else {
		err = pool.QueryRow(r.Context(),
			`select i.kind, i.email, i.expires_at, i.creates_account, i.course_id
			   from invites i
			  where i.claim_token_hash = $1
			    and i.claim_expires_at > now()
			    and i.accepted_at is null
			    and i.revoked_at is null
			    and i.expires_at > now()`,
			HashClaimToken(headerClaim)).
			Scan(&row.kind, &row.email, &row.expiresAt, &row.createsAccount, &row.courseID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		// The same answer for every way of being dead — unknown, expired,
		// revoked, already accepted, or already opened.
		return httpx.Refuse(http.StatusGone, unusableMessage)
	}
	if err != nil {
		return err
	}

	var courseSlug, courseTitle *string
	if row.courseID != nil {
		err := pool.QueryRow(r.Context(), `select slug, title from courses where id = $1`, *row.courseID).
			Scan(&courseSlug, &courseTitle)
		if errors.Is(err, pgx.ErrNoRows) {
			courseSlug, courseTitle = nil, nil
		} else if err != nil {
			return err
		}
	}

	// Re-checked at read time rather than trusted from creates_account
	// alone: the form to show depends on the world as it is now. The
	// AUTHORIZATION still comes from creates_account — accept.go refuses
	// to register on an invite that was never allowed to.
	var exists bool
	if err := pool.QueryRow(r.Context(), `select exists(select 1 from users where email = $1)`, row.email).
		Scan(&exists); err != nil {
		return err
	}

	httpx.WriteJSON(w, http.StatusOK, struct {
		Kind         string  `json:"kind"`
		Email        string  `json:"email"`
		CourseSlug   *string `json:"courseSlug"`
		CourseTitle  *string `json:"courseTitle"`
		ExpiresAt    string  `json:"expiresAt"`
		NeedsAccount bool    `json:"needsAccount"`
		ClaimToken   *string `json:"claimToken"`
	}{row.kind, row.email, courseSlug, courseTitle, isoMillis(row.expiresAt), row.createsAccount && !exists, issuedClaim})
	return nil
}

// ---------------------------------------------------------------------------
// POST /api/v1/invites/accept — register (and enrol) in one step
// ---------------------------------------------------------------------------

func acceptRoute(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	if !policy.Can(actor, "invite:accept", policy.Resource{}) {
		return httpx.Refuse(http.StatusForbidden, "Forbidden")
	}

	body := bodyObject(r)
	// Either credential is acceptable and the claim wins when both arrive;
	// `token` remains for a direct API client that never opened a preview.
	token := trimmedStringField(body, "token")
	claimToken := trimmedStringField(body, "claimToken")
	if token == "" && claimToken == "" {
		return httpx.Refuse(http.StatusBadRequest, "token or claimToken is required.")
	}

	// Validated BEFORE anything touches the invite, so a bad handle cannot
	// even reach the claim — the same ordering the bootstrap uses.
	var handle, plainPassword *string
	if raw, present := body["handle"]; present && raw != nil {
		value, message := parseHandle(raw, "account")
		if message != "" {
			return httpx.Refuse(http.StatusBadRequest, message)
		}
		handle = &value
	}
	if raw, present := body["password"]; present && raw != nil {
		value, message := parsePassword(raw, "account")
		if message != "" {
			return httpx.Refuse(http.StatusBadRequest, message)
		}
		plainPassword = &value
	}
	if (handle == nil) != (plainPassword == nil) {
		return httpx.Refuse(http.StatusBadRequest, "A handle and a password are both required to register an account.")
	}

	var displayName *string
	if raw, present := body["displayName"]; present && raw != nil {
		name, isString := raw.(string)
		if !isString {
			return httpx.Refuse(http.StatusBadRequest, "displayName must be a string when provided.")
		}
		name = strings.TrimSpace(name)
		if httpx.UTF16Len(name) > maxDisplayNameLen {
			return httpx.Refuse(http.StatusBadRequest, "displayName must be at most 80 characters.")
		}
		if name != "" {
			displayName = &name
		}
	}

	var timezone *string
	if raw, present := body["timezone"]; present && raw != nil {
		value, isString := raw.(string)
		if !isString || !isValidTimeZone(value) {
			return httpx.Refuse(http.StatusBadRequest, "Invalid timezone: "+jsonString(raw)+".")
		}
		timezone = &value
	}

	result, err := AcceptInvite(r.Context(), pool, AcceptRequest{
		Token:       token,
		ClaimToken:  claimToken,
		Handle:      handle,
		Password:    plainPassword,
		DisplayName: displayName,
		Timezone:    timezone,
		// An anonymous caller has no account to enrol; the nil actor must
		// never be mistaken for one.
		ActorID: func() *string {
			if actor.Anonymous {
				return nil
			}
			return &actor.ID
		}(),
	})
	var refusal *AcceptFailure
	if errors.As(err, &refusal) {
		return httpx.Refuse(refusal.Status, refusal.Message)
	}
	if err != nil {
		return err
	}

	httpx.WriteJSON(w, http.StatusCreated, struct {
		User struct {
			ID          string   `json:"id"`
			Email       string   `json:"email"`
			Handle      *string  `json:"handle"`
			DisplayName *string  `json:"displayName"`
			Roles       []string `json:"roles"`
		} `json:"user"`
		CourseSlug *string `json:"courseSlug"`
		Enrolled   bool    `json:"enrolled"`
	}{
		User: struct {
			ID          string   `json:"id"`
			Email       string   `json:"email"`
			Handle      *string  `json:"handle"`
			DisplayName *string  `json:"displayName"`
			Roles       []string `json:"roles"`
		}{result.User.ID, result.User.Email, result.User.Handle, result.User.DisplayName, result.User.Roles},
		CourseSlug: result.CourseSlug,
		Enrolled:   result.Enrolled,
	})
	return nil
}

// ---------------------------------------------------------------------------
// Serialization of one invite row (INVITE_COLUMNS / serializeInvite).
// ---------------------------------------------------------------------------

const inviteColumns = `i.id, i.kind, i.email, i.issued_by, i.budget_consumed, i.refunded_at, i.creates_account,
       i.created_at, i.expires_at, i.accepted_at, i.revoked_at,
       c.slug as course_slug, c.title as course_title,
       u.handle as issuer_handle, u.display_name as issuer_display_name`

const inviteFrom = `from invites i
         left join courses c on c.id = i.course_id
         left join users u on u.id = i.issued_by`

type inviteRow struct {
	id                string
	kind              string
	email             string
	issuedBy          *string
	budgetConsumed    bool
	refundedAt        *time.Time
	createsAccount    bool
	createdAt         time.Time
	expiresAt         time.Time
	acceptedAt        *time.Time
	revokedAt         *time.Time
	courseSlug        *string
	courseTitle       *string
	issuerHandle      *string
	issuerDisplayName *string
}

type inviteJSON struct {
	ID                  string  `json:"id"`
	Kind                string  `json:"kind"`
	Status              string  `json:"status"`
	Email               string  `json:"email"`
	CourseSlug          *string `json:"courseSlug"`
	CourseTitle         *string `json:"courseTitle"`
	IssuedByID          *string `json:"issuedById"`
	IssuedByHandle      *string `json:"issuedByHandle"`
	IssuedByDisplayName *string `json:"issuedByDisplayName"`
	BudgetConsumed      bool    `json:"budgetConsumed"`
	Refunded            bool    `json:"refunded"`
	CreatesAccount      bool    `json:"createsAccount"`
	CreatedAt           string  `json:"createdAt"`
	ExpiresAt           string  `json:"expiresAt"`
	AcceptedAt          *string `json:"acceptedAt"`
	RevokedAt           *string `json:"revokedAt"`
}

// statusOf: derived, never stored — three timestamps already say it.
func statusOf(row inviteRow, now time.Time) string {
	switch {
	case row.acceptedAt != nil:
		return "accepted"
	case row.revokedAt != nil:
		return "revoked"
	case !row.expiresAt.After(now):
		return "expired"
	default:
		return "pending"
	}
}

func serializeInvite(row inviteRow, now time.Time) inviteJSON {
	out := inviteJSON{
		ID: row.id, Kind: row.kind, Status: statusOf(row, now), Email: row.email,
		CourseSlug: row.courseSlug, CourseTitle: row.courseTitle,
		IssuedByID: row.issuedBy, IssuedByHandle: row.issuerHandle, IssuedByDisplayName: row.issuerDisplayName,
		BudgetConsumed: row.budgetConsumed, Refunded: row.refundedAt != nil, CreatesAccount: row.createsAccount,
		CreatedAt: isoMillis(row.createdAt), ExpiresAt: isoMillis(row.expiresAt),
	}
	if row.acceptedAt != nil {
		s := isoMillis(*row.acceptedAt)
		out.AcceptedAt = &s
	}
	if row.revokedAt != nil {
		s := isoMillis(*row.revokedAt)
		out.RevokedAt = &s
	}
	return out
}

func queryInvites(ctx context.Context, q db.Querier, tail string, args ...any) ([]inviteRow, error) {
	rows, err := q.Query(ctx, `select `+inviteColumns+` `+inviteFrom+` `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []inviteRow{}
	for rows.Next() {
		var row inviteRow
		if err := rows.Scan(&row.id, &row.kind, &row.email, &row.issuedBy, &row.budgetConsumed,
			&row.refundedAt, &row.createsAccount, &row.createdAt, &row.expiresAt,
			&row.acceptedAt, &row.revokedAt, &row.courseSlug, &row.courseTitle,
			&row.issuerHandle, &row.issuerDisplayName); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Small helpers (account-fields.ts rules mirrored per the convention in
// internal/setup/parse.go: each caller validates its own fields exactly).
// ---------------------------------------------------------------------------

func isAdmin(actor policy.Actor) bool {
	for _, role := range actor.Roles {
		if role == "admin" {
			return true
		}
	}
	return false
}

// clampLimit is invites.ts's clampLimit: the query string is text, anything JS
// Number() turns into NaN or Infinity (including an absent value) means 50,
// everything else floors into [1, 200]. Note "?limit=" — Number("") is 0 and
// clamps up to 1, NOT the default.
func clampLimit(raw string, present bool) int {
	if !present {
		return defaultLimit
	}
	n := toNumber(raw)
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

func bodyObject(r *http.Request) map[string]any {
	body := httpx.BodyOf(r)
	if obj, ok := body.Value.(map[string]any); body.Kind == httpx.BodyJSON && ok {
		return obj
	}
	return map[string]any{}
}

func trimmedStringField(obj map[string]any, name string) string {
	if s, ok := obj[name].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

// headerValue reads one header value as a trimmed string. Node joins repeated
// headers into "a,b" rather than handing over an array; Go's Get returns the
// first only, so join explicitly — a duplicated header yields a value that
// matches no stored hash and falls through to the same 410 as any bad token.
func headerValue(r *http.Request, name string) string {
	values := r.Header.Values(name)
	if len(values) == 0 {
		return ""
	}
	return strings.TrimSpace(strings.Join(values, ","))
}

// toNumber is JS's Number() over the JSON scalars a body can carry. Anything
// JS would turn into NaN (an object, an array, unparseable text, "" -> 0 is
// close enough: every NaN path below rejects with the same message) becomes
// NaN here too.
func toNumber(v any) float64 {
	switch value := v.(type) {
	case json.Number:
		n, err := value.Float64()
		if err != nil {
			return math.NaN() // a number literal too large for a double
		}
		return n
	case string:
		n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil || strings.TrimSpace(value) == "" {
			// Number("abc") is NaN; Number("") is 0. Both fail the range test.
			if strings.TrimSpace(value) == "" {
				return 0
			}
			return math.NaN()
		}
		return n
	case bool:
		if value {
			return 1
		}
		return 0
	default:
		return math.NaN()
	}
}

// parseHandle is account-fields.ts parseHandle: normalize (trim + lowercase),
// then the database's own pattern, then the reserved list.
func parseHandle(raw any, label string) (string, string) {
	value, isString := raw.(string)
	if !isString {
		return "", label + ".handle is required."
	}
	handle := strings.ToLower(strings.TrimSpace(value))
	if !handlePattern.MatchString(handle) {
		return "", label + ".handle must be 2-31 characters of a-z, 0-9, hyphen or underscore, starting with a letter or digit."
	}
	if reservedHandles[handle] {
		return "", label + `.handle "` + handle + `" is reserved.`
	}
	return handle, ""
}

// parsePassword checks length bounds only — never trims or normalizes.
func parsePassword(raw any, label string) (string, string) {
	value, isString := raw.(string)
	if !isString || httpx.UTF16Len(value) < minPasswordLength {
		return "", label + ".password must be at least 12 characters."
	}
	if httpx.UTF16Len(value) > 200 {
		return "", label + ".password must be at most 200 characters."
	}
	return value, ""
}

// isValidTimeZone is time/timezone.ts: real IANA names only (see the longer
// note in internal/setup/parse.go on LoadLocation and embedded tzdata).
func isValidTimeZone(tz string) bool {
	if strings.TrimSpace(tz) == "" || tz == "Local" {
		return false
	}
	_, err := time.LoadLocation(tz)
	return err == nil
}

// jsonString is JS JSON.stringify for the shapes a JSON body can hold.
func jsonString(v any) string {
	if s, ok := v.(string); ok {
		b, err := json.Marshal(s)
		if err != nil {
			return `"` + s + `"`
		}
		return string(b)
	}
	switch value := v.(type) {
	case json.Number:
		return value.String()
	case bool:
		if value {
			return "true"
		}
		return "false"
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return "null"
		}
		return string(b)
	}
}
