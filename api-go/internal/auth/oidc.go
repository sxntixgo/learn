package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/httpx"
)

// Single sign-on (design §13), port of the retired Node implementation + routes/oidc.ts:
// the flow cookie carries state and PKCE verifier server-side; the callback
// trades the code for userinfo and matches it to an EXISTING account by
// e-mail — this API never creates a user over SSO. Every failure lands on
// /login?sso_error=<code>, one code per thing the reader could act on.

const (
	flowCookieName = "learn_oidc"
	flowCookiePath = "/api/v1/auth/oidc"
	// The cookie outlives nothing except a slow human: ten minutes is
	// generous for one redirect through the provider.
	flowTTLSeconds = 600
	// `email` is the only claim we depend on; `openid profile email` is what
	// Authelia and Authentik both honour, Keycloak accepts too.
	oidcScope = "openid profile email"

	oidcTimeout = 10 * time.Second // TIMEOUT_MS: every upstream call gets ten seconds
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

// --- flow cookie -------------------------------------------------------------

type oidcFlow struct {
	State    string `json:"state"`
	Verifier string `json:"verifier"`
	Next     string `json:"next"`
}

// base64url(JSON) of the flow — encodeFlow; decodeFlow rejects anything else,
// including a valid object missing state or verifier.
func encodeFlow(f oidcFlow) (string, error) {
	raw, err := json.Marshal(f)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func decodeFlow(v string) (*oidcFlow, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(v)
	if err != nil {
		return nil, false
	}
	var parsed struct {
		State    *string `json:"state"`
		Verifier *string `json:"verifier"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.State == nil || parsed.Verifier == nil {
		return nil, false
	}
	f := oidcFlow{State: *parsed.State, Verifier: *parsed.Verifier}
	// next is optional in the TS decoder (`flow.next` may be undefined; the
	// redirect then gets undefined → Fastify redirects to ""? no — newFlow
	// always stores a sanitised string; decode keeps whatever was there).
	var withNext struct {
		Next *string `json:"next"`
	}
	_ = json.Unmarshal(raw, &withNext)
	if withNext.Next != nil {
		f.Next = *withNext.Next
	}
	return &f, true
}

// safeNextPath is the TS same: only a site-relative path we will send the
// browser to; everything else (absolute URLs, protocol-relative //host, any
// backslash) becomes "/".
func safeNextPath(raw string) string {
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") ||
		strings.ContainsRune(raw, '\\') {
		return "/"
	}
	return raw
}

const flowRandomBytes = 24 // 18 bytes → 24 base64url characters, like randomB64Url()

func randomB64url() (string, error) {
	raw := make([]byte, flowRandomBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// newFlow is the TS same: fresh state + PKCE verifier, `next` sanitised into
// the cookie; challenge is S256 — base64url(sha256(verifier)), never plain.
func newFlow(next string) (oidcFlow, string, error) {
	state, err := randomB64url()
	if err != nil {
		return oidcFlow{}, "", err
	}
	verifier, err := randomB64url()
	if err != nil {
		return oidcFlow{}, "", err
	}
	f := oidcFlow{State: state, Verifier: verifier, Next: safeNextPath(next)}
	cookie, err := encodeFlow(f)
	return f, cookie, err
}

func challengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// sameState compares the cookie's state with the provider's. Both came from
// untrusted input (the browser replays one, the query string carries the
// other), and neither is secret on its own — only matching them proves the
// redirect is the one we started.
func sameState(a, b string) bool { return a == b }

// --- provider client ------------------------------------------------------------

type oidcClient interface {
	discover(ctx context.Context) (map[string]string, error)
	exchangeCode(ctx context.Context, code, verifier string) (string, error)
	userinfo(ctx context.Context, accessToken string) (map[string]any, error)
}

// httpOidcClient is the TS one: discovery cached per client — including its
// failure, because that is what caching a rejected promise does — the
// returned issuer must equal the configured one. Plain net/http; no new
// dependency for three GET/POSTs.
type httpOidcClient struct {
	config oidcConfig
	once   sync.Once
	doc    map[string]string
	err    error
}

func badStatus(res *http.Response, endpoint string) error {
	return errors.New("OIDC provider answered " + res.Status + " for " + endpoint)
}

func (c *httpOidcClient) discover(ctx context.Context) (map[string]string, error) {
	c.once.Do(func() {
		endpoint := strings.TrimRight(c.config.Issuer, "/") + "/.well-known/openid-configuration"
		reqCtx, cancel := context.WithTimeout(ctx, oidcTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
		if err != nil {
			c.err = err
			return
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			c.err = err
			return
		}
		defer res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			c.err = badStatus(res, endpoint)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
			c.err = err
			return
		}
		doc := map[string]string{}
		for k, v := range body {
			if s, ok := v.(string); ok {
				doc[k] = s
			}
		}
		if doc["issuer"] != c.config.Issuer {
			c.err = errors.New("OIDC issuer mismatch: " + doc["issuer"] + " is not " + c.config.Issuer)
			return
		}
		c.doc = doc
	})
	return c.doc, c.err
}

func (c *httpOidcClient) exchangeCode(ctx context.Context, code, verifier string) (string, error) {
	doc, err := c.discover(ctx)
	if err != nil {
		return "", err
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {c.config.RedirectURI},
		"code_verifier": {verifier},
	}
	reqCtx, cancel := context.WithTimeout(ctx, oidcTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, doc["token_endpoint"],
		strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	basic := base64.StdEncoding.EncodeToString([]byte(c.config.ClientID + ":" + c.config.ClientSecret))
	req.Header.Set("Authorization", "Basic "+basic)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", badStatus(res, doc["token_endpoint"])
	}
	var body struct {
		AccessToken *string `json:"access_token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		return "", err
	}
	if body.AccessToken == nil {
		return "", errors.New("OIDC token response has no access_token")
	}
	return *body.AccessToken, nil
}

func (c *httpOidcClient) userinfo(ctx context.Context, accessToken string) (map[string]any, error) {
	doc, err := c.discover(ctx)
	if err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, oidcTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, doc["userinfo_endpoint"], nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, badStatus(res, doc["userinfo_endpoint"])
	}
	var claims map[string]any
	if err := json.NewDecoder(res.Body).Decode(&claims); err != nil {
		return nil, err
	}
	return claims, nil
}

// --- routes -----------------------------------------------------------------------

// registerOIDCRoutes is registerOidcRoutes: config and client are resolved
// once at registration (env either yields a provider or turns SSO off), the
// three endpoints all run before there is an actor — the provider's answer
// IS the authentication, so NoPolicy is honest here.
func registerOIDCRoutes(rt *httpx.Router, d *loginDeps) {
	config := oidcConfigFromEnv()
	var client oidcClient
	if config != nil {
		client = &httpOidcClient{config: *config}
	}

	fail := func(w http.ResponseWriter, code string) {
		FlowCookieClear(w)
		redirectTo(w, "/login?sso_error="+code)
	}

	// GET /auth/oidc/config — whether to render the SSO button, and under what
	// label. Says nothing secret; anonymous by design.
	rt.GET("/api/v1/auth/oidc/config", func(w http.ResponseWriter, r *http.Request) {
		res := struct {
			Enabled bool    `json:"enabled"`
			Name    *string `json:"name"`
		}{Enabled: config != nil}
		if config != nil {
			res.Name = &config.Name
		}
		httpx.WriteJSON(w, http.StatusOK, res)
	})

	rt.GET("/api/v1/auth/oidc/login", func(w http.ResponseWriter, r *http.Request) {
		if config == nil || client == nil {
			fail(w, "sso_disabled")
			return
		}
		doc, err := client.discover(r.Context())
		if err != nil {
			log.Printf("oidc: OIDC discovery failed: %v", err)
			fail(w, "sso_unavailable") // a broken provider is not the user's problem
			return
		}
		endpoint := doc["authorization_endpoint"]
		if endpoint == "" {
			fail(w, "sso_unavailable")
			return
		}

		flow, encoded, err := newFlow(safeNextPath(r.URL.Query().Get("next")))
		if err != nil {
			fail(w, "sso_unavailable")
			return
		}
		FlowCookieSet(w, encoded)

		// URLSearchParams.toString() keeps insertion order; url.Values.Encode()
		// would sort. The provider only needs the set — but so does anyone
		// diffing against a working login, so keep it faithful.
		qs := strings.Join([]string{
			"response_type=code",
			"client_id=" + url.QueryEscape(config.ClientID),
			"redirect_uri=" + url.QueryEscape(config.RedirectURI),
			"scope=" + url.QueryEscape(oidcScope),
			"state=" + url.QueryEscape(flow.State),
			"code_challenge=" + url.QueryEscape(challengeOf(flow.Verifier)),
			"code_challenge_method=S256",
		}, "&")
		redirectTo(w, endpoint+"?"+qs)
	})

	rt.GET("/api/v1/auth/oidc/callback", func(w http.ResponseWriter, r *http.Request) {
		if config == nil || client == nil {
			fail(w, "sso_disabled")
			return
		}
		q := r.URL.Query()
		// The provider's own error comes before anything of ours is examined:
		// the visitor denied consent, there is no flow to speak of.
		if q.Get("error") != "" {
			fail(w, "sso_denied")
			return
		}

		raw := ""
		if c, err := r.Cookie(flowCookieName); err == nil {
			raw = c.Value
		}
		flow, okFlow := decodeFlow(raw)
		if !okFlow {
			fail(w, "sso_expired") // no cookie, junk in it, or a state we did not start
			return
		}
		code, state := q.Get("code"), q.Get("state")
		if code == "" || !sameState(state, flow.State) {
			fail(w, "sso_state")
			return
		}

		ctx := r.Context()
		accessToken, err := client.exchangeCode(ctx, code, flow.Verifier)
		var claims map[string]any
		if err == nil {
			claims, err = client.userinfo(ctx, accessToken)
		}
		if err != nil {
			log.Printf("oidc: OIDC code exchange or userinfo failed: %v", err)
			fail(w, "sso_failed") // never expose the provider's wording
			return
		}

		email := ""
		if e, isStr := claims["email"].(string); isStr {
			email = strings.ToLower(strings.TrimSpace(e))
		}
		if email == "" {
			fail(w, "sso_failed") // no address to match an account by
			return
		}
		if verified, present := claims["email_verified"]; present && verified == false {
			fail(w, "sso_unverified") // explicit false only: absent is not "unverified"
			return
		}

		var userID string
		var handle *string
		err = d.pool.QueryRow(ctx, `select id, handle from users where email = $1`, email).
			Scan(&userID, &handle)
		if errors.Is(err, pgx.ErrNoRows) {
			log.Printf("oidc: OIDC sign-in for an e-mail with no account here")
			fail(w, "sso_no_account") // the one thing the visitor may be told: ask for an invite
			return
		} else if err != nil {
			d.fail(w, err)
			return
		}

		roles, err := loadRoles(ctx, d.pool, userID)
		if err != nil {
			d.fail(w, err)
			return
		}
		// deviceLabel null: the provider did not send one and guessing beats
		// nothing. Same session a password login starts.
		if err := startSession(ctx, d.pool, d.keys, w, userID, roles, nil, time.Now()); err != nil {
			d.fail(w, err)
			return
		}

		meta, _ := json.Marshal(oidcAuditMeta{Method: "oidc", Provider: config.Name, Roles: roles})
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

// oidcAuditMeta is the SSO login audit meta: { method, provider, roles }.
type oidcAuditMeta struct {
	Method   string   `json:"method"`
	Provider string   `json:"provider"`
	Roles    []string `json:"roles"`
}

// redirectTo is reply.redirect(to, 302): a Location and an empty body.
func redirectTo(w http.ResponseWriter, to string) {
	w.Header().Set("Location", to)
	w.WriteHeader(http.StatusFound)
}
