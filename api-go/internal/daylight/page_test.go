package daylight

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func get(header, value string) *http.Request {
	r := httptest.NewRequest("GET", "/x", nil)
	r.Header.Set(header, value)
	return r
}

func TestPages(t *testing.T) {
	answer := func(contentType string, status int) http.Handler {
		return News.Pages(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", contentType)
			w.Header().Set("Content-Disposition", "attachment")
			w.Header().Set("Set-Cookie", "a=b")
			w.WriteHeader(status)
			_, _ = w.Write([]byte("bare"))
		}))
	}
	page, old := get("Sec-Fetch-Mode", "navigate"), get("Accept", "text/html,*/*;q=0.8")
	for _, c := range []struct {
		name        string
		r           *http.Request
		contentType string
		status      int
		page        bool
	}{
		{"a page load", page, "text/plain", 404, true},
		{"an old browser", old, "application/json", 500, true},
		{"the app's own call", get("Sec-Fetch-Mode", "cors"), "application/json", 404, false},
		{"curl", get("Accept", "*/*"), "text/plain", 404, false},
		{"an error that is a page already", page, "text/html; charset=utf-8", 403, false},
		{"an answer that is fine", page, "text/plain", 200, false},
	} {
		w := httptest.NewRecorder()
		answer(c.contentType, c.status).ServeHTTP(w, c.r)
		if w.Code != c.status || w.Header().Get("Set-Cookie") != "a=b" {
			t.Errorf("%s: status %d, headers %v", c.name, w.Code, w.Header())
		}
		if got := strings.Contains(w.Body.String(), "<h1>"); got != c.page {
			t.Errorf("%s: page = %v, want %v", c.name, got, c.page)
		}
		if bare := w.Body.String() == "bare"; bare == c.page {
			t.Errorf("%s: body %q", c.name, w.Body.String())
		}
	}
}

func TestPagesWithoutAnExplicitStatus(t *testing.T) {
	w := httptest.NewRecorder()
	News.Pages(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		_, _ = w.Write([]byte("hello"))
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush: %v", err)
		}
	})).ServeHTTP(w, get("Sec-Fetch-Mode", "navigate"))
	if w.Body.String() != "hello" {
		t.Errorf("%d %q", w.Code, w.Body.String())
	}
}

// The policy must allow exactly the style that is in the page, or the page arrives bare.
func TestStyleMatchesItsHash(t *testing.T) {
	for _, a := range []App{Home, Todo, News, Books, Learn, Jobs, Research, Bench} {
		w := httptest.NewRecorder()
		a.Write(w, 200, Page{Title: "T"})
		style := regexp.MustCompile(`(?s)<style>(.*)</style>`).FindStringSubmatch(w.Body.String())
		if style == nil {
			t.Fatalf("%s: no style", a.Name)
		}
		sum := sha256.Sum256([]byte(style[1]))
		want := "style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
		if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, want) {
			t.Errorf("%s: policy %q has not %q", a.Name, csp, want)
		}
		if strings.Contains(style[1], "ACCENT_") || strings.Contains(w.Body.String(), "ZgotmplZ") {
			t.Errorf("%s: something was not filled in", a.Name)
		}
	}
}

func TestTextIsEscapedAndPartsAreOptional(t *testing.T) {
	html := string(Todo.HTML(Page{Title: `<b>"`, Text: "<i>", Detail: "<u>", Action: "Open", Href: `todo://auth?code=a&x="><script>`}))
	for _, bad := range []string{"<b>", "<i>", "<u>", "<script>"} {
		if strings.Contains(html, bad) {
			t.Errorf("%s was not escaped", bad)
		}
	}
	if !strings.Contains(html, `href="todo://auth?code=a&amp;x=`) {
		t.Error("the app's own link scheme was lost")
	}
	if !strings.Contains(html, `class="sign"`) {
		t.Error("an error has no icon")
	}
	calm := string(Todo.HTML(Message(Page{Title: "T"})))
	for _, part := range []string{`class="sign"`, "<a ", "<pre>"} {
		if strings.Contains(calm, part) {
			t.Errorf("a plain message has %s", part)
		}
	}
}

func TestEveryStatusSaysWhatToDo(t *testing.T) {
	for _, s := range []int{400, 401, 403, 404, 405, 429, 500, 502} {
		if p := forStatus(s); p.Title == "" || p.Text == "" || p.Action == "" {
			t.Errorf("%d: %+v", s, p)
		}
	}
}
