package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	goidc "github.com/sxntixgo/gokit/oidc"

	"github.com/sxntixgo/learn/api-go/internal/httpx"
)

// OIDC is tested end to end against a fake provider (httptest.Server): the
// login redirect, the sealed flow cookie, and one test per sso_error code the
// callback can produce before it reaches the database. The no-provider paths
// are covered by e2e-api/oidc.test.ts; success needs a real users row and is
// exercised there through the contract harness instead.

const (
	testClientID     = "learn-test"
	testClientSecret = "fake-client-secret-not-a-real-credential"
)

// fakeIdP answers discovery, token and userinfo like a minimal OIDC provider;
// zero-value fields mean "answer normally".
type fakeIdP struct {
	tokenStatus    int            // non-zero: status the token endpoint answers with
	userinfoClaims map[string]any // nil: {"email": "user@example.invalid"}
	userinfoStatus int            // non-zero: status the userinfo endpoint answers with
	badDiscovery   bool           // discovery answers 500, standing in for a dead provider
}

func (p *fakeIdP) serve(t *testing.T) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			if p.badDiscovery {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{
				"issuer":                 srv.URL,
				"authorization_endpoint": srv.URL + "/authorize",
				"token_endpoint":         srv.URL + "/token",
				"userinfo_endpoint":      srv.URL + "/userinfo",
			})
		case "/token":
			if p.tokenStatus != 0 {
				w.WriteHeader(p.tokenStatus)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"access_token": "fake-access-token"})
		case "/userinfo":
			if r.Header.Get("Authorization") != "Bearer fake-access-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if p.userinfoStatus != 0 {
				w.WriteHeader(p.userinfoStatus)
				return
			}
			claims := p.userinfoClaims
			if claims == nil {
				claims = map[string]any{"email": "user@example.invalid"}
			}
			json.NewEncoder(w).Encode(claims)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// configureOIDC points the env at the fake provider and registers only the
// OIDC routes; every path these tests take fails before touching d.pool, so a
// zero-value loginDeps is enough.
func configureOIDC(t *testing.T, idp *fakeIdP) *httpx.Router {
	t.Helper()
	srv := idp.serve(t)
	t.Setenv("OIDC_ISSUER", srv.URL)
	t.Setenv("OIDC_CLIENT_ID", testClientID)
	t.Setenv("OIDC_CLIENT_SECRET", testClientSecret)
	t.Setenv("OIDC_REDIRECT_URI", srv.URL+"/callback")
	rt := httpx.NewRouter()
	registerOIDCRoutes(rt, &loginDeps{})
	return rt
}

func get(t *testing.T, rt *httpx.Router, path string, cookies map[string]string) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for name, value := range cookies {
		req.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, req)
	return rec.Result()
}

// locationAndCleared asserts the shared failure shape: a 302 to /login with
// this sso_error code, an empty body and the flow cookie cleared.
func locationAndCleared(t *testing.T, res *http.Response, want string) {
	t.Helper()
	if got := res.Header.Get("Location"); got != want {
		t.Errorf("Location = %q, want %q", got, want)
	}
	for _, c := range res.Cookies() {
		if c.Name == flowCookieName && c.Value != "" {
			t.Errorf("flow cookie must be cleared on failure, got value %q", c.Value)
		}
	}
	res.Body.Close()
}

func TestFlowKeyDerivation(t *testing.T) {
	// The task pins the key: HMAC-SHA256(OIDC_CLIENT_SECRET, "learn-oidc-flow"),
	// always 32 bytes — gokit's minimum accepted seal length.
	want := hmac.New(sha256.New, []byte("s3cr3t"))
	want.Write([]byte("learn-oidc-flow"))
	if got := flowKey("s3cr3t"); !hmac.Equal(got, want.Sum(nil)) || len(got) != 32 {
		t.Errorf("flowKey = %x, want HMAC-SHA256(secret, \"learn-oidc-flow\") (%x)", got, want.Sum(nil))
	}
}

