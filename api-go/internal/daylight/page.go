// Package daylight writes the pages a server makes itself: errors, "sign in again", "not built yet".
// A copy of the Daylight kit (homestack, design/daylight-kit): fix it there, then run design/sync-daylight.sh.
//
// A page is one document with its styles inside, so it works when the web app, its files or the
// session don't. Its policy allows that one style and nothing else.
package daylight

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"html/template"
	"net/http"
	"strings"
)

// App is an app's name, mark and accent (light and dark).
type App struct {
	Name, Light, Dark string
	Mark              template.HTML
}

var (
	Home     = App{"Home", "#00776F", "#00837B", `<path d="M6.500 11.500L12 6.800l5.500 4.700v5a1 1 0 0 1-1 1h-9a1 1 0 0 1-1-1z"/>`}
	Todo     = App{"Todo", "#627F00", "#627F00", `<path d="M7 12.500l3.400 3.400L17 8.800"/>`}
	News     = App{"Better News", "#E0282E", "#E0282E", `<rect x="6" y="6.500" width="5" height="5" rx=".8"/><path d="M14.500 7h3.500M14.500 11h3.500M6 14.700h12M6 18h7.500"/>`}
	Books    = App{"My Library", "#007BB6", "#007BB6", `<path d="M12 8.500C10.500 7 8.500 6.700 6 6.800v9.400c2.500-.1 4.500.2 6 1.700 1.500-1.500 3.500-1.800 6-1.700V6.800c-2.500-.1-4.500.2-6 1.700zM12 8.500v9"/>`}
	Learn    = App{"Learn App", "#A52A36", "#B43A45", `<path d="M12 7L5 10.300l7 3.300 7-3.300zM8 12v3.600c2.400 1.800 5.600 1.800 8 0V12"/>`}
	Jobs     = App{"Job Tracker", "#2B3340", "#5D6980", `<rect x="5.500" y="9" width="13" height="8.800" rx="1.800"/><path d="M9.300 9V7.600c0-.7.500-1.200 1.200-1.200h3c.7 0 1.200.5 1.200 1.200V9M5.500 13h13"/>`}
	Research = App{"Research", "#1D3F9E", "#3B58B0", `<circle cx="11" cy="11" r="4.500"/><path d="M14.500 14.500l3.500 3.500"/>`}
	Bench    = App{"LLM Bench", "#1F6BFF", "#1F6BFF", `<path d="M7 17.500v-4M12 17.500V10M17 17.500v-11"/>`}
)

// Page is what one page says. Title says what happened, Text what to do next.
type Page struct {
	Title, Text  string
	Detail       string // technical text, in monospace
	Action, Href string // the one button; Href may be the app's own link scheme
	calm         bool   // see Message
}

// Message marks a page that is not an error: no red icon.
func Message(p Page) Page { p.calm = true; return p }

// Write answers with the page.
func (a App) Write(w http.ResponseWriter, status int, p Page) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src '"+a.styleHash()+"'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	h.Del("Content-Length")
	h.Del("Content-Encoding")
	w.WriteHeader(status)
	_, _ = w.Write(a.HTML(p))
}

// Pages wraps a server: when somebody opens an address in a browser and the answer is a bare error
// (plain text or JSON), they get a page instead. Status, cookies and other headers stay as they are,
// and so does every answer to the app's own calls, curl and health checks.
func (a App) Pages(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if navigation(r) {
			w = &catcher{ResponseWriter: w, app: a}
		}
		next.ServeHTTP(w, r)
	})
}

type catcher struct {
	http.ResponseWriter
	app            App
	sent, replaced bool
}

func (c *catcher) WriteHeader(status int) {
	if status < 200 { // an interim answer; the real one follows
		c.ResponseWriter.WriteHeader(status)
		return
	}
	if c.sent {
		return
	}
	c.sent = true
	if status < 400 || strings.HasPrefix(c.Header().Get("Content-Type"), "text/html") {
		c.ResponseWriter.WriteHeader(status)
		return
	}
	c.replaced = true
	c.Header().Del("Content-Disposition") // the error of a download is not a file
	c.app.Write(c.ResponseWriter, status, forStatus(status))
}

