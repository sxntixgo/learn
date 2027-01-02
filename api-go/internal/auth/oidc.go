package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	goidc "github.com/sxntixgo/gokit/oidc"

	"github.com/sxntixgo/gokit/accounts"
	"github.com/sxntixgo/gokit/audit"
	"github.com/sxntixgo/gokit/ssoconfig"

	"github.com/sxntixgo/learn/api-go/internal/httpx"
)

// Single sign-on (design §13), port of the retired Node implementation + routes/oidc.ts:
// the flow cookie carries state and PKCE verifier server-side; the callback
// trades the code for userinfo, and the groups in it say who gets in and as
// what (ssoaccount.go). Every failure lands on
// /login?sso_error=<code>, one code per thing the reader could act on.
//
// The OIDC protocol work (discovery, authorize URL, token exchange, userinfo)
// is github.com/sxntixgo/gokit/oidc's; this file keeps the routing, the error
// vocabulary and the cookie policy.

const (
	flowCookieName = "learn_oidc"
	flowCookiePath = "/api/v1/auth/oidc"
	// oidcCallbackPath is this package's own callback route, spelled once: the
	// registration below and SSORedirectURL's PUBLIC_URL fallback must never
	// disagree about what an IdP should be told.
	oidcCallbackPath = "/api/v1/auth/oidc/callback"
	// The cookie outlives nothing except a slow human: ten minutes is
	// generous for one redirect through the provider. It is both Max-Age and
	// — since gokit adopted sealed flow values — OpenFlow's freshness bound.
	flowTTLSeconds = 600
	flowTTL        = flowTTLSeconds * time.Second
	// `email` is the only claim we depend on; `openid profile email` is what
	// Authelia and Authentik both honour, Keycloak accepts too. The order is
	// part of the wire format: gokit's default joins a different one.
	oidcScope = "openid profile email"

	// ssoSession is the session data that marks a sign-in through the provider.
	ssoSession = "sso"

	// Fixed label the seal key is derived under (see flowKey).
	flowKeyMessage = "learn-oidc-flow"
)

type oidcConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURI  string
	Name         string
}

// oidcConfigFromEnv is the TS same: all four values or nothing; an empty
// OIDC_NAME falls back to "SSO".
func oidcConfigFromEnv() *oidcConfig {
	issuer := strings.TrimSpace(os.Getenv("OIDC_ISSUER"))
	clientID := strings.TrimSpace(os.Getenv("OIDC_CLIENT_ID"))
	clientSecret := strings.TrimSpace(os.Getenv("OIDC_CLIENT_SECRET"))
	redirectURI := strings.TrimSpace(os.Getenv("OIDC_REDIRECT_URI"))
	if issuer == "" || clientID == "" || clientSecret == "" || redirectURI == "" {
		return nil
	}
	name := strings.TrimSpace(os.Getenv("OIDC_NAME"))
	if name == "" {
		name = "SSO"
	}
	return &oidcConfig{issuer, clientID, clientSecret, redirectURI, name}
}

// SSOEnvSettings is oidcConfigFromEnv expressed as ssoconfig.Settings, so the
// process-wide manager sees EXACTLY what the env path would: enabled only when
// all four OIDC_* variables are set (a half-configured env offers no SSO), and with this app's label default and scope order —
// gokit's own defaults ("Continue with SSO", openid email profile) would
// change what the login page and the IdP request see.
func SSOEnvSettings() ssoconfig.Settings {
	config := oidcConfigFromEnv()
	if config == nil {
		return ssoconfig.Settings{}
	}
	return ssoconfig.Settings{
		Enabled: true, Issuer: config.Issuer, ClientID: config.ClientID,
		ClientSecret: config.ClientSecret, ButtonLabel: config.Name,
		Scopes: strings.Fields(oidcScope),
	}
}