func TestOIDCLoginRedirectsToProviderWithSealedCookie(t *testing.T) {
	rt := configureOIDC(t, &fakeIdP{})

	res := get(t, rt, "/api/v1/auth/oidc/login?next=/courses/go-basics", nil)
	defer res.Body.Close()
	if res.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302", res.StatusCode)
	}
	loc, err := url.Parse(res.Header.Get("Location"))
	if err != nil || loc.Path != "/authorize" {
		t.Fatalf("Location = %q, want the provider's authorize endpoint", res.Header.Get("Location"))
	}
	q := loc.Query()
	want := map[string]string{
		"response_type":         "code",
		"client_id":             testClientID,
		"redirect_uri":          "http://" + loc.Host + "/callback",
		"scope":                 oidcScope, // the Authelia/Authentik/Keycloak-friendly set
		"code_challenge_method": "S256",
	}
	for k, v := range want {
		if got := q.Get(k); got != v {
			t.Errorf("authorize query %s = %q, want %q", k, got, v)
		}
	}

	var sealed string
	for _, c := range res.Cookies() {
		if c.Name == flowCookieName {
			sealed = c.Value
			if c.Path != flowCookiePath || !c.Secure || !c.HttpOnly || c.MaxAge != 600 {
				t.Errorf("flow cookie attrs: path=%q secure=%v httpOnly=%v maxAge=%d",
					c.Path, c.Secure, c.HttpOnly, c.MaxAge)
			}
		}
	}
	if sealed == "" {
		t.Fatal("no flow cookie was set")
	}
	flow, err := goidc.OpenFlow(sealed, flowKey(testClientSecret), 10*time.Minute)
	if err != nil {
		t.Fatalf("the login cookie must be a sealed flow under the client-secret key: %v", err)
	}
	if q.Get("state") != flow.State || q.Get("code_challenge") != goidc.PKCEChallenge(flow.Verifier) {
		t.Error("authorize URL carries state/PKCE challenge that do not match the sealed flow")
	}
	if flow.Next != "/courses/go-basics" {
		t.Errorf("flow Next = %q, want the requested path", flow.Next)
	}
}

func TestOIDCLoginSanitisesNext(t *testing.T) {
	rt := configureOIDC(t, &fakeIdP{})
	for _, tc := range []struct{ raw, want string }{
		{"//evil.test/x", "/"},      // protocol-relative stays out
		{"/a\\b", "/"},              // any backslash
		{"https://evil.test/", "/"}, // absolute URL
		{"", "/"},
		{"/courses/x?tab=1#top", "/courses/x?tab=1#top"}, // query and fragment survive
	} {
		res := get(t, rt, "/api/v1/auth/oidc/login?next="+url.QueryEscape(tc.raw), nil)
		flowCookie := ""
		for _, c := range res.Cookies() {
			if c.Name == flowCookieName {
				flowCookie = c.Value
			}
		}
		res.Body.Close()
		flow, err := goidc.OpenFlow(flowCookie, flowKey(testClientSecret), 10*time.Minute)
		if err != nil {
			t.Fatalf("next=%q: cookie must seal: %v", tc.raw, err)
		}
		if flow.Next != tc.want {
			t.Errorf("next=%q sanitised to %q, want %q", tc.raw, flow.Next, tc.want)
		}
	}
}

func TestOIDCLoginDiscoveryFailure(t *testing.T) {
	rt := configureOIDC(t, &fakeIdP{badDiscovery: true})
	res := get(t, rt, "/api/v1/auth/oidc/login", nil)
	locationAndCleared(t, res, "/login?sso_error=sso_unavailable")
}

// callbackFlow returns a fresh sealed flow cookie (and its state) as the real
// login route would have set them.
func callbackFlow(t *testing.T) (cookie, state string) {
	t.Helper()
	flow, err := goidc.NewFlow("/")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := goidc.SealFlow(flow, flowKey(testClientSecret))
	if err != nil {
		t.Fatal(err)
	}
	return sealed, flow.State
}

func TestOIDCCallbackProviderError(t *testing.T) {
	rt := configureOIDC(t, &fakeIdP{})
	res := get(t, rt, "/api/v1/auth/oidc/callback?error=access_denied&state=x", nil)
	locationAndCleared(t, res, "/login?sso_error=sso_denied") // the provider's answer outranks our flow checks
}

func TestOIDCCallbackRefusesUnsealedOrForeignCookies(t *testing.T) {
	rt := configureOIDC(t, &fakeIdP{})

	// The pre-gokit cookie was plain base64url(JSON): it must no longer be trusted.
	old, err := json.Marshal(struct {
		State    string `json:"state"`
		Verifier string `json:"verifier"`
		Next     string `json:"next"`
	}{"s", "v", "/"})
	if err != nil {
		t.Fatal(err)
	}
	forged := base64.RawURLEncoding.EncodeToString(old)

	flow, err := goidc.NewFlow("/")
	if err != nil {
		t.Fatal(err)
	}
	wrongKey, err := goidc.SealFlow(flow, flowKey("some-other-secret"))
	if err != nil {
		t.Fatal(err)
	}

	stale := flow
	stale.Created = time.Now().Add(-11 * time.Minute) // older than the cookie's own Max-Age
	expired, err := goidc.SealFlow(stale, flowKey(testClientSecret))
	if err != nil {
		t.Fatal(err)
	}

	for name, cookie := range map[string]string{
		"none":     "",
		"junk":     "not-a-flow",
		"plain":    forged, // the old unsigned format is a forgery now
		"wrongkey": wrongKey,
		"stale":    expired,
	} {
		res := get(t, rt, "/api/v1/auth/oidc/callback?code=c&state="+flow.State,
			map[string]string{flowCookieName: cookie})
		if got := res.Header.Get("Location"); got != "/login?sso_error=sso_expired" {
			t.Errorf("%s cookie: Location = %q, want sso_expired", name, got)
		}
		res.Body.Close()
	}
}

