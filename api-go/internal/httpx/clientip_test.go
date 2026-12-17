package httpx

import (
	"net/http"
	"strings"
	"testing"
)

// The semantics @fastify/proxy-addr + @fastify/forwarded implement, pinned by
// e2e-api/transport.test.ts: [peer, XFF-reversed], trust from the peer until
// an untrusted hop, last survivor wins; the leftmost entry is never tested.

func requestWith(remoteAddr string, xff ...string) *http.Request {
	r := &http.Request{RemoteAddr: remoteAddr, Header: http.Header{}}
	if len(xff) > 0 {
		r.Header.Set("X-Forwarded-For", xff[0])
	}
	return r
}

func TestClientIPModes(t *testing.T) {
	t.Cleanup(func() { mustSetTrustProxy(t, "false") })

	t.Run("no header is the peer address even when trusting everything", func(t *testing.T) {
		mustSetTrustProxy(t, "true")
		if got := ClientIP(requestWith("203.0.113.7:5555")); got != "203.0.113.7" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("mode false keeps the peer and ignores XFF", func(t *testing.T) {
		mustSetTrustProxy(t, "false")
		r := requestWith("203.0.113.7:5555", "198.51.100.9, 203.0.113.7")
		if got := ClientIP(r); got != "203.0.113.7" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("mode true takes the leftmost hop", func(t *testing.T) {
		mustSetTrustProxy(t, "true")
		r := requestWith("203.0.113.7:5555", "198.51.100.9, 203.0.113.7")
		if got := ClientIP(r); got != "198.51.100.9" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("private trusts a loopback proxy and stops at the first public hop", func(t *testing.T) {
		mustSetTrustProxy(t, "127.0.0.0/8") // same list private expands to here
		r := requestWith("127.0.0.1:4444", "198.51.100.9, 127.0.0.1")
		if got := ClientIP(r); got != "198.51.100.9" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("a public peer cannot launder itself through XFF", func(t *testing.T) {
		mustSetTrustProxy(t, "private")
		r := requestWith("203.0.113.7:4444", "198.51.100.9, 203.0.113.7")
		if got := ClientIP(r); got != "203.0.113.7" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("two trusted proxies reach the client behind them", func(t *testing.T) {
		mustSetTrustProxy(t, "private")
		r := requestWith("127.0.0.1:4444", "198.51.100.9, 10.1.2.3, 127.0.0.1")
		if got := ClientIP(r); got != "198.51.100.9" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("the final hop is never trust-tested, garbage included", func(t *testing.T) {
		mustSetTrustProxy(t, "private")
		r := requestWith("127.0.0.1:4444", "not-an-ip, 127.0.0.1")
		if got := ClientIP(r); got != "not-an-ip" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("the first untrusted hop becomes the result — it cannot hide behind a trusted one", func(t *testing.T) {
		mustSetTrustProxy(t, "private")
		r := requestWith("127.0.0.1:4444", "8.8.8.8, 198.51.100.9, 127.0.0.1")
		if got := ClientIP(r); got != "198.51.100.9" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("ipv4-mapped loopback peer is still private", func(t *testing.T) {
		mustSetTrustProxy(t, "private")
		r := requestWith("[::ffff:127.0.0.1]:4444", "198.51.100.9, ::ffff:127.0.0.1")
		if got := ClientIP(r); got != "198.51.100.9" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("empty segments are dropped; a header of only commas is no hops", func(t *testing.T) {
		mustSetTrustProxy(t, "true")
		if got := ClientIP(requestWith("203.0.113.7:4444", ",,")); got != "203.0.113.7" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("a configured range is added to the private set", func(t *testing.T) {
		mustSetTrustProxy(t, "198.51.100.0/24")
		r := requestWith("198.51.100.5:4444", "198.51.100.6, 203.0.113.7")
		if got := ClientIP(r); got != "203.0.113.7" { // peer and second hop trusted
			t.Errorf("got %q", got)
		}
	})

	t.Run("a bogus range refuses to boot like proxy-addr's factory", func(t *testing.T) {
		if err := SetTrustProxy("nonsense"); err == nil {
			t.Fatal("expected an error")
		}
		mustSetTrustProxy(t, "false")
	})

	t.Run("the real private list covers rfc1918 linklocal and v6 loopback", func(t *testing.T) {
		mustSetTrustProxy(t, "private")
		for _, peer := range []string{"10.254.254.2", "172.31.254.3", "192.168.254.5", "169.254.7.8", "[::1]", "[fe80::1]"} {
			// RemoteAddr needs brackets around an IPv6 peer; a real XFF entry
			// has none (ipaddr would throw on them), so strip them for the header.
			bare := strings.TrimSuffix(strings.TrimPrefix(peer, "["), "]")
			r := requestWith(peer+":1234", "198.51.100.9, "+bare)
			if got := ClientIP(r); got != "198.51.100.9" {
				t.Errorf("peer %s: got %q", peer, got)
			}
		}
	})
}

func mustSetTrustProxy(t *testing.T, mode string) {
	t.Helper()
	if err := SetTrustProxy(mode); err != nil {
		t.Fatalf("SetTrustProxy(%q): %v", mode, err)
	}
}
