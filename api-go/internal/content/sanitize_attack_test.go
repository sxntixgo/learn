package content

import (
	"regexp"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// Whatever a course contains, what reaches the page has no way to run a script:
// checked on the parsed result, the way a browser reads it.

var attacks = []string{
	`<script>alert(1)</script>`, `<ScRiPt src=//x.test/a.js></ScRiPt>`, `<svg><script>alert(1)</script></svg>`,
	`<img src=x onerror=alert(1)>`, `<svg onload=alert(1)>`, `<a href="javascript:alert(1)">x</a>`,
	"<a href=\"java\tscript:alert(1)\">x</a>", `<a href=" &#14; javascript:alert(1)">x</a>`, `<a href="JaVaScRiPt:alert(1)">x</a>`,
	`<a href="data:text/html,<script>alert(1)</script>">x</a>`, `<a href="vbscript:x">x</a>`, `<iframe srcdoc="<script>alert(1)</script>"></iframe>`,
	`<object data=x></object><embed src=x>`, `<form action=//x.test><input name=password><button formaction="javascript:alert(1)">x</button></form>`,
	`<math><mtext><table><mglyph><style><!--</style><img title="--&gt;&lt;img src=1 onerror=alert(1)&gt;">`,
	`<noscript><p title="</noscript><img src=x onerror=alert(1)>">`, `<svg><style><img src=x onerror=alert(1)></style></svg>`,
	`<svg><use href="data:image/svg+xml;base64,PHN2Zz4=#x"/></svg>`, `<svg><a xlink:href="javascript:alert(1)"><text>x</text></a></svg>`,
	`<svg><animate attributeName=href values="javascript:alert(1)"/></svg>`, `<svg><foreignObject><img src=x onerror=alert(1)></foreignObject></svg>`,
	`<template><img src=x onerror=alert(1)></template>`, `<link rel=stylesheet href=//x.test>`, `<meta http-equiv=refresh content="0;url=javascript:alert(1)">`,
	`<base href="//x.test/">`, `<p style="background:url(javascript:alert(1))">x</p>`, `<!--><img src=x onerror=alert(1)>-->`, `<!doctype html><p>x`,
	`<td>x</td>`, `<div id="cookie" class="a b">x</div>`, "<p>\x00<b>x", `<a href="/ok" target=_blank ping=//x.test>x</a>`,
}

var dangerousScheme = regexp.MustCompile(`^(javascript|vbscript|data):`)

func TestNothingThatRunsSurvivesSanitizing(t *testing.T) {
	never := map[string]bool{"script": true, "iframe": true, "object": true, "embed": true, "form": true, "button": true, "link": true,
		"meta": true, "base": true, "style": true, "foreignobject": true, "animate": true, "template": true, "noscript": true}
	squeeze := strings.NewReplacer("\t", "", "\n", "", "\r", "", " ", "", "\x00", "")
	for name, clean := range map[string]func(string) string{"prose": SanitizeProseHTML, "svg": SanitizeSVG} {
		for _, attack := range attacks {
			// alone, inside allowed markup, and after an element left open
			for _, input := range []string{attack, "<p>" + attack + "</p>", "<svg><g>" + attack, "<table><tr>" + attack} {
				out := clean(input)
				doc, err := html.Parse(strings.NewReader(out))
				if err != nil {
					t.Fatal(err)
				}
				body := doc.FirstChild.LastChild
				for n := range body.Descendants() {
					if n.Type != html.ElementNode {
						continue
					}
					if never[strings.ToLower(n.Data)] {
						t.Errorf("%s kept <%s>: %q → %q", name, n.Data, input, out)
					}
					for _, a := range n.Attr {
						value := strings.TrimLeft(strings.ToLower(squeeze.Replace(a.Val)), "\x01\x02\x03\x04\x05\x06\x07\x08\x0e\x0f")
						if strings.HasPrefix(strings.ToLower(a.Key), "on") || dangerousScheme.MatchString(value) {
							t.Errorf("%s kept %s=%q: %q → %q", name, a.Key, a.Val, input, out)
						}
					}
				}
				if again := clean(out); strings.ReplaceAll(again, "user-content-", "") != strings.ReplaceAll(out, "user-content-", "") {
					t.Errorf("%s is not stable: %q → %q → %q", name, input, out, again)
				}
			}
		}
	}
}
