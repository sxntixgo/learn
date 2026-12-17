package healthcheck

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestURL(t *testing.T) {
	cases := []struct {
		env  map[string]string
		want string
	}{
		{nil, "http://127.0.0.1:3001/api/v1/health"},
		{map[string]string{"API_PORT": ""}, "http://127.0.0.1:3001/api/v1/health"},
		// healthcheck.ts reads Number(env.API_PORT) || DEFAULT_PORT, so an
		// unparseable or zero port falls back rather than probing nowhere; the
		// probe must stay bootable even when only the SERVER refuses to start.
		{map[string]string{"API_PORT": "nonsense"}, "http://127.0.0.1:3001/api/v1/health"},
		{map[string]string{"API_PORT": "0"}, "http://127.0.0.1:3001/api/v1/health"},
		{map[string]string{"API_PORT": "8080"}, "http://127.0.0.1:8080/api/v1/health"},
	}
	for _, c := range cases {
		getenv := func(k string) string { return c.env[k] } // nil map reads as "" like os.Getenv
		if got := URL(getenv); got != c.want {
			t.Errorf("URL(%v) = %q, want %q", c.env, got, c.want)
		}
	}
}

func TestCheck(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ok.Close()

	if !Check(ok.URL) {
		t.Error("a 200 answer must be healthy")
	}

	notFound := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer notFound.Close()
	if Check(notFound.URL) {
		t.Error("any status other than 200 must be unhealthy")
	}

	// Refused connection: bind a port and give it back, nothing listens.
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	if Check(deadURL) {
		t.Error("a refused connection must be unhealthy, not an error")
	}
}

func TestCommandExitCodes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/health" {
			t.Errorf("probe hit %q, want /api/v1/health", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse httptest URL: %v", err)
	}
	port := u.Port()

	if code := Command(func(string) string { return port }); code != 0 {
		t.Errorf("healthy probe exited %d, want 0", code)
	}

	// A live server that answers 503 on the health path (the httptest one
	// below serves only that path with a non-200).
	sick := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer sick.Close()
	sickURL, err := url.Parse(sick.URL)
	if err != nil {
		t.Fatalf("parse httptest URL: %v", err)
	}

	// Nothing listens on the port below the sick server's — exercise both the
	// non-200 answer and a refused connection through Command.
	if code := Command(func(string) string { return sickURL.Port() }); code != 1 {
		t.Errorf("503 probe exited %d, want 1", code)
	}
	// Port 1 is privileged and nothing listens: the refused-connection path.
	if code := Command(func(string) string { return "1" }); code != 1 {
		t.Errorf("refused probe exited %d, want 1", code)
	}
}
