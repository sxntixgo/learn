package auth

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/sxntixgo/gokit/accounts"
	"github.com/sxntixgo/gokit/audit"
	"github.com/sxntixgo/gokit/rolemap"
	"github.com/sxntixgo/gokit/session"
	"github.com/sxntixgo/gokit/ssoconfig"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/password"
	"github.com/sxntixgo/learn/api-go/internal/policy"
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
	sessions    *session.Manager
	sessStore   session.Store
	auditSink   audit.Sink
	rateLimiter *LoginRateLimiter
	// ssoMgr is the live SSO settings (gokit ssoconfig), nil when APP_SECRET
	// is unset — then env config is the only source and /settings/sso is read-only.
	ssoMgr *ssoconfig.Manager
	// appSecret seals the OIDC flow cookie while a manager exists, so saving
	// settings (which rotates the CLIENT secret) cannot invalidate an
	// in-flight login. Empty falls back to the env client secret, as before.
	appSecret string
	// ssoActor resolves the admin actor for /settings/sso; Register wires it to
	// ResolveActor, tests inject a decided actor.
	ssoActor func(*http.Request) policy.Actor
	// provider is how SSO works right now: the client and its label, or nil
	// while it is off (oidc.go).
	provider func() (oidcClient, string)
	// accounts holds the rules of Settings, Users; registerLimiter is the
	// budget for registering, apart from the one for signing in (accounts.go).
	accounts        *accounts.Manager
	registerLimiter *LoginRateLimiter
	// roles maps the IdP's groups claim to a learn role (ssoaccount.go).
	roles rolemap.Map
}

// Register wires the whole of internal/auth onto the router: password login
// here, session-lifecycle routes in session_routes.go, OIDC in oidc.go and
// the admin SSO settings in adminsso.go — all share these deps and this
// order. The login limiter is built once for the set, because a failed
// sign-in attempt counts once regardless of which door it knocked on.
// sso may be nil (no APP_SECRET: env-only SSO); appSecret must then be empty.
func Register(rt *httpx.Router, pool *db.Pool, sessions *session.Manager, sessStore session.Store, auditSink audit.Sink, sso *ssoconfig.Manager, appSecret string) {
	d := &loginDeps{pool: pool, sessions: sessions, sessStore: sessStore, auditSink: auditSink, rateLimiter: NewLoginRateLimiter(RateLimitOptions{}), registerLimiter: NewLoginRateLimiter(RateLimitOptions{}), ssoMgr: sso, appSecret: appSecret, roles: ssoRolesFromEnv()}
	d.ssoActor = func(r *http.Request) policy.Actor { return ResolveActor(r, pool) }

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
			audit.Activity(r.Context(), d.auditSink, audit.Event{
				Type: audit.SignInFailed, Login: email, Method: "password", Reason: "rate_limited",
			})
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
			audit.Activity(r.Context(), d.auditSink, audit.Event{
				Type: audit.SignInFailed, Login: email, Method: "password", Reason: "bad_password",
			})
			httpx.WriteMessage(w, http.StatusUnauthorized, invalidCreds)
			return
		}

		d.rateLimiter.Reset(throttleKeys)

		// Said only now: before the password was right it would tell a stranger
		// that the account exists.
		if err := accounts.MaySignIn(user.Status); err != nil {
			audit.Activity(r.Context(), d.auditSink, audit.Event{
				Type: audit.SignInFailed, Login: email, Method: "password", Reason: "account_" + string(user.Status),
			})
			httpx.WriteMessage(w, http.StatusForbidden, sentence(err))
			return
		}

		if _, s, err := d.sessions.Start(r.Context(), w, user.ID, sessionDevice(deviceLabel, r)); err != nil {
			d.fail(w, err)
			return
		} else {
			audit.Activity(r.Context(), d.auditSink, audit.Event{
				Type: audit.SignInOK, UserID: user.ID, Login: email, Method: "password", SessionID: ShortSessionID(s.ID),
			})
		}

		meta, _ := json.Marshal(auditMeta{DeviceLabel: deviceLabel, Role: user.Role})
		if _, err := d.pool.Exec(r.Context(),
			`insert into audit_log (actor_id, action, target, meta)
       values ($1, 'auth.login', $2, $3::jsonb)`,
			user.ID, user.Handle, string(meta)); err != nil {
			d.fail(w, err)
			return
		}

		httpx.WriteJSON(w, http.StatusOK, loginResponse{User: *user.toSession()})
	})

	registerSessionRoutes(rt, d)
	registerOIDCRoutes(rt, d)
	registerSSOAdminRoutes(rt, d)
	registerAccountRoutes(rt, d)
	registerMeRoutes(rt, d)
}

// sessionDevice names the new session row: a normalized deviceLabel from the
// body when the client sent one (the devices list is its screen), else the UA
// string capped at 64 chars — what routes/auth.ts stored on the refresh row.
func sessionDevice(label *string, r *http.Request) string {
	if label != nil {
		return *label
	}
	ua := strings.TrimSpace(r.Header.Get("User-Agent"))
	if len([]rune(ua)) > maxDeviceLabelLen {
		return utf16Slice(ua, maxDeviceLabelLen)
	}
	return ua
}

// ShortSessionID is gokit's convention for putting a session in the audit
// trail without putting the session in it: first 12 hex chars of the ID hash.
func ShortSessionID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// sentence turns an error whose text is for people into one.
func sentence(err error) string {
	s := err.Error()
	return strings.ToUpper(s[:1]) + s[1:] + "."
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
	Role         string
	Status       accounts.Status
}

func (u *userRow) toSession() *sessionUser {
	return &sessionUser{ID: u.ID, Email: u.Email, Handle: u.Handle, DisplayName: u.DisplayName, Role: u.Role}
}

// sessionUser is what a sign-in answers with.
type sessionUser struct {
	ID          string  `json:"id"`
	Email       *string `json:"email"`
	Handle      *string `json:"handle"`
	DisplayName *string `json:"displayName"`
	Role        string  `json:"role"`
}

// auditMeta is what the audit log keeps of a sign-in.
type auditMeta struct {
	DeviceLabel *string `json:"deviceLabel"`
	Role        string  `json:"role"`
}

func findUserByEmail(ctx context.Context, pool *db.Pool, email string) (*userRow, error) {
	var u userRow
	err := pool.QueryRow(ctx,
		`select id, email, handle, display_name, coalesce(password_hash, ''), role, status from users where email = $1`,
		email).
		Scan(&u.ID, &u.Email, &u.Handle, &u.DisplayName, &u.PasswordHash, &u.Role, &u.Status)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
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

// clientIP is request.ip as Fastify would see it: the socket peer when trust
// proxy is off (the contract environment's setting), an X-Forwarded-For hop
// resolved by httpx.ClientIP once API_TRUST_PROXY configures it.
func clientIP(r *http.Request) string {
	return httpx.ClientIP(r)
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
