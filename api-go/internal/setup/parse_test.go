package setup

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/sxntixgo/learn/api-go/internal/httpx"
)

func jsonBody(t *testing.T, raw string) httpx.Body {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return httpx.Body{Kind: httpx.BodyJSON, Value: v}
}

func mustFail(t *testing.T, body httpx.Body, want string) {
	t.Helper()
	_, msg := Parse(body)
	if msg == "" {
		t.Fatalf("expected refusal %q, got acceptance", want)
	}
	if msg != want {
		t.Errorf("message = %q\n          want %q", msg, want)
	}
}

func TestParseRejectsNonObjectsInAllBodyShapes(t *testing.T) {
	want := "A JSON object body is required."
	mustFail(t, httpx.Body{}, want) // absent body (Fastify: undefined)
	mustFail(t, httpx.Body{Kind: httpx.BodyText, Text: "{}"}, want)
	mustFail(t, jsonBody(t, `[]`), want)
	mustFail(t, jsonBody(t, `"str"`), want)
	mustFail(t, jsonBody(t, `null`), want)
}

// The exact messages of api/src/auth/bootstrap.ts parseBootstrapRequest and
// account-fields.ts parseAccount — e2e-api/setup.test.ts compares them verbatim.
func TestParseFieldMessages(t *testing.T) {
	base := `{
		"setupToken": "tok",
		"admin": {"email":"op@example.com","handle":"ops","password":"0123456789ab"},
		"student": {"email":"su@example.com","handle":"stu","password":"0123456789ab"}
	}`

	t.Run("accepts the minimal good body", func(t *testing.T) {
		req, msg := Parse(jsonBody(t, base))
		if msg != "" {
			t.Fatalf("unexpected refusal: %s", msg)
		}
		if req.Admin.Email != "op@example.com" || req.Student.Handle != "stu" || req.Timezone != nil {
			t.Errorf("req = %+v", req)
		}
	})

	mustFail(t, jsonBody(t, `{"setupToken":"  ","admin":{},"student":{}}`), "setupToken is required.")
	mustFail(t, jsonBody(t, `{"admin":{"email":"op@example.com","handle":"ops","password":"0123456789ab"},"student":{"email":"su@example.com","handle":"stu","password":"0123456789ab"}}`), "setupToken is required.")
	mustFail(t, jsonBody(t, `{"setupToken":"tok"}`), "admin is required and must be an object with email, handle and password.")
	mustFail(t, jsonBody(t, strings.Replace(base, `"email":"op@example.com",`, "", 1)), "admin.email is required.")
	mustFail(t, jsonBody(t, strings.Replace(base, `"handle":"ops"`, `"handle":"a!"`, 1)), "admin.handle must be 2-31 characters of a-z, 0-9, hyphen or underscore, starting with a letter or digit.")
	mustFail(t, jsonBody(t, strings.Replace(base, `"handle":"ops"`, `"handle":"setup"`, 1)), `admin.handle "setup" is reserved.`)
	mustFail(t, jsonBody(t, strings.Replace(base, `"password":"0123456789ab"`, `"password":"short"`, 1)), "admin.password must be at least 12 characters.")

	// The student account is only parsed after the admin one validates.
	mustFail(t, jsonBody(t, strings.Replace(base, `"email":"op@example.com"`, `"email":"nope"`, 1)), "admin.email is not a valid email address.")

	// Same-email / same-handle cross checks run after both accounts parse.
	same := strings.Replace(base, `"su@example.com"`, `"op@example.com"`, 1)
	mustFail(t, jsonBody(t, same), "The operator and student accounts must use different email addresses.")
	sameHandle := strings.Replace(base, `"handle":"stu"`, `"handle":"ops"`, 1)
	mustFail(t, jsonBody(t, sameHandle), "The operator and student accounts must use different handles.")

	// Timezone: invalid values quote the raw input exactly as JS JSON.stringify.
	mustFail(t, jsonBody(t, strings.Replace(base, `"setupToken": "tok",`, `"setupToken":"tok","timezone":"Mars/Olympus",`, 1)),
		`Invalid timezone: "Mars/Olympus". Must be a real IANA time zone name (e.g. "America/Denver").`)
	mustFail(t, jsonBody(t, strings.Replace(base, `"setupToken": "tok",`, `"setupToken":"tok","timezone":"+05:00",`, 1)),
		`Invalid timezone: "+05:00". Must be a real IANA time zone name (e.g. "America/Denver").`)

	t.Run("real IANA names are kept verbatim, aliases included", func(t *testing.T) {
		for _, tz := range []string{"America/Denver", "Europe/Berlin", "UTC", "US/Eastern"} {
			req, msg := Parse(jsonBody(t, strings.Replace(base, `"setupToken": "tok",`, `"setupToken":"tok","timezone":"`+tz+`",`, 1)))
			if msg != "" || req.Timezone == nil || *req.Timezone != tz {
				t.Errorf("timezone %q: got (%v, %v)", tz, req.Timezone, msg)
			}
		}
	})

	t.Run("null or absent timezone means null", func(t *testing.T) {
		req, msg := Parse(jsonBody(t, strings.Replace(base, `"setupToken": "tok",`, `"setupToken":"tok","timezone":null,`, 1)))
		if msg != "" || req.Timezone != nil {
			t.Errorf("got (%v, %v)", req.Timezone, msg)
		}
	})
}

