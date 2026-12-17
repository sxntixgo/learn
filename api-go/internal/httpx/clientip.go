package httpx

import (
	"net"
	"net/http"
	"strings"
	"sync"
)

// ClientIP reproduces what Fastify computes for request.ip once trustProxy is
// configured: @fastify/proxy-addr with mode "all". The route table registers
// no preHandler of its own — the plugin adds exactly one onRequest hook that
// rewrites request.ip, so this helper (not a middleware) is the faithful port.
//
// With X-Forwarded-For present, proxy-addr's forwarded.parse splits on ",",
// TRIMS each segment and DROPS empty ones; the address list becomes
// [peerIp, ...xffReversed]. Then: walk that list from the peer trusting every
// address while it matches a configured trust range (or is a loopback /
// private-network address), stop at the first untrusted one and take the LAST
// surviving entry; the final entry — leftmost XFF — is never tested, so an
// attacker cannot erase their own hop. Without the header that is request.ip,
// exactly as today. mode "false" keeps the socket address; mode "true" trusts
// every hop, so the leftmost XFF value wins.

const (
	modeFalse = "false"
	modeTrue  = "true"
)

var (
	trustMu    sync.RWMutex
	trustMode  = modeFalse
	trustNets  []*net.IPNet // parsed from a CIDR/IP list; nil for false/true
	trustError error        // surfaced by the next SetTrustProxy call, as boot fails on it
)

// SetTrustProxy configures client-IP resolution at boot. The mode string is
// what config.ParseTrustProxy normalised API_TRUST_PROXY to: "false", "true"
// or a comma-separated IP/CIDR list. An unparseable entry refuses to boot, as
// @fastify/proxy-addr's factory does.
func SetTrustProxy(mode string) error {
	trustMu.Lock()
	defer trustMu.Unlock()
	if mode == modeFalse || mode == modeTrue || mode == "private" {
		// "private" trusts exactly proxy-addr's isPrivate set — the same list
		// every other mode already trusts, so no extra nets are stored.
		trustMode, trustNets = mode, nil
		return nil
	}
	var nets []*net.IPNet
	for _, entry := range strings.Split(mode, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if ip, ipnet, err := net.ParseCIDR(entry); err == nil {
			_ = ip
			nets = append(nets, ipnet)
			continue
		}
		ip := net.ParseIP(entry)
		if ip == nil {
			trustError = &TrustProxyError{Entry: entry}
			return trustError
		}
		bits := 32
		if ip.To4() == nil {
			bits = 128
		}
		nets = append(nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, len(ip)*8)})
	}
	trustMode, trustNets = mode, nets
	return nil
}

type TrustProxyError struct{ Entry string }

func (e *TrustProxyError) Error() string {
	return `trusted addresses list has an invalid range: "` + e.Entry + `"`
}

// ClientIP is request.ip as a route would see it.
func ClientIP(r *http.Request) string {
	peer := peerAddress(r)
	trustMu.RLock()
	mode, nets := trustMode, trustNets
	trustMu.RUnlock()

	if mode != modeTrue && mode != modeFalse {
		// A configured range list is added to proxy-addr's isPrivate set
		// (isPrivate ranges are trusted even when not listed).
		nets = append(append([]*net.IPNet{}, nets...), privateNets...)
	}

	header := r.Header.Get("X-Forwarded-For")
	if header == "" {
		return peer
	}
	var hops []string // xffReversed: rightmost first, leftmost last
	for _, seg := range strings.Split(header, ",") {
		seg = strings.TrimSpace(seg)
		if seg != "" {
			hops = append([]string{seg}, hops...)
		}
	}
	all := append([]string{peer}, hops...) // forwarded(): [socketAddr, ...reversed]
	if len(all) == 1 || mode == modeTrue {
		// Only the peer survives an all-empty header; a trust-everything mode
		// never truncates, so the leftmost hop wins.
		return all[len(all)-1]
	}
	// alladdrs truncates at the first untrusted entry among indices
	// 0..len-2 — keeping THAT entry, which is why an attacker's extra hop
	// cannot erase itself: it becomes the result. The final entry is never
	// trust-tested and needs not parse as an address at all.
	for _, addr := range all[:len(all)-1] {
		if !trustsAddress(addr, nets) {
			return addr
		}
	}
	return all[len(all)-1]
}

func peerAddress(r *http.Request) string {
	addr := r.RemoteAddr
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return addr
}

func trustsAddress(addr string, nets []*net.IPNet) bool {
	ip := net.ParseIP(addr)
	if ip == nil {
		return false // unparseable → untrusted, exactly as ipaddr.parse throwing does
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4 // IPv4-mapped addresses (incl. ::ffff:x.x.x.x) match the v4 ranges
	}
	for _, n := range nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// privateNets mirrors proxy-addr's isPrivate set: the ranges that are always
// trusted under mode "all" — loopback, link-local and RFC1918/4193.
var privateNets = mustNets(
	"127.0.0.0/8", "::1/128",
	"169.254.0.0/16", "fe80::/10",
	"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7",
)

func mustNets(cidrs ...string) []*net.IPNet {
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			panic("httpx: bad private range " + c)
		}
		nets = append(nets, n)
	}
	return nets
}
