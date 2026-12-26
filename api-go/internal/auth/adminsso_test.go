package auth

// The admin SSO settings routes (/api/v1/admin/sso, PUT, and POST test) run
// the real ssoconfig.Manager over an in-memory Store double and a fake IdP —
// no database: policy.Can's matrix is tested exhaustively in internal/policy,
// so these inject the resolved actor through d.ssoActor (the production
// Register wires it to ResolveActor + ActorWithFreshRoles) and pin what the
// routes do with the decision. The point these tests exist for: saving new
// settings swaps the live provider IN THIS PROCESS — the login config endpoint
// answers differently without a restart, because nothing cached a provider at
// startup any more.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sxntixgo/gokit/ssoconfig"

	goidc "github.com/sxntixgo/gokit/oidc"

	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// memorySSOStore is the ssoconfig.Store double: one Settings row, no SQL.
type memorySSOStore struct {
	settings ssoconfig.Settings
	found    bool
}

func (s *memorySSOStore) Load(context.Context) (ssoconfig.Settings, bool, error) {
	return s.settings, s.found, nil
}

func (s *memorySSOStore) Save(_ context.Context, st ssoconfig.Settings) error {
	s.settings, s.found = st, true
	return nil
}

const testAppSecret = "0123456789abcdef0123456789abcdef" // 32 bytes, test-only; sensitive-ok: test fixture

func newManager(t *testing.T, store ssoconfig.Store, env ssoconfig.Settings) *ssoconfig.Manager {
	t.Helper()
	mgr, err := ssoconfig.New(context.Background(), ssoconfig.Config{
		Store:       store,
		Env:         env,
		RedirectURL: "https://learn.example.com/api/v1/auth/oidc/callback",
	})
	if err != nil {
		t.Fatalf("ssoconfig.New: %v", err)
	}
	return mgr
}

// ssoAdminDeps builds the deps registerSSOAdminRoutes and registerOIDCRoutes
// share, with the actor injected (see header).
func ssoAdminDeps(mgr *ssoconfig.Manager, actor policy.Actor) *loginDeps {
	// appSecret is set exactly when a manager exists, as in production.
	appSecret := ""
	if mgr != nil {
		appSecret = testAppSecret
	}
	return &loginDeps{
		ssoMgr:    mgr,
		appSecret: appSecret,
		ssoActor:  func(*http.Request) (policy.Actor, error) { return actor, nil },
	}
}

func ssoRequest(t *testing.T, rt *httpx.Router, method, path string, body any) (int, string) {
	t.Helper()
	var req *http.Request
	if body == nil {
		req = httptest.NewRequest(method, path, strings.NewReader(""))
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encoding request: %v", err)
		}
		req = httptest.NewRequest(method, path, strings.NewReader(string(raw)))
	}
	rec := httptest.NewRecorder()
	req.Header.Set("Content-Type", "application/json")
	rt.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

var adminActor = policy.Actor{ID: "admin-1", Roles: []string{"admin"}}

func TestAdminSSORefusesNonAdmins(t *testing.T) {
	mgr := newManager(t, &memorySSOStore{}, ssoconfig.Settings{})
	for name, actor := range map[string]policy.Actor{
		"anonymous":  {Anonymous: true},
		"learner":    {ID: "u-2", Roles: []string{"learner"}},
		"instructor": {ID: "u-3", Roles: []string{"instructor"}},
	} {
		rt := httpx.NewRouter()
		registerSSOAdminRoutes(rt, ssoAdminDeps(mgr, actor))
		if code, _ := ssoRequest(t, rt, http.MethodGet, "/api/v1/admin/sso", nil); code != http.StatusForbidden {
			t.Errorf("%s GET /admin/sso: %d, want 403", name, code)
		}
		patch := map[string]any{"enabled": false}
		if code, _ := ssoRequest(t, rt, http.MethodPut, "/api/v1/admin/sso", patch); code != http.StatusForbidden {
			t.Errorf("%s PUT /admin/sso: %d, want 403", name, code)
		}
		testBody := map[string]any{"issuer": "https://idp.example.com"}
		if code, _ := ssoRequest(t, rt, http.MethodPost, "/api/v1/admin/sso/test", testBody); code != http.StatusForbidden {
			t.Errorf("%s POST /admin/sso/test: %d, want 403", name, code)
		}
	}
}