func (c *catcher) Write(b []byte) (int, error) {
	if !c.sent {
		c.WriteHeader(http.StatusOK)
	}
	if c.replaced {
		return len(b), nil
	}
	return c.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the real writer.
func (c *catcher) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// navigation reports whether a person is looking at this answer: a page load, not a call by a script.
func navigation(r *http.Request) bool {
	if mode := r.Header.Get("Sec-Fetch-Mode"); mode != "" {
		return mode == "navigate"
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

func forStatus(status int) Page {
	first := func(title, text string) Page {
		return Page{Title: title, Text: text, Action: "Go to the first page", Href: "/"}
	}
	switch status {
	case http.StatusUnauthorized:
		return first("Sign in first", "This page needs an account. The first page takes you to sign in.")
	case http.StatusForbidden:
		return first("You can't open this", "Your account has no access to this page.")
	case http.StatusNotFound, http.StatusGone:
		return first("Page not found", "Nothing is at this address. It may have moved.")
	case http.StatusTooManyRequests:
		return Page{Title: "Too many tries", Text: "Wait a minute, then try again.", Action: "Try again"}
	}
	if status < 500 {
		return first("This address doesn't work", "Check the address, or start from the first page.")
	}
	return Page{Title: "Something went wrong", Text: "The server could not finish this. Try again in a moment.", Action: "Try again"}
}

func (a App) style() string {
	return strings.NewReplacer("ACCENT_LIGHT", a.Light, "ACCENT_DARK", a.Dark).Replace(pageCSS)
}

func (a App) styleHash() string {
	sum := sha256.Sum256([]byte(a.style()))
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
}

// HTML is the document alone, for a server that only sends files.
func (a App) HTML(p Page) []byte {
	var b bytes.Buffer
	err := pageTmpl.Execute(&b, struct {
		App
		Page
		Style template.CSS
		URL   template.URL
		Calm  bool
	}{a, p, template.CSS(a.style()), template.URL(p.Href), p.calm})
	if err != nil { // only a broken template gets here, and the tests render it
		panic(err)
	}
	return b.Bytes()
}

const pageCSS = `
:root{color-scheme:light dark;--ground:#E9EEF6;--surface:#FFFFFF;--raised:#F1F4F9;--text:#151A23;--muted:#556074;--error:#C3261C;--accent:ACCENT_LIGHT;--focus:#151A23;--shadow:0 1px 2px rgba(35,50,80,.06),0 12px 32px -12px rgba(35,50,80,.18)}
@media (prefers-color-scheme:dark){:root{--ground:#10141C;--surface:#1B212D;--raised:#283040;--text:#EEF2F8;--muted:#A6B0C2;--error:#FF8F86;--accent:ACCENT_DARK;--focus:#EEF2F8;--shadow:inset 0 1px 0 rgba(255,255,255,.05),0 16px 32px -16px rgba(0,0,0,.6)}}
*{box-sizing:border-box}
body{margin:0;min-height:100vh;min-height:100dvh;display:grid;place-items:center;padding:16px;background:var(--ground);color:var(--text);font:16px/24px Figtree,system-ui,-apple-system,"Segoe UI",sans-serif;-webkit-text-size-adjust:100%}
main{width:100%;max-width:440px;padding:40px 28px;border-radius:32px;background:var(--surface);box-shadow:var(--shadow);text-align:center}
.app{display:flex;align-items:center;justify-content:center;gap:10px;margin:0 0 28px;color:var(--muted);font-weight:600}
.app svg{width:32px;height:32px}
.app rect:first-child{fill:var(--accent)}
.sign{width:40px;height:40px;fill:none;stroke:var(--error);stroke-width:2;stroke-linecap:round;stroke-linejoin:round}
h1{margin:12px 0 8px;font-size:26px;line-height:32px;letter-spacing:-.02em;text-wrap:balance}
p{margin:0;color:var(--muted);text-wrap:pretty;overflow-wrap:anywhere}
pre{margin:20px 0 0;padding:12px 14px;border-radius:14px;background:var(--raised);font:14px/20px ui-monospace,Menlo,monospace;text-align:left;white-space:pre-wrap;overflow-wrap:anywhere}
a{display:flex;align-items:center;justify-content:center;min-height:52px;margin-top:28px;padding:0 20px;border-radius:14px;background:var(--accent);color:#FFFFFF;font-size:17px;font-weight:700;text-decoration:none}
a:hover{filter:brightness(.9)}
a:focus-visible{outline:3px solid var(--focus);outline-offset:3px}
`

var pageTmpl = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="referrer" content="no-referrer">
<title>{{.Title}} · {{.Name}}</title>
<style>{{.Style}}</style>
</head>
<body>
<main>
<p class="app"><svg viewBox="0 0 24 24" aria-hidden="true"><rect width="24" height="24" rx="7"/><g fill="none" stroke="#FFFFFF" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round">{{.Mark}}</g></svg>{{.Name}}</p>
{{if not .Calm}}<svg class="sign" viewBox="0 0 24 24" aria-hidden="true"><path d="M12 4.500l8.500 15h-17zM12 10.500v4M12 17v.1"/></svg>
{{end}}<h1>{{.Title}}</h1>
<p>{{.Text}}</p>
{{with .Detail}}<pre>{{.}}</pre>
{{end}}{{if .Action}}<a href="{{.URL}}">{{.Action}}</a>
{{end}}</main>
</body>
</html>
`))
