package httpx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// targetRouter mirrors Fastify's lifecycle order: routing happens before the
// content-type parser, so refusals only fire on registered routes.
func targetRouter() *Router {
	rt := NewRouter()
	rt.POST("/target", func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, 200, map[string]any{"ok": true})
	})
	return rt
}

func post(t *testing.T, target, contentType string, body []byte) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	targetRouter().ServeHTTP(rec, req)
	return rec.Result()
}

func decode(t *testing.T, res *http.Response) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatalf("response is not JSON: %v", err)
	}
	return out
}

// The parser must reproduce Fastify's refusals exactly — these four envelopes
// are what e2e-api/transport.test.ts pins.
func TestParseBodyFastifyRefusals(t *testing.T) {
	t.Run("empty application/json is a 400", func(t *testing.T) {
		res := post(t, "/target", "application/json", nil)
		if res.StatusCode != 400 {
			t.Fatalf("status = %d, want 400", res.StatusCode)
		}
		body := decode(t, res)
		if body["statusCode"] != float64(400) || body["error"] != "Bad Request" {
			t.Errorf("envelope = %v", body)
		}
		if msg, _ := body["message"].(string); !strings.HasPrefix(msg, "Body cannot be empty") {
			t.Errorf("message = %q, want Fastify's empty-body refusal", msg)
		}
	})

	t.Run("malformed JSON is a deserialization 400", func(t *testing.T) {
		res := post(t, "/target", "application/json", []byte(`{"a":`))
		body := decode(t, res)
		if body["statusCode"] != float64(400) {
			t.Fatalf("envelope = %v", body)
		}
		if msg, _ := body["message"].(string); !strings.HasPrefix(msg, "Body deserialization failed:") {
			t.Errorf("message = %q, want Fastify's deserialization refusal", msg)
		}
	})

	t.Run("unknown media type is a 415 before routing", func(t *testing.T) {
		res := post(t, "/target", "application/x-www-form-urlencoded", []byte("a=1"))
		if res.StatusCode != 415 {
			t.Fatalf("status = %d, want 415", res.StatusCode)
		}
		body := decode(t, res)
		if body["statusCode"] != float64(415) || body["error"] != "Unsupported Media Type" {
			t.Errorf("envelope = %v", body)
		}
	})

	t.Run("body above 1 MiB is a 413 framework envelope", func(t *testing.T) {
		huge := []byte(`{"setupToken":"` + strings.Repeat("x", MaxBodyBytes) + `"}`)
		res := post(t, "/target", "application/json", huge)
		if res.StatusCode != 413 {
			t.Fatalf("status = %d, want 413", res.StatusCode)
		}
		body := decode(t, res)
		if body["statusCode"] != float64(413) || body["error"] != "Request Entity Too Large" {
			t.Errorf("envelope = %v", body)
		}
	})

	t.Run("content-type parameters still parse as JSON", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/echo", strings.NewReader(`{"n":42}`))
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		body, failure := ParseBody(req)
		if failure != nil {
			t.Fatalf("ParseBody failed: %v", failure)
		}
		obj, ok := body.Value.(map[string]any)
		if !ok {
			t.Fatalf("value = %#v, want object", body.Value)
		}
		// UseNumber keeps large integers exact the way JSON.parse does.
		if n, _ := obj["n"].(json.Number); n != "42" {
			t.Errorf("n = %#v, want json.Number 42", obj["n"])
		}
	})

	t.Run("text/plain is kept as a string body", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/echo", strings.NewReader("hello"))
		req.Header.Set("Content-Type", "text/plain")
		body, failure := ParseBody(req)
		if failure != nil || body.Kind != BodyText || body.Text != "hello" {
			t.Fatalf("got (%#v, %v)", body, failure)
		}
	})

	t.Run("no content-type with no bytes is an absent body", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/echo", nil)
		body, failure := ParseBody(req)
		if failure != nil || body.Kind != BodyNone {
			t.Fatalf("got (%#v, %v), want an absent body", body, failure)
		}
	})

	t.Run("no content-type with bytes is a 415", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/echo", strings.NewReader("x"))
		req.Header.Del("Content-Type")
		req.ContentLength = 1
		if _, failure := ParseBody(req); failure == nil || failure.StatusCode != 415 {
			t.Fatalf("failure = %v, want a 415 for an unparseable body", failure)
		}
	})
}