func TestAdminSSOEnvIsUsedUntilASave(t *testing.T) {
	idp := (&fakeIdP{}).serve(t)
	mgr := newManager(t, &memorySSOStore{}, ssoconfig.Settings{
		Enabled: true, Issuer: idp.URL, ClientID: testClientID,
		ClientSecret: testClientSecret, ButtonLabel: "Campus IdP",
	})

	rt := httpx.NewRouter()
	d := ssoAdminDeps(mgr, adminActor)
	registerSSOAdminRoutes(rt, d)
	registerOIDCRoutes(rt, d) // the login page sees what the manager says

	code, body := ssoRequest(t, rt, http.MethodGet, "/api/v1/admin/sso", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /admin/sso under env management: %d %s", code, body)
	}
	var view map[string]any
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatalf("view is not JSON: %s", body)
	}
	if view["source"] != "env" || view["enabled"] != true || view["issuer"] != idp.URL {
		t.Errorf("view = %v, want source env, enabled, the env issuer", view)
	}
	// The login page keeps working off its own endpoint with the env label.
	if code, body = ssoRequest(t, rt, http.MethodGet, "/api/v1/auth/oidc/config", nil); code != 200 ||
		!strings.Contains(body, `"enabled":true`) || !strings.Contains(body, `"name":"Campus IdP"`) {
		t.Errorf("login config under env management: %d %s", code, body)
	}

	// The first save starts from the environment's values and wins from then on.
	if code, body = ssoRequest(t, rt, http.MethodPut, "/api/v1/admin/sso", map[string]any{"button_label": "Library login"}); code != http.StatusOK ||
		!strings.Contains(body, `"source":"app"`) || !strings.Contains(body, `"client_id":"`+testClientID+`"`) {
		t.Errorf("first save: %d %s", code, body)
	}
	if _, body = ssoRequest(t, rt, http.MethodGet, "/api/v1/auth/oidc/config", nil); !strings.Contains(body, `"name":"Library login"`) {
		t.Errorf("login config after the save: %s", body)
	}
}