func TestOIDCCallbackStateMismatch(t *testing.T) {
	rt := configureOIDC(t, &fakeIdP{})
	cookie, _ := callbackFlow(t)

	// wrong state, absent state (SameState never matches two empties) and an
	// empty code all end the attempt here. The matching-state success path
	// needs a users row; see the header comment.
	for _, query := range []string{"code=c&state=wrong", "state=", "code=&state=x"} {
		res := get(t, rt, "/api/v1/auth/oidc/callback?"+query, map[string]string{flowCookieName: cookie})
		locationAndCleared(t, res, "/login?sso_error=sso_state")
	}
}

func TestOIDCCallbackExchangeOrUserinfoFailure(t *testing.T) {
	for name, tc := range map[string]fakeIdP{
		"token-endpoint-down":    {tokenStatus: http.StatusInternalServerError},
		"userinfo-endpoint-down": {userinfoStatus: http.StatusInternalServerError},
		"no-email-claim":         {userinfoClaims: map[string]any{"sub": "u1"}},
		"blank-email":            {userinfoClaims: map[string]any{"email": "   "}},
	} {
		t.Run(name, func(t *testing.T) {
			rt := configureOIDC(t, &tc)
			cookie, state := callbackFlow(t)
			res := get(t, rt, "/api/v1/auth/oidc/callback?code=c&state="+url.QueryEscape(state),
				map[string]string{flowCookieName: cookie})
			locationAndCleared(t, res, "/login?sso_error=sso_failed")
		})
	}
}

// Only gokit's VerifiedEmail decides this check: true or the string "true" is
// verified; a missing value and every other shape count as unverified. A
// verified address moves on to the next gate — no group in these claims, so
// it lands on sso_no_group.
func TestOIDCCallbackEmailVerification(t *testing.T) {
	noClaim := new(struct{}) // sentinel: omit email_verified from the claims entirely
	for _, tc := range []struct {
		name          string
		emailVerified any
		want          string
	}{
		{"missing", noClaim, "sso_unverified"},
		{"false", false, "sso_unverified"},
		{"text-false", "false", "sso_unverified"},
		{"empty-string", "", "sso_unverified"},
		{"zero", 0, "sso_unverified"},
		{"null", nil, "sso_unverified"},
		{"true", true, "sso_no_group"},
		{"text-true", "true", "sso_no_group"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := map[string]any{"email": "user@example.invalid"}
			if tc.emailVerified != any(noClaim) {
				claims["email_verified"] = tc.emailVerified
			}
			rt := configureOIDC(t, &fakeIdP{userinfoClaims: claims})
			cookie, state := callbackFlow(t)
			res := get(t, rt, "/api/v1/auth/oidc/callback?code=c&state="+url.QueryEscape(state),
				map[string]string{flowCookieName: cookie})
			locationAndCleared(t, res, "/login?sso_error="+tc.want)
		})
	}
}

// The callback address the admin screen shows and an app-managed provider is
// built with: OIDC_REDIRECT_URI verbatim when set, else PUBLIC_URL plus this
// route's own path — an operator who manages SSO in the app should not have to
// also spell out a URL the binary already knows.
func TestSSORedirectURL(t *testing.T) {
	tests := []struct {
		name        string
		redirectURI string
		publicURL   string
		want        string
	}{
		{"explicit wins", "https://idp.example.com/callback", "https://learn.example.com", "https://idp.example.com/callback"},
		{"derived from PUBLIC_URL", "", "https://learn.example.com", "https://learn.example.com/api/v1/auth/oidc/callback"},
		{"trailing slash trimmed once", "", "https://learn.example.com///", "https://learn.example.com/api/v1/auth/oidc/callback"},
		{"nothing set", "", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("OIDC_REDIRECT_URI", tc.redirectURI)
			t.Setenv("PUBLIC_URL", tc.publicURL)
			if got := SSORedirectURL(); got != tc.want {
				t.Errorf("SSORedirectURL() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOIDCConfigReportsProviderToTheLoginForm(t *testing.T) {
	rt := configureOIDC(t, &fakeIdP{})
	res := get(t, rt, "/api/v1/auth/oidc/config", nil)
	defer res.Body.Close()
	var body struct {
		Enabled bool    `json:"enabled"`
		Name    *string `json:"name"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if !body.Enabled || body.Name == nil || *body.Name != "SSO" {
		t.Errorf("config = %+v, want enabled with the default SSO label", body)
	}
}