func TestSecurityHeadersOnEveryResponse(t *testing.T) {
	rt := NewRouter()
	rt.GET("/api/v1/health", func(w http.ResponseWriter, r *http.Request) {})
	handler := SecurityHeaders(rt)

	// A registered route, exempt from no-store.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if got := rec.Header().Get("Cache-Control"); got != "" {
		t.Errorf("health Cache-Control = %q, want absent (must stay cacheable)", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("health X-Content-Type-Options = %q", got)
	}

	// An unknown route: the framework 404 still carries every header.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/target", nil))
	for name, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"Referrer-Policy":        "no-referrer",
		"X-Frame-Options":        "DENY",
		"Cache-Control":          "no-store, private",
		"Pragma":                 "no-cache",
	} {
		if got := rec.Header().Get(name); got != want {
			t.Errorf("404 %s = %q, want %q", name, got, want)
		}
	}

	// health with a query string is NOT exempt — Fastify compares request.url.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health?x=1", nil))
	if got := rec.Header().Get("Cache-Control"); got != "no-store, private" {
		t.Errorf("health?x=1 Cache-Control = %q, want no-store (request.url comparison)", got)
	}
}

func TestRouterFourOhFourEnvelope(t *testing.T) {
	rt := NewRouter()
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/whatever", nil))

	if rec.Code != 404 {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"statusCode": float64(404),
		"error":      "Not Found",
		"message":    "Route GET:/api/v1/whatever not found",
	}
	for k, v := range want {
		if body[k] != v {
			t.Errorf("body[%q] = %v, want %v", k, body[k], v)
		}
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("content-type = %q, want JSON (never HTML)", ct)
	}
}

// find-my-way exposes HEAD for every GET route; net/http must then still hit
// the handler and let the transport drop the body.
func TestHeadIsAutoExposedForGetRoutes(t *testing.T) {
	rt := NewRouter()
	called := 0
	rt.GET("/api/v1/courses", func(w http.ResponseWriter, r *http.Request) {
		called++
		WriteJSON(w, 403, map[string]any{"message": "You do not have access to this resource."})
	})

	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/api/v1/courses", nil))
	if called != 1 {
		t.Fatalf("HEAD did not reach the GET handler (calls = %d)", called)
	}
	if rec.Code != 403 {
		t.Errorf("status = %d, want the handler's 403", rec.Code)
	}

	// OPTIONS is NOT auto-exposed: it gets the same envelope as any unknown.
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodOptions, "/api/v1/courses", nil))
	if rec.Code != 404 {
		t.Errorf("OPTIONS status = %d, want 404", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `Route OPTIONS:/api/v1/courses not found`) {
		t.Errorf("body = %s", rec.Body.String())
	}

	// A path with other registered methods must still 404, never 405.
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/courses", nil))
	if rec.Code != 404 {
		t.Errorf("DELETE status = %d, want 404 (find-my-way has no automatic 405)", rec.Code)
	}
	fmt.Fprint(&bytes.Buffer{}, "")
}

// POSTOwnBody routes reach their handler with the body untouched (any content type,
// past MaxBodyBytes); the same path under plain POST rules still 415s.
func TestPOSTOwnBodySkipsTheParser(t *testing.T) {
	rt := NewRouter()
	rt.POSTOwnBody("/own", func(w http.ResponseWriter, r *http.Request) {
		var n int64
		buf := make([]byte, 32<<10)
		for {
			k, err := r.Body.Read(buf)
			n += int64(k)
			if err != nil {
				break
			}
		}
		WriteJSON(w, 200, map[string]any{"type": r.Header.Get("Content-Type"), "bytes": n})
	})
	big := bytes.Repeat([]byte("x"), MaxBodyBytes+10)
	req := httptest.NewRequest(http.MethodPost, "/own", bytes.NewReader(big))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, req)
	got := decode(t, rec.Result())
	if rec.Code != 200 || got["type"] != "multipart/form-data; boundary=x" || got["bytes"] != float64(len(big)) {
		t.Fatalf("own-body route: %d %v", rec.Code, got)
	}
	if res := post(t, "/target", "multipart/form-data; boundary=x", []byte("--x--")); res.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("a plain POST route: %d, want 415", res.StatusCode)
	}
}