// The task's central scenario: an admin saves settings over HTTP and the very
// next login-config request — same process, same router, no restart — offers
// SSO under the new label. Then disabling closes that door again.
func TestAdminSSOSaveAndDisableSwapTheLiveProvider(t *testing.T) {
	idp := (&fakeIdP{}).serve(t)
	mgr := newManager(t, &memorySSOStore{}, ssoconfig.Settings{})

	rt := httpx.NewRouter()
	d := ssoAdminDeps(mgr, adminActor)
	registerSSOAdminRoutes(rt, d)
	registerOIDCRoutes(rt, d)

	if code, body := ssoRequest(t, rt, http.MethodGet, "/api/v1/auth/oidc/config", nil); code != 200 ||
		strings.Contains(body, `"enabled":true`) {
		t.Fatalf("SSO must start off: %d %s", code, body)
	}

	code, body := ssoRequest(t, rt, http.MethodPut, "/api/v1/admin/sso", map[string]any{
		"enabled": true, "issuer": idp.URL, "client_id": testClientID,
		"client_secret": "s3cr3t-stored-sealed", "button_label": "With the Campus IdP", // sensitive-ok: test fixture
	})
	if code != http.StatusOK {
		t.Fatalf("save: %d %s", code, body)
	}

	// No restart, no re-registration: the login page now offers SSO.
	if code, body = ssoRequest(t, rt, http.MethodGet, "/api/v1/auth/oidc/config", nil); code != 200 ||
		!strings.Contains(body, `"enabled":true`) || !strings.Contains(body, `"name":"With the Campus IdP"`) {
		t.Fatalf("config after save: %d %s, want enabled with the new label", code, body)
	}
	// And the flow itself follows the saved settings.
	res := get(t, rt, "/api/v1/auth/oidc/login", nil)
	if res.StatusCode != http.StatusFound || !strings.HasPrefix(res.Header.Get("Location"), idp.URL+"/authorize") {
		t.Fatalf("login redirect after save: %d %q", res.StatusCode, res.Header.Get("Location"))
	}

	// The secret never comes back out.
	for _, probe := range []func() (int, string){
		func() (int, string) { return ssoRequest(t, rt, http.MethodGet, "/api/v1/admin/sso", nil) },
		func() (int, string) { return ssoRequest(t, rt, http.MethodGet, "/api/v1/auth/oidc/config", nil) },
	} {
		if _, body := probe(); strings.Contains(body, "s3cr3t-stored-sealed") {
			t.Errorf("a response leaked the client secret: %s", body)
		}
	}
	if _, body := ssoRequest(t, rt, http.MethodGet, "/api/v1/admin/sso", nil); !strings.Contains(body, `"has_secret":true`) {
		t.Errorf("view must report has_secret after a save with one: %s", body)
	}

	// Disabling closes the door again — still without a restart.
	if code, body = ssoRequest(t, rt, http.MethodPut, "/api/v1/admin/sso", map[string]any{"enabled": false}); code != 200 {
		t.Fatalf("disable: %d %s", code, body)
	}
	if _, body = ssoRequest(t, rt, http.MethodGet, "/api/v1/auth/oidc/config", nil); strings.Contains(body, `"enabled":true`) {
		t.Errorf("config must be off after disabling: %s", body)
	}
	res = get(t, rt, "/api/v1/auth/oidc/login", nil)
	if res.StatusCode != http.StatusFound || res.Header.Get("Location") != "/login?sso_error=sso_disabled" {
		t.Fatalf("login after disable: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
}

func TestAdminSSOFieldErrors(t *testing.T) {
	mgr := newManager(t, &memorySSOStore{}, ssoconfig.Settings{})
	rt := httpx.NewRouter()
	registerSSOAdminRoutes(rt, ssoAdminDeps(mgr, adminActor))

	// An explicit empty secret is the deliberate-clear case ssoconfig refuses.
	code, body := ssoRequest(t, rt, http.MethodPut, "/api/v1/admin/sso", map[string]any{"client_secret": ""})
	if code != http.StatusBadRequest {
		t.Fatalf("empty client_secret: %d %s, want 400", code, body)
	}
	var fieldErr map[string]string
	if err := json.Unmarshal([]byte(body), &fieldErr); err != nil || fieldErr["field"] != "client_secret" || fieldErr["reason"] == "" {
		t.Fatalf("400 must be a {field, reason} naming client_secret, got %s", body)
	}

	// A bad issuer is refused with its own field named.
	if code, body = ssoRequest(t, rt, http.MethodPut, "/api/v1/admin/sso", map[string]any{"issuer": "not a url"}); code != 400 {
		t.Fatalf("bad issuer: %d %s, want 400", code, body)
	} else if err := json.Unmarshal([]byte(body), &fieldErr); err != nil || fieldErr["field"] != "issuer" {
		t.Fatalf("400 must name issuer, got %s", body)
	}

	// Unknown settings are refused (the contract's additionalProperties: false).
	if code, body = ssoRequest(t, rt, http.MethodPut, "/api/v1/admin/sso", map[string]any{"client_secret_x": "x"}); code != 400 {
		t.Fatalf("unknown field: %d %s, want 400", code, body)
	}
}

func TestAdminSSODiscoveryFailureSavesNothing(t *testing.T) {
	idp := (&fakeIdP{badDiscovery: true}).serve(t)
	store := &memorySSOStore{}
	mgr := newManager(t, store, ssoconfig.Settings{})
	rt := httpx.NewRouter()
	registerSSOAdminRoutes(rt, ssoAdminDeps(mgr, adminActor))

	code, body := ssoRequest(t, rt, http.MethodPut, "/api/v1/admin/sso", map[string]any{
		"enabled": true, "issuer": idp.URL, "client_id": testClientID, "client_secret": "s3cr3t", // sensitive-ok: test fixture
	})
	if code != http.StatusBadGateway {
		t.Fatalf("save with a dead issuer: %d %s, want 502", code, body)
	}
	if store.found {
		t.Errorf("a refused save must not write to the store")
	}
}

func TestAdminSSOTestEndpoint(t *testing.T) {
	idp := (&fakeIdP{}).serve(t)
	mgr := newManager(t, &memorySSOStore{}, ssoconfig.Settings{})
	rt := httpx.NewRouter()
	registerSSOAdminRoutes(rt, ssoAdminDeps(mgr, adminActor))

	code, body := ssoRequest(t, rt, http.MethodPost, "/api/v1/admin/sso/test", map[string]any{"issuer": idp.URL})
	if code != 200 {
		t.Fatalf("test with a live issuer: %d %s", code, body)
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(body), &res); err != nil || res["ok"] != true || res["authorization_endpoint"] != idp.URL+"/authorize" {
		t.Fatalf("test result = %s", body)
	}

	if code, body = ssoRequest(t, rt, http.MethodPost, "/api/v1/admin/sso/test", map[string]any{}); code != 400 {
		t.Errorf("test without an issuer: %d %s, want 400", code, body)
	}

	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	dead.Close() // connection refused: discovery cannot answer
	if code, _ = ssoRequest(t, rt, http.MethodPost, "/api/v1/admin/sso/test", map[string]any{"issuer": dead.URL}); code != 502 {
		t.Errorf("test with a dead issuer: %d, want 502", code)
	}
}

// Without APP_SECRET there is no manager and nothing to edit in-app — but the
// routes still answer (a 404 that says so beats a router-level miss), and SSO
// configured from the environment keeps working through the env path alone.
func TestAdminSSOUnavailableWithoutAppSecret(t *testing.T) {
	t.Setenv("OIDC_ISSUER", "")
	rt := httpx.NewRouter()
	registerSSOAdminRoutes(rt, ssoAdminDeps(nil, adminActor)) // no manager: APP_SECRET unset
	for _, probe := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/admin/sso", nil},
		{http.MethodPut, "/api/v1/admin/sso", map[string]any{"enabled": false}},
		{http.MethodPost, "/api/v1/admin/sso/test", map[string]any{"issuer": "https://idp.example.com"}},
	} {
		code, body := ssoRequest(t, rt, probe.method, probe.path, probe.body)
		if code != http.StatusNotFound || !strings.Contains(body, "APP_SECRET") {
			t.Errorf("%s %s: %d %s, want 404 naming APP_SECRET", probe.method, probe.path, code, body)
		}
	}
}

// SSO set through the environment is on whether or not APP_SECRET is there, so
// the screen shows it, read-only, and never the secret.
func TestAdminSSOShowsEnvConfigWithoutAppSecret(t *testing.T) {
	idp := (&fakeIdP{}).serve(t)
	t.Setenv("OIDC_ISSUER", idp.URL)
	t.Setenv("OIDC_CLIENT_ID", testClientID)
	t.Setenv("OIDC_CLIENT_SECRET", testClientSecret)
	t.Setenv("OIDC_REDIRECT_URI", idp.URL+"/callback")

	rt := httpx.NewRouter()
	d := ssoAdminDeps(nil, adminActor) // no manager: APP_SECRET unset
	registerSSOAdminRoutes(rt, d)
	registerOIDCRoutes(rt, d)

	code, body := ssoRequest(t, rt, http.MethodGet, "/api/v1/admin/sso", nil)
	if code != http.StatusOK || strings.Contains(body, testClientSecret) {
		t.Fatalf("GET: %d %s, want the view without the secret", code, body)
	}
	for _, want := range []string{`"source":"env"`, `"locked":true`, `"enabled":true`, `"has_secret":true`, `"issuer":"` + idp.URL + `"`, `"redirect_url":"` + idp.URL + `/callback"`} {
		if !strings.Contains(body, want) {
			t.Errorf("view has no %s: %s", want, body)
		}
	}
	if code, body := ssoRequest(t, rt, http.MethodPut, "/api/v1/admin/sso", map[string]any{"enabled": false}); code != http.StatusNotFound {
		t.Errorf("PUT: %d %s, want 404", code, body)
	}
	if code, body := ssoRequest(t, rt, http.MethodPost, "/api/v1/admin/sso/test", map[string]any{"issuer": idp.URL}); code != http.StatusNotFound {
		t.Errorf("POST test: %d %s, want 404", code, body)
	}

	// Env SSO is untouched.
	if code, body := ssoRequest(t, rt, http.MethodGet, "/api/v1/auth/oidc/config", nil); code != 200 ||
		!strings.Contains(body, `"enabled":true`) {
		t.Errorf("env SSO must stay on without APP_SECRET: %d %s", code, body)
	}
}

// The flow cookie's seal key is chosen once per process — from APP_SECRET when
// a manager exists — so saving new settings (which rotates the CLIENT secret)
// cannot invalidate an in-flight login.
func TestAdminSSOFlowCookieSurvivesASecretRotation(t *testing.T) {
	idp := (&fakeIdP{}).serve(t)
	mgr := newManager(t, &memorySSOStore{}, ssoconfig.Settings{})

	rt := httpx.NewRouter()
	d := ssoAdminDeps(mgr, adminActor)
	registerSSOAdminRoutes(rt, d)
	registerOIDCRoutes(rt, d)
	if _, body := ssoRequest(t, rt, http.MethodPut, "/api/v1/admin/sso", map[string]any{
		"enabled": true, "issuer": idp.URL, "client_id": testClientID, "client_secret": "first-secret",
	}); !strings.Contains(body, `"source":"app"`) {
		t.Fatalf("enable: %s", body)
	}

	res := get(t, rt, "/api/v1/auth/oidc/login", nil)
	if res.StatusCode != http.StatusFound {
		t.Fatalf("login: %d", res.StatusCode)
	}
	var sealed string
	for _, c := range res.Cookies() {
		if c.Name == flowCookieName {
			sealed = c.Value
		}
	}
	if sealed == "" {
		t.Fatal("no flow cookie on the login redirect")
	}

	// The admin rotates the client secret mid-flight...
	if code, body := ssoRequest(t, rt, http.MethodPut, "/api/v1/admin/sso", map[string]any{"client_secret": "second-secret"}); code != 200 {
		t.Fatalf("rotate: %d %s", code, body)
	}

	// ...and the cookie the visitor is still carrying opens under the process
	// key (HMAC of APP_SECRET), not either client secret.
	if _, err := goidc.OpenFlow(sealed, flowKey(testAppSecret), flowTTL); err != nil {
		t.Errorf("flow cookie must survive a save: %v", err)
	}
	if _, err := goidc.OpenFlow(sealed, flowKey("first-secret"), flowTTL); err == nil {
		t.Error("with APP_SECRET set the flow key must not be the env/client secret's")
	}
}
