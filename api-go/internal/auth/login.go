package auth

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/password"
)

// POST /api/v1/auth/login — routes/auth.ts's login route, order of operations
// intact: shape checks (never an oracle), limiter check BEFORE any lookup or
// hashing (no CPU sink for a locked-out attacker), unconditional verify (no
// email-existence timing oracle), session start, audit.

const (
	maxEmailLength    = 254 // routes/auth.ts MAX_EMAIL_LENGTH
	maxDeviceLabelLen = 64  // routes/auth.ts MAX_DEVICE_LABEL_LENGTH
	invalidCreds      = "Invalid email or password."
)

type loginDeps struct {
	pool        *db.Pool
	keys        *Keys
	rateLimiter *LoginRateLimiter
}

// Register wires POST /api/v1/auth/login. The refresh/logout routes stay on
// the Node side for now; only what bootstrap's lifecycle test drives moves
// first (setup.test.ts logs in after claiming).
func Register(rt *httpx.Router, pool *db.Pool, keys *Keys) {
	d := &loginDeps{pool: pool, keys: keys, rateLimiter: NewLoginRateLimiter(RateLimitOptions{})}

	rt.POST("/api/v1/auth/login", func(w http.ResponseWriter, r *http.Request) {
		body := bodyFields(httpx.BodyOf(r))

		var emailPtr, passwordPtr *string
		if v, ok := body["email"].(string); ok {
			t := strings.ToLower(strings.TrimSpace(v))
			emailPtr = &t
		}
		if v, ok := body["password"].(string); ok {
			passwordPtr = &v
		}
		deviceLabel := normalizeDeviceLabel(body["deviceLabel"])

		// Shape errors answer before anything else and do not depend on
		// whether the account exists, so they are not an oracle. email.length
		// in JS counts UTF-16 code units, hence UTF16Len here too.
		if emailPtr == nil || *emailPtr == "" || httpx.UTF16Len(*emailPtr) > maxEmailLength || passwordPtr == nil {
			httpx.WriteMessage(w, http.StatusBadRequest, "email and password are required.")
			return
		}
		email, pass := *emailPtr, *passwordPtr
		if httpx.UTF16Len(pass) > password.MaxPasswordLength {
			httpx.WriteMessage(w, http.StatusBadRequest,
				"password must be at most "+strconv.Itoa(password.MaxPasswordLength)+" characters.")
			return
		}

		throttleKeys := limitKeys(r, email)
		decision := d.rateLimiter.Check(throttleKeys)
		if !decision.Allowed {
			// Checked BEFORE the lookup and the hash, so a locked-out attacker
			// cannot use the endpoint as a CPU sink either.
			w.Header().Set("Retry-After", strconv.Itoa(decision.RetryAfterSeconds))
			httpx.WriteMessage(w, http.StatusTooManyRequests, "Too many login attempts. Try again later.")
			return
		}

		user, err := findUserByEmail(r.Context(), d.pool, email)
		if err != nil {
			d.fail(w, err)
			return
		}

		stored := ""
		if user != nil {
			stored = user.PasswordHash
		}
		// Called unconditionally: same work and shape whether or not the email
		// exists — and an unusable stored hash (NULL included) never verifies.
		ok, _ := password.Verify(pass, stored)
		if user == nil || !ok {
			d.rateLimiter.RecordFailure(throttleKeys)
			httpx.WriteMessage(w, http.StatusUnauthorized, invalidCreds)
			return
		}

		d.rateLimiter.Reset(throttleKeys)

		roles, err := loadRoles(r.Context(), d.pool, user.ID)
		if err != nil {
			d.fail(w, err)
			return
		}

		if err := startSession(r.Context(), d.pool, d.keys, w, user.ID, roles, deviceLabel, time.Now()); err != nil {
			d.fail(w, err)
			return
		}

		meta, _ := json.Marshal(auditMeta{DeviceLabel: deviceLabel, Roles: roles})
		if _, err := d.pool.Exec(r.Context(),
			`insert into audit_log (actor_id, action, target, meta)
       values ($1, 'auth.login', $2, $3::jsonb)`,
			user.ID, user.Handle, string(meta)); err != nil {
			d.fail(w, err)
			return
		}

		httpx.WriteJSON(w, http.StatusOK, loginResponse{User: *user.toSession(roles)})
	})

	registerSessionRoutes(rt, d)
	registerOIDCRoutes(rt, d)
	registerMeRoutes(rt, d)
}

// loginResponse is { user }: struct fields marshal in declaration order like
// the JS literal.
type loginResponse struct {
	User sessionUser `json:"user"`
}

// fail is Fastify's unhandled-error path: the message inside its 500 envelope.
func (d *loginDeps) fail(w http.ResponseWriter, err error) {
	log.Printf("login: %v", err)
	httpx.WriteError(w, httpx.NewFrameworkError(http.StatusInternalServerError, err.Error()))
}

type userRow struct {
	ID           string
	Email        *string
	Handle       *string
	DisplayName  *string
	PasswordHash string
}