// SSORedirectURL is the callback an IdP must send visitors back to — reported
// by /settings/sso and used for app-managed SSO. OIDC_REDIRECT_URI states it
// outright (env mode requires it); with only PUBLIC_URL set it is that origin
// plus this route's own path, so managing SSO in the admin screen needs one
// variable that says where the instance lives rather than a hand-written URL.
// Neither set means there is nothing to show: the screen offers an empty
// redirect URI, which is why .env.example tells operators to set one of them
// before configuring SSO in the app.
func SSORedirectURL() string {
	if explicit := strings.TrimSpace(os.Getenv("OIDC_REDIRECT_URI")); explicit != "" {
		return explicit
	}
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_URL")), "/")
	if base == "" {
		return ""
	}
	return base + oidcCallbackPath
}

// clientSecret is nil-safe: the flow seal key is computed at registration,
// when env config may be absent (a manager's SSO can still arrive later). The
// empty-string key guards no provider then — there is none until a save adds
// one, and by then APP_SECRET has taken over.
func (c *oidcConfig) clientSecret() string {
	if c == nil {
		return ""
	}
	return c.ClientSecret
}

// flowKey derives the flow cookie's seal key: HMAC-SHA256 with the client
// secret as key over a fixed label. Always 32 bytes — gokit's minimum seal
// length — whatever the secret's own length, and never the raw secret, so one
// credential is not used twice in two protocols.
func flowKey(clientSecret string) []byte {
	m := hmac.New(sha256.New, []byte(clientSecret))
	m.Write([]byte(flowKeyMessage)) // a *hmac.Hash never errors
	return m.Sum(nil)
}

// --- provider client ------------------------------------------------------------

// oidcClient is the seam registerOIDCRoutes talks to: exactly what gokit's
// *Provider offers, so production uses it directly and tests stand in for it.
type oidcClient interface {
	AuthCodeURL(ctx context.Context, f goidc.Flow, extra url.Values) (string, error)
	Exchange(ctx context.Context, code, verifier string) (*goidc.Token, error)
	Userinfo(ctx context.Context, accessToken string) (map[string]any, error)
}

var _ oidcClient = (*goidc.Provider)(nil)

// newOIDCClient builds the gokit provider for our config. Its default HTTP
// client times out at 10s — our old per-request budget exactly — and its
// discovery cache replaces the sync.Once this file used (which cached even a
// failed discovery forever).
func newOIDCClient(config oidcConfig) *goidc.Provider {
	return goidc.New(goidc.Config{
		Issuer:       config.Issuer,
		ClientID:     config.ClientID,
		ClientSecret: config.ClientSecret,
		RedirectURL:  config.RedirectURI,
		Scopes:       strings.Fields(oidcScope), // "openid profile email", our order
	})
}

// --- routes -----------------------------------------------------------------------

