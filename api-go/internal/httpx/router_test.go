package httpx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The param router: find-my-way's :params with static-over-param priority.
// /courses/manage vs /courses/:courseSlug is the live case — register them in
// either order and the static must still win, or the manage list answers as a
// course named "manage".

func TestRouterParamExtraction(t *testing.T) {
	rt := NewRouter()
	rt.GET("/api/v1/courses/:courseSlug", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"slug": Param(r, "courseSlug")})
	})

	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/courses/go-basics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["slug"] != "go-basics" {
		t.Errorf("Param(courseSlug) = %q, want go-basics", got["slug"])
	}
}

func TestRouterTwoParams(t *testing.T) {
	rt := NewRouter()
	rt.GET("/api/v1/courses/:courseSlug/lessons/:lessonSlug", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"c":"` + Param(r, "courseSlug") + `","l":"` + Param(r, "lessonSlug") + `"}`))
	})

	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/courses/go/lessons/a1", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"c":"go","l":"a1"}` {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}

	// A param must not swallow a shorter or longer path.
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/courses/go/lessons/a1/extra", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("too many segments: status = %d, want 404", rec.Code)
	}
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/courses/go/lessons", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("too few segments: status = %d, want 404", rec.Code)
	}
}

func TestRouterStaticBeatsParam(t *testing.T) {
	for _, order := range []string{"static-first", "param-first"} {
		t.Run(order, func(t *testing.T) {
			rt := NewRouter()
			claim := func(name string) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(name)) }
			}
			if order == "static-first" {
				rt.GET("/api/v1/courses/manage", claim("manage"))
				rt.GET("/api/v1/courses/:courseSlug", claim("param"))
			} else {
				rt.GET("/api/v1/courses/:courseSlug", claim("param"))
				rt.GET("/api/v1/courses/manage", claim("manage"))
			}

			rec := httptest.NewRecorder()
			rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/courses/manage", nil))
			if rec.Body.String() != "manage" {
				t.Errorf("/courses/manage hit %q, want the static route", rec.Body.String())
			}

			rec = httptest.NewRecorder()
			rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/courses/go-basics", nil))
			if rec.Body.String() != "param" {
				t.Errorf("/courses/go-basics hit %q, want the param route", rec.Body.String())
			}
		})
	}
}

func TestRouterParamHeadTwin(t *testing.T) {
	rt := NewRouter()
	calls := 0
	rt.GET("/api/v1/courses/:courseSlug/progress", func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Write([]byte("body"))
	})

	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/api/v1/courses/go/progress", nil))
	if rec.Code != http.StatusOK || calls != 1 {
		t.Fatalf("HEAD on a param route: status = %d handler calls = %d", rec.Code, calls)
	}

	// A method registered only for POST is still a 404 through the same tree.
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/courses/go/progress", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("POST on a GET-only param route: status = %d, want 404", rec.Code)
	}
}

func TestRouterParamMethodMissIs404(t *testing.T) {
	rt := NewRouter()
	rt.PATCH("/api/v1/courses/:courseSlug/enrolments", func(w http.ResponseWriter, r *http.Request) {})

	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/courses/go/enrolments", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	var envelope map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope["message"] != "Route GET:/api/v1/courses/go/enrolments not found" {
		t.Errorf("message = %v", envelope["message"])
	}
}
