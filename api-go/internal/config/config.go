// Package config reads the API's environment, mirroring what the retired Node API
// and auth/trust-proxy.ts accept. The values are wire-visible: a refused
// spelling of API_TRUST_PROXY must refuse to boot here exactly as Fastify does.
package config

import (
	"fmt"
	"os"
	"strconv"
)

type Config struct {
	Port        int
	DatabaseURL string
	// TrustProxy is the resolved API_TRUST_PROXY mode: "false", "true",
	// "private", or a raw IP/CIDR list. G1 never resolves an ip from it —
	// the login limiter keys off the socket address, as Fastify does with
	// trustProxy unset (the contract environment sets none).
	TrustProxy string
}

// Load reads os.Getenv. A numeric API_TRUST_PROXY above zero is refused at
// boot: Fastify 5.12.5 removed hop counts because X-Forwarded-* could be
// spoofed through them, and "0" survives only as a legacy spelling of false.
func Load() (Config, error) {
	return load(os.Getenv)
}

func load(getenv func(string) string) (Config, error) {
	cfg := Config{Port: 3001, DatabaseURL: getenv("DATABASE_URL")}

	if raw := getenv("API_PORT"); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 1 || port > 65535 {
			return Config{}, fmt.Errorf("API_PORT must be a TCP port number, got %q", raw)
		}
		cfg.Port = port
	}

	mode, err := ParseTrustProxy(getenv("API_TRUST_PROXY"))
	if err != nil {
		return Config{}, err
	}
	cfg.TrustProxy = mode
	return cfg, nil
}

// ParseTrustProxy mirrors auth/trust-proxy.ts: unset/"false"/"off" trust
// nothing, "private" trusts loopback and private ranges, "true" trusts every
// hop, anything else is taken as a named IP/CIDR list. Digits are the trap:
// "0" means false (a truthy-string relic), any larger number refuses to boot.
func ParseTrustProxy(raw string) (string, error) {
	switch raw {
	case "", "false", "off":
		return "false", nil
	case "true":
		return "true", nil
	case "private":
		return "private", nil
	}

	if n, err := strconv.Atoi(raw); err == nil {
		if n == 0 {
			return "false", nil
		}
		return "", fmt.Errorf("API_TRUST_PROXY=%q is no longer supported: hop counts were removed in Fastify 5.12.5. Use \"private\", \"true\" or a CIDR list.", raw)
	}

	return raw, nil
}