// registerOIDCRoutes mounts config, login and callback. With a manager the
// provider and label are resolved PER REQUEST (d.providerFor): saving new SSO
// settings swaps the live value in-process, so nothing here may cache one at
// registration any more. Without a manager this is the old env-only path:
// env either yields a provider or turns SSO off, once, at startup. The three
// endpoints all run before there is an actor — the provider's answer IS the
// authentication, so NoPolicy is honest here.
func registerOIDCRoutes(rt *httpx.Router, d *loginDeps) {
	config := oidcConfigFromEnv()
	var envClient oidcClient
	if config != nil {
		envClient = newOIDCClient(*config)
	}

	fail := func(w http.ResponseWriter, code string) {
		FlowCookieClear(w)
		redirectTo(w, "/login?sso_error="+code)
	}

	// d.provider answers "how does SSO work for THIS request": a manager's
	// live provider (nil while settings say off — or after an APP_SECRET
	// change made the stored secret unreadable, which ssoconfig treats as
	// off), else the env one resolved above. The label rides along: the
	// config endpoint shows it and the callback records it.
	d.provider = func() (oidcClient, string) {
		if d.ssoMgr != nil {
			if p := d.ssoMgr.Provider(); p != nil {
				return p, d.ssoMgr.ButtonLabel()
			}
			return nil, ""
		}
		if config == nil {
			return nil, ""
		}
		return envClient, config.Name
	}

	// sealKey: while a manager can rotate the client secret through a save,
	// the flow cookie must not ride on it — an in-flight login would die at
	// the callback with sso_expired. APP_SECRET (present exactly when a
	// manager is) is process-static and already guards the sealed settings;
	// without one this stays the env client secret's HMAC, as ever.
	sealKey := flowKey(config.clientSecret())
	if d.appSecret != "" {
		sealKey = flowKey(d.appSecret)
	}

	// failCallback is the callback's failure path with the audit trail wired
	// in: the sso_* codes are already short machine reasons, so they travel
	// into gokit's SignInFailed verbatim. The login route's failures (a broken
	// provider, SSO off) never got as far as an identity and stay unrecorded.
	failCallback := func(w http.ResponseWriter, r *http.Request, code string) {
		audit.Activity(r.Context(), d.auditSink, audit.Event{
			Type: audit.SignInFailed, Method: "oidc", Reason: code,
		})
		fail(w, code)
	}

	// GET /auth/oidc/config — whether to render the SSO button, and under what
	// label. Says nothing secret; anonymous by design.
	rt.GET("/api/v1/auth/oidc/config", func(w http.ResponseWriter, r *http.Request) {
		client, label := d.provider()
		res := struct {
			Enabled bool    `json:"enabled"`
			Name    *string `json:"name"`
		}{Enabled: client != nil}
		if client != nil {
			res.Name = &label
		}
		httpx.WriteJSON(w, http.StatusOK, res)
	})

	rt.GET("/api/v1/auth/oidc/login", func(w http.ResponseWriter, r *http.Request) {
		client, _ := d.provider()
		if client == nil {
			fail(w, "sso_disabled")
			return
		}
		// NewFlow sanitises `next` (gokit's SafeNext: a superset of the old
		// local-path rule — it also rejects control characters and schemes);
		// the redirect at the end of the callback can then use it unguarded.
		flow, err := goidc.NewFlow(r.URL.Query().Get("next"))
		if err != nil {
			fail(w, "sso_unavailable")
			return
		}
		target, err := client.AuthCodeURL(r.Context(), flow, nil)
		if err != nil {
			log.Printf("oidc: OIDC discovery failed: %v", err)
			fail(w, "sso_unavailable") // a broken provider is not the user's problem
			return
		}
		sealed, err := goidc.SealFlow(flow, sealKey)
		if err != nil {
			fail(w, "sso_unavailable")
			return
		}
		FlowCookieSet(w, sealed) // same cookie, same attrs; the value is now sealed
		redirectTo(w, target)
	})

	rt.GET(oidcCallbackPath, func(w http.ResponseWriter, r *http.Request) {
		client, label := d.provider()
		if client == nil {
			failCallback(w, r, "sso_disabled")
			return
		}
		q := r.URL.Query()
		// The provider's own error comes before anything of ours is examined:
		// the visitor denied consent, there is no flow to speak of.
		if q.Get("error") != "" {
			failCallback(w, r, "sso_denied")
			return
		}

		raw := ""
		if c, err := r.Cookie(flowCookieName); err == nil {
			raw = c.Value
		}
		// OpenFlow checks the HMAC seal (a plain or forged cookie fails),
		// that state and verifier are present, and that the flow is younger
		// than the cookie's own Max-Age.
		flow, err := goidc.OpenFlow(raw, sealKey, flowTTL)
		if err != nil {
			failCallback(w, r, "sso_expired") // no cookie, junk in it, or a state we did not start
			return
		}
		code, state := q.Get("code"), q.Get("state")
		// SameState is constant-time and refuses to match two empty values.
		if code == "" || !goidc.SameState(state, flow.State) {
			failCallback(w, r, "sso_state")
			return
		}

		ctx := r.Context()
		tok, err := client.Exchange(ctx, code, flow.Verifier)
		var claims map[string]any
		if err == nil {
			claims, err = client.Userinfo(ctx, tok.AccessToken)
		}
		if err != nil {
			log.Printf("oidc: OIDC code exchange or userinfo failed: %v", err)
			failCallback(w, r, "sso_failed") // never expose the provider's wording
			return
		}

		email := ""
		if e, isStr := claims["email"].(string); isStr {
			email = strings.ToLower(strings.TrimSpace(e))
		}
		if email == "" {
			failCallback(w, r, "sso_failed") // no address to match an account by
			return
		}
		// gokit's VerifiedEmail is the whole check: true or the string "true"
		// verified; a missing value and every other shape count as unverified.
		if _, err := goidc.VerifiedEmail(claims); err != nil {
			failCallback(w, r, "sso_unverified")
			return
		}

		role, err := d.roles.Resolve(claims)
		if err != nil { // rolemap.ErrNoGroup: a learn group is the ticket
			log.Printf("oidc: SSO sign-in refused: in no learn group")
			failCallback(w, r, "sso_no_group")
			return
		}
		username, _ := claims["preferred_username"].(string)
		userID, handle, role, status, created, err := ssoAccount(ctx, d.pool, email, username, role)
		if why := accounts.MaySignIn(status); err == nil && why != nil {
			failCallback(w, r, "sso_account_off")
			return
		}
		if err != nil {
			d.fail(w, err)
			return
		}
		if created {
			audit.Activity(ctx, d.auditSink, audit.Event{Type: audit.ActivityType, Action: "user.sso_create", UserID: userID, Target: role})
		}

		// The same session a password login starts. device: no label was
		// negotiated with the provider, so it gets the UA string — what the
		// refresh row used to hold when the client sent none.
		if _, s, err := d.sessions.Start(ctx, w, userID, sessionDevice(nil, r)); err != nil {
			d.fail(w, err)
			return
		} else {
			// /me reads this back: someone who came in this way has no use for
			// the password form.
			if err := d.sessStore.SetData(ctx, s.ID, []byte(ssoSession)); err != nil {
				d.fail(w, err)
				return
			}
			audit.Activity(ctx, d.auditSink, audit.Event{
				Type: audit.SignInOK, UserID: userID, Login: email, Method: "oidc", SessionID: ShortSessionID(s.ID),
			})
		}

		meta, _ := json.Marshal(oidcAuditMeta{Method: "oidc", Provider: label, Role: role})
		if _, err := d.pool.Exec(ctx,
			`insert into audit_log (actor_id, action, target, meta)
       values ($1, 'auth.login', $2, $3::jsonb)`,
			userID, handle, string(meta)); err != nil {
			d.fail(w, err)
			return
		}

		FlowCookieClear(w)
		redirectTo(w, flow.Next) // already sanitised on the way in
	})
}

