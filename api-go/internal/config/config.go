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
	// AppSecret is the raw APP_SECRET: set, in-app SSO settings are possible
	// (gokit ssoconfig seals the client secret under it); unset, they are not
	// and env-configured SSO stays the only way. A value present but too short
	// refuses boot — silently running without a usable seal would let an admin
	// save settings nothing can decrypt later.
	AppSecret string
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

	rawSecret := getenv("APP_SECRET")
	if len(rawSecret) > 0 && len(rawSecret) < 32 {
		return Config{}, fmt.Errorf("APP_SECRET must be at least 32 bytes — generate one with `openssl rand -base64 48` (got %d bytes)", len(rawSecret))
	}
	cfg.AppSecret = rawSecret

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