func TestAccountNormalizationAndDisplayName(t *testing.T) {
	base := `{
		"setupToken": "tok",
		"admin": {"email":" OP@Example.COM ","handle":" Ops ","password":"0123456789ab"},
		"student": {"email":"su@example.com","handle":"stu","password":"0123456789ab"}
	}`
	req, msg := Parse(jsonBody(t, base))
	if msg != "" {
		t.Fatal(msg)
	}
	if req.Admin.Email != "op@example.com" || req.Admin.Handle != "ops" {
		t.Errorf("normalization: %+v", req.Admin)
	}

	mustFail(t, jsonBody(t, strings.Replace(base, `"handle":" Ops ",`, `"handle":" Ops ","displayName":42,`, 1)),
		"admin.displayName must be a string when provided.")

	long := `{"setupToken":"tok","admin":{"email":"op@example.com","handle":"ops","password":"0123456789ab","displayName":"` + strings.Repeat("é", 81) + `"},"student":{"email":"su@example.com","handle":"stu","password":"x0123456789a"}}`
	if _, msg := Parse(jsonBody(t, long)); msg == "" || !strings.Contains(msg, "displayName must be at most 80 characters") {
		t.Errorf("81 astral-plane-adjacent chars: got %q", msg) // é is 1 UTF-16 unit each
	}

	// An empty/whitespace displayName normalizes to null (stored), like JS.
	req, _ = Parse(jsonBody(t, strings.Replace(base, `"handle":" Ops ",`, `"handle":" Ops ","displayName":"   ",`, 1)))
	if req.Admin.DisplayName != nil {
		t.Errorf("displayName = %q, want null", *req.Admin.DisplayName)
	}

	// Passwords are never trimmed or normalized.
	req, _ = Parse(jsonBody(t, strings.Replace(base, `"password":"0123456789ab"`, `"password":" 0123456789a "`, 1)))
	if req.Admin.Password != " 0123456789a " {
		t.Errorf("password was altered: %q", req.Admin.Password)
	}

	// A 200-character password passes; a 201-character one is refused with the
	// length in the message — the UTF-16 rule, checked on code units.
	pad := strings.Repeat("a", 200)
	if _, msg := Parse(jsonBody(t, strings.Replace(base, `"password":"0123456789ab"`, `"password":"`+pad+`"`, 1))); msg != "" {
		t.Errorf("200-char password refused: %s", msg)
	}
	mustFail(t, jsonBody(t, strings.Replace(base, `"password":"0123456789ab"`, `"password":"`+pad+`b"`, 1)), "admin.password must be at most 200 characters.")
}

func TestGenerateAndHashToken(t *testing.T) {
	a, b := GenerateToken(), GenerateToken()
	if a == b || len(a) < 40 {
		t.Errorf("tokens must be long and fresh: %q", a)
	}
	if strings.ContainsAny(a, "+/=") {
		t.Errorf("token %q is not base64url (must survive copy-paste)", a)
	}
	// hashSetupToken: sha256 hex of the token text (lowercase, 64 chars).
	if h := HashToken("setup-token-for-hashing"); len(h) != 64 || strings.ToLower(h) != h {
		t.Errorf("hash = %q, want lowercase sha256 hex", h)
	}
}

func TestBannerCarriesTheToken(t *testing.T) {
	line := Banner("abc123")
	if !strings.Contains(line, "SETUP TOKEN: abc123") {
		t.Errorf("banner must carry the token for server.ts to capture:\n%s", line)
	}
	if !strings.Contains(line, "THIS INSTANCE HAS NOT BEEN CLAIMED YET.") {
		t.Error("banner lost its heading")
	}
}
