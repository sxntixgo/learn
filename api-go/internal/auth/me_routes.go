package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// GET + PATCH /api/v1/me — routes/me.ts's first two routes. The response
// shape is contractual: web reads it field-by-field, so this struct's
// declaration order IS the JSON key order (id, displayName, handle,
// hasProfile, timezone, timezoneSource, inviteBudget).

const defaultTimezone = "UTC" // time/timezone.ts DEFAULT_TIMEZONE

type meResponse struct {
	ID          string  `json:"id"`
	DisplayName *string `json:"displayName"`
	Handle      *string `json:"handle"`
	// Whether /api/v1/profiles/{handle} will serve this account — false for
	// operators (§5.1). It exists so the shell can decide whether the name is
	// a link without guessing; it deliberately is not a URL.
	HasProfile bool   `json:"hasProfile"`
	Timezone   string `json:"timezone"`
	// 'set' | 'default': whether the zone above came from the column or from
	// the §15 fallback. The shell shows "choose your timezone" off this, not
	// off a string comparison with "UTC".
	TimezoneSource string `json:"timezoneSource"`
	// Design §12's platform-invite budget, 0 for everyone it was never
	// granted to.
	InviteBudget int `json:"inviteBudget"`
}

type meUserRow struct {
	ID          string
	DisplayName *string
	Handle      *string
	Timezone    *string
}

func registerMeRoutes(rt *httpx.Router, d *loginDeps) {
	rt.GET("/api/v1/me", func(w http.ResponseWriter, r *http.Request) {
		actor := ResolveActor(r, d.keys)

		// The policy question is asked BEFORE the lookup, unlike the other
		// routes here, because on this one the resource IS the actor. With the
		// lookup first, an unauthenticated request fell through to "user not
		// found" for the anonymous uuid — a 404 decided by an accident of
		// query results instead of by can().
		if !policy.Can(actor, "me:read", policy.Resource{UserID: &actor.ID}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		row, err := findMeUser(r.Context(), d.pool, actor.ID)
		if err != nil {
			d.fail(w, err)
			return
		}
		if row == nil {
			httpx.WriteMessage(w, http.StatusNotFound, "User not found: "+actor.ID)
			return
		}

		budget, err := remainingBudget(r.Context(), d.pool, actor.ID)
		if err != nil {
			d.fail(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, row.toMe(budget, hasStudentRole(actor.Roles)))
	})

	rt.PATCH("/api/v1/me", func(w http.ResponseWriter, r *http.Request) {
		actor := ResolveActor(r, d.keys)
		timezone, present := bodyFields(httpx.BodyOf(r))["timezone"]

		// Validated BEFORE the policy check and BEFORE any write: an invalid
		// zone must never reach the database, since every heatmap/streak query
		// downstream keys off this column (design §15).
		if !isValidTimeZone(timezone) {
			httpx.WriteMessage(w, http.StatusBadRequest,
				`Invalid timezone: `+stringifyForMessage(timezone, present)+
					`. Must be a real IANA time zone name (e.g. "America/Denver").`)
			return
		}
		tz := timezone.(string)

		if !policy.Can(actor, "me:update", policy.Resource{UserID: &actor.ID}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		row, err := updateMeTimezone(r.Context(), d.pool, actor.ID, tz)
		if err != nil {
			d.fail(w, err)
			return
		}
		if row == nil {
			httpx.WriteMessage(w, http.StatusNotFound, "User not found: "+actor.ID)
			return
		}

		budget, err := remainingBudget(r.Context(), d.pool, actor.ID)
		if err != nil {
			d.fail(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, row.toMe(budget, hasStudentRole(actor.Roles)))
	})
}

// toMe is toMeResponse: the §15 UTC fallback fills a null zone, and having a
// profile means being a student with a handle (§5.1 — operators have neither
// enrollments nor a public page). Note `??` vs truthiness kept apart exactly
// as TS has them: an empty-string column would show as "" but still source
// "default".
func (u *meUserRow) toMe(budget int, isStudent bool) meResponse {
	tz := defaultTimezone
	if u.Timezone != nil {
		tz = *u.Timezone
	}
	source := "default"
	if u.Timezone != nil && *u.Timezone != "" {
		source = "set"
	}
	return meResponse{
		ID:             u.ID,
		DisplayName:    u.DisplayName,
		Handle:         u.Handle,
		HasProfile:     isStudent && u.Handle != nil,
		Timezone:       tz,
		TimezoneSource: source,
		InviteBudget:   budget,
	}
}

func hasStudentRole(roles []string) bool {
	for _, r := range roles {
		if r == "student" {
			return true
		}
	}
	return false
}

func findMeUser(ctx context.Context, pool *db.Pool, id string) (*meUserRow, error) {
	var u meUserRow
	err := pool.QueryRow(ctx,
		`select id, display_name, handle, timezone from users where id = $1`, id).
		Scan(&u.ID, &u.DisplayName, &u.Handle, &u.Timezone)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func updateMeTimezone(ctx context.Context, pool *db.Pool, id, timezone string) (*meUserRow, error) {
	var u meUserRow
	err := pool.QueryRow(ctx,
		`update users set timezone = $2 where id = $1
   returning id, display_name, handle, timezone`, id, timezone).
		Scan(&u.ID, &u.DisplayName, &u.Handle, &u.Timezone)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// isValidTimeZone is time/timezone.ts: a real IANA identifier or nothing. TS
// asks Intl.supportedValuesOf('timeZone') because Intl would accept "+05:00";
// Go's LoadLocation special-cases "" (→UTC) and "Local", so those two are
// refused by hand and the zone database decides everything else — the same
// set Postgres's AT TIME ZONE resolves against.
func isValidTimeZone(value any) bool {
	name, isStr := value.(string)
	if !isStr || name == "" || name == "Local" {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

// stringifyForMessage is JSON.stringify inside the TS error template: absent
// stringifies to nothing there (the literal word), null stays "null", a zone
// keeps its quotes. Values reach here only through the JSON body parser, so
// Marshal always succeeds on them.
func stringifyForMessage(v any, present bool) string {
	if !present {
		return "undefined"
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "undefined"
	}
	return string(raw)
}

// remainingBudget is invites/issue.ts: sweep this issuer's expired invites
// back into their budget first (that UPDATE IS how "refunded on expiry"
// happens at all — no cron, and a read is the moment the number must be
// right), then report what is spendable.
func remainingBudget(ctx context.Context, pool *db.Pool, issuerID string) (int, error) {
	if _, err := pool.Exec(ctx, `with expired as (
       update invites
          set refunded_at = now()
        where budget_consumed
          and refunded_at is null
          and accepted_at is null
          and revoked_at is null
          and expires_at <= now()
          and ($1::uuid is null or issued_by = $1::uuid)
        returning issued_by
     ),
     per_issuer as (
       select issued_by, count(*)::int as units from expired where issued_by is not null group by issued_by
     ),
     credited as (
       update users u
          set platform_invite_budget = u.platform_invite_budget + p.units
         from per_issuer p
        where u.id = p.issued_by
       returning p.units
     )
     select coalesce(sum(units), 0)::text as refunded from credited`, issuerID); err != nil {
		return 0, err
	}

	var budget int
	err := pool.QueryRow(ctx, `select platform_invite_budget from users where id = $1`, issuerID).
		Scan(&budget)
	if errors.Is(err, pgx.ErrNoRows) { // TS: rows[0]?.… ?? 0
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return budget, nil
}
