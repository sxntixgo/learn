package config

import "testing"

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestDefaults(t *testing.T) {
	cfg, err := load(env(map[string]string{}))
	if err != nil {
		t.Fatalf("empty environment must load: %v", err)
	}
	if cfg.Port != 3001 {
		t.Errorf("Port = %d, want 3001", cfg.Port)
	}
	if cfg.TrustProxy != "false" {
		t.Errorf("TrustProxy = %q, want \"false\" when unset", cfg.TrustProxy)
	}
}

func TestPort(t *testing.T) {
	cfg, err := load(env(map[string]string{"API_PORT": "4000"}))
	if err != nil || cfg.Port != 4000 {
		t.Fatalf("API_PORT=4000: got (%d, %v)", cfg.Port, err)
	}
	for _, bad := range []string{"nope", "0", "-1", "70000"} {
		if _, err := load(env(map[string]string{"API_PORT": bad})); err == nil {
			t.Errorf("API_PORT=%q must be refused", bad)
		}
	}
}

func TestAppSecret(t *testing.T) {
	// Unset is the supported "no in-app SSO" state; too short refuses boot.
	cfg, err := load(env(map[string]string{}))
	if err != nil || cfg.AppSecret != "" {
		t.Fatalf("unset APP_SECRET: got (%q, %v), want (\"\", nil)", cfg.AppSecret, err)
	}
	long := "0123456789abcdef0123456789abcdef"
	cfg, err = load(env(map[string]string{"APP_SECRET": long}))
	if err != nil || cfg.AppSecret != long {
		t.Fatalf("valid APP_SECRET: got (%q, %v)", cfg.AppSecret, err)
	}
	for _, short := range []string{"x", "0123456789abcdef0123456789abcde"} { // 1 and 31 bytes
		if _, err := load(env(map[string]string{"APP_SECRET": short})); err == nil {
			t.Errorf("APP_SECRET of %d bytes must refuse boot", len(short))
		}
	}
}

func TestTrustProxySpellings(t *testing.T) {
	cases := map[string]string{
		"":                "false",
		"false":           "false",
		"off":             "false",
		"0":               "false", // legacy spelling of false, not a hop count
		"true":            "true",
		"private":         "private",
		"198.51.100.0/24": "198.51.100.0/24",
		"203.0.113.5":     "203.0.113.5",
	}
	for raw, want := range cases {
		got, err := ParseTrustProxy(raw)
		if err != nil || got != want {
			t.Errorf("ParseTrustProxy(%q) = (%q, %v), want (%q, nil)", raw, got, err, want)
		}
	}

	// Fastify 5.12.5 removed hop counts: a number above zero refuses to boot.
	if _, err := ParseTrustProxy("1"); err == nil {
		t.Error(`API_TRUST_PROXY="1" must refuse to boot`)
	}
	if _, err := load(env(map[string]string{"API_TRUST_PROXY": "2"})); err == nil {
		t.Error("Load must propagate the hop-count refusal")
	}
}
