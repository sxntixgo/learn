package content

import (
	"regexp"
	"sync"
)

// JS pattern → Go regexp translation for the schemas' `pattern` keywords.
// Every pattern in schemas/*.json today is ^[a-z0-9]+(-[a-z0-9]+)*$, whose
// RE2 reading is identical to JS's (no lookahead, no backreferences, and
// ^/$ mean whole-string anchors in both when the `m` flag is absent). A new
// pattern written in a syntax Go cannot compile fails loudly here instead of
// silently matching nothing.

var (
	patternCache sync.Map // string -> *regexp.Regexp
)

func stringsMatches(pattern, s string) bool {
	cached, ok := patternCache.Load(pattern)
	if !ok {
		cached = regexp.MustCompile(pattern)
		patternCache.Store(pattern, cached)
	}
	return cached.(*regexp.Regexp).MatchString(s)
}