func (u *userRow) toSession(roles []string) *sessionUser {
	return &sessionUser{ID: u.ID, Email: u.Email, Handle: u.Handle, DisplayName: u.DisplayName, Roles: roles}
}

// sessionUser is sessionUser(): key order id,email,handle,displayName,roles.
type sessionUser struct {
	ID          string   `json:"id"`
	Email       *string  `json:"email"`
	Handle      *string  `json:"handle"`
	DisplayName *string  `json:"displayName"`
	Roles       []string `json:"roles"`
}

// auditMeta is the meta jsonb: { deviceLabel, roles } in that order.
type auditMeta struct {
	DeviceLabel *string  `json:"deviceLabel"`
	Roles       []string `json:"roles"`
}

func findUserByEmail(ctx context.Context, pool *db.Pool, email string) (*userRow, error) {
	var u userRow
	err := pool.QueryRow(ctx,
		`select id, email, handle, display_name, coalesce(password_hash, '') from users where email = $1`,
		email).
		Scan(&u.ID, &u.Email, &u.Handle, &u.DisplayName, &u.PasswordHash)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// knownRoles is can.ts's KNOWN_ROLES: nothing outside the vocabulary may
// reach a token claim, whatever a future signer puts in user_roles.
var knownRoles = map[string]bool{"student": true, "teacher": true, "admin": true}

func loadRoles(ctx context.Context, pool *db.Pool, userID string) ([]string, error) {
	rows, err := pool.Query(ctx, `select role from user_roles where user_id = $1 order by role`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	roles := []string{} // never null on the wire: loadRoles returns [] for none
	for rows.Next() {
		var role string
		if err := rows.Scan(&role); err != nil {
			return nil, err
		}
		if knownRoles[role] {
			roles = append(roles, role)
		}
	}
	return roles, rows.Err()
}

// startSession is routes/auth.ts startSession: supersede this device's old
// family, mint a refresh row and an access token, set both cookies. `now` is
// injectable so a test can pin iat/exp exactly; production passes time.Now.
func startSession(ctx context.Context, pool *db.Pool, keys *Keys, w http.ResponseWriter,
	userID string, roles []string, deviceLabel *string, now time.Time) error {
	if err := RevokeDeviceSessions(ctx, pool, userID, deviceLabel); err != nil {
		return err
	}
	refreshToken, expiresAt, err := IssueRefreshToken(ctx, pool, userID, deviceLabel)
	if err != nil {
		return err
	}
	accessToken, err := SignAccessToken(keys, userID, roles, AccessTokenTTLSeconds, now.Unix())
	if err != nil {
		return err
	}
	// like setSessionCookies, which samples the clock AFTER issuing the row:
	// the cookie must die with the family, not a hair before it.
	SetSessionCookies(w, accessToken, refreshToken, expiresAt, time.Now())
	return nil
}

// limitKeys: the client address and the account being reached for. Both,
// always — either alone has a trivial workaround (rate-limit.ts). The ip is
// the socket peer because G1 boots with trust proxy unset, as the contract
// environment does; XFF resolution arrives with API_TRUST_PROXY support.
func limitKeys(r *http.Request, email string) []string {
	keys := []string{"ip:" + clientIP(r)}
	if email != "" {
		keys = append(keys, "account:"+email)
	}
	return keys
}

// clientIP is the socket peer without its port (G1 boots with trust proxy
// unset, as the contract environment does; XFF resolution arrives with
// API_TRUST_PROXY support). Bracketed IPv6 keeps its brackets off.
func clientIP(r *http.Request) string {
	ip := r.RemoteAddr
	if i := strings.LastIndex(ip, ":"); i != -1 && !strings.Contains(ip[i+1:], "]") {
		ip = ip[:i]
	}
	return strings.TrimPrefix(strings.TrimSuffix(ip, "]"), "[")
}

// normalizeDeviceLabel: labels are echoed back in a future sessions screen;
// keep them boring. Control characters go first (JS [\u0000-\u001f\u007f]),
// then trim, then the 64-character slice — UTF-16 units to match .slice().
func normalizeDeviceLabel(raw any) *string {
	s, ok := raw.(string)
	if !ok {
		return nil
	}
	cleaned := strings.Map(func(r rune) rune {
		if r <= 0x1f || r == 0x7f {
			return -1
		}
		return r
	}, s)
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return nil
	}
	label := utf16Slice(cleaned, maxDeviceLabelLen)
	return &label
}

// utf16Slice is JS s.slice(0,maxUnits): cuts by UTF-16 code units, so a non-
// BMP character (surrogate pair = 2 units) never gets halved.
func utf16Slice(s string, maxUnits int) string {
	units := 0
	for i, r := range s {
		size := 1
		if r > 0xFFFF {
			size = 2
		}
		if units+size > maxUnits {
			return s[:i]
		}
		units += size
	}
	return s
}

// bodyFields views the parsed body as routes do: field reads on anything that
// is not an object (absent body included) see nothing, exactly like JS
// property access on undefined or a string.
func bodyFields(b httpx.Body) map[string]any {
	if m, ok := b.Value.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}