// oidcAuditMeta is the SSO login audit meta: { method, provider, role }.
type oidcAuditMeta struct {
	Method   string `json:"method"`
	Provider string `json:"provider"`
	Role     string `json:"role"`
}

// redirectTo is reply.redirect(to, 302): a Location and an empty body.
func redirectTo(w http.ResponseWriter, to string) {
	w.Header().Set("Location", to)
	w.WriteHeader(http.StatusFound)
}

// FlowCookieSet/Clear are the OIDC state cookie: same hardening flags as the
// session cookie had in the JWT era, scoped to /api/v1/auth/oidc so only
// those two routes ever send it. (They moved here from cookies.go when the
// access/refresh pair did; the flow cookie outlived them.)
func FlowCookieSet(w http.ResponseWriter, value string) {
	w.Header().Add("Set-Cookie", fmt.Sprintf(
		"%s=%s; Max-Age=%d; Path=%s; HttpOnly; Secure; SameSite=Lax",
		flowCookieName, value, flowTTLSeconds, flowCookiePath))
}

func FlowCookieClear(w http.ResponseWriter) {
	w.Header().Add("Set-Cookie", clearedCookie(flowCookieName, flowCookiePath))
}

// @fastify/cookie's clearCookie is setCookie with an empty value and opts
// overridden by expires (epoch) plus maxAge 0 — and the package serializes
// Expires via toUTCString(), which for the epoch is that exact literal.
const clearedExpires = "Thu, 01 Jan 1970 00:00:00 GMT"

func clearedCookie(name, path string) string {
	return fmt.Sprintf("%s=; Max-Age=0; Path=%s; Expires=%s; HttpOnly; Secure; SameSite=Lax",
		name, path, clearedExpires)
}
