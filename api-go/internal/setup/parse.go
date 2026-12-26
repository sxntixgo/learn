package setup

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/sxntixgo/learn/api-go/internal/httpx"
)

// The field rules of internal/auth, mirrored verbatim: same
// bounds (in UTF-16 units, as JS .length counts them), same patterns, same
// messages. These are shared with the login route through their own copies —
// do not "unify" them here; each caller validates its own fields exactly as
// its TypeScript twin did.
const (
	minPasswordLength = 12
	maxPasswordLength = 200
	maxEmailLength    = 254
	maxDisplayNameLen = 80
)

var (
	handlePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,30}$`)
	emailPattern  = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
)

// RESERVED_HANDLES from account-fields.ts — handles that would shadow a route.
var reservedHandles = map[string]bool{
	"admin": true, "administrator": true, "api": true, "assets": true,
	"help": true, "login": true, "logout": true, "me": true,
	"moderator": true, "public": true, "register": true, "root": true,
	"settings": true, "setup": true, "static": true, "support": true,
	"system": true, "u": true,
}

type Account struct {
	Email       string
	Handle      string
	Password    string
	DisplayName *string
}

type Request struct {
	SetupToken string
	Admin      Account
	Timezone   *string
}

// Parse is parseBootstrapRequest: normalize everything BEFORE any database
// touch, so a malformed wizard submission cannot consume the one-time claim.
// The second return value is the refusal message — wire-visible, empty on
// success.
func Parse(body httpx.Body) (Request, string) {
	obj, ok := body.Value.(map[string]any)
	if body.Kind != httpx.BodyJSON || !ok {
		return Request{}, "A JSON object body is required."
	}

	setupToken, isString := obj["setupToken"].(string)
	if !isString || strings.TrimSpace(setupToken) == "" {
		return Request{}, "setupToken is required."
	}

	raw, ok := obj["admin"].(map[string]any)
	if !ok {
		return Request{}, "admin is required and must be an object with email, handle and password."
	}
	admin, msg := ParseAccount(raw, "admin.")
	if msg != "" {
		return Request{}, msg
	}
	var timezone *string
	if raw, present := obj["timezone"]; present && raw != nil {
		tz, isStr := raw.(string)
		if !isStr || !isValidTimeZone(tz) {
			return Request{}, "Invalid timezone: " + jsonString(raw) + `. Must be a real IANA time zone name (e.g. "America/Denver").`
		}
		timezone = &tz
	}

	setupToken = strings.TrimSpace(setupToken)
	return Request{SetupToken: setupToken, Admin: admin, Timezone: timezone}, ""
}

// ParseAccount reads the account somebody makes for themselves, at the first
// setup and when registering. prefix goes before a field's name in the message.
func ParseAccount(account map[string]any, prefix string) (Account, string) {
	rawEmail, isStr := account["email"].(string)
	if !isStr {
		return Account{}, prefix + "email is required."
	}
	email := strings.ToLower(strings.TrimSpace(rawEmail))
	if httpx.UTF16Len(email) > maxEmailLength || !emailPattern.MatchString(email) {
		return Account{}, prefix + "email is not a valid email address."
	}

	handle, msg := parseHandle(account["handle"], prefix)
	if msg != "" {
		return Account{}, msg
	}

	password, ok := account["password"].(string)
	if !ok || httpx.UTF16Len(password) < minPasswordLength {
		return Account{}, prefix + "password must be at least 12 characters."
	}
	if httpx.UTF16Len(password) > maxPasswordLength {
		return Account{}, prefix + "password must be at most 200 characters."
	}

	var displayName *string
	if rawName, present := account["displayName"]; present && rawName != nil {
		name, isStr := rawName.(string)
		if !isStr {
			return Account{}, prefix + "displayName must be a string when provided."
		}
		name = strings.TrimSpace(name)
		if httpx.UTF16Len(name) > maxDisplayNameLen {
			return Account{}, prefix + "displayName must be at most 80 characters."
		}
		if name != "" {
			displayName = &name
		}
	}

	return Account{Email: email, Handle: handle, Password: password, DisplayName: displayName}, ""
}

// parseField is parseHandle: normalize (trim + lowercase), then the database's
// own pattern, then the reserved list.
func parseHandle(raw any, prefix string) (string, string) {
	value, isStr := raw.(string)
	if !isStr {
		return "", prefix + "handle is required."
	}
	handle := strings.ToLower(strings.TrimSpace(value))
	if !handlePattern.MatchString(handle) {
		return "", prefix + "handle must be 2-31 characters of a-z, 0-9, hyphen or underscore, starting with a letter or digit."
	}
	if reservedHandles[handle] {
		return "", prefix + `handle "` + handle + `" is reserved.`
	}
	return handle, ""
}

// isValidTimeZone mirrors time/timezone.ts: real IANA names only. Go's
// LoadLocation resolves the same alias links Intl canonicalizes through
// (US/Eastern → America/New_York), rejects bare offsets, and — with tzdata
// embedded above — does not depend on the host's zoneinfo. "Local" is
// rejected: it is a Go sentinel meaning the server's own zone, never an IANA
// name, and Intl refuses it.
func isValidTimeZone(tz string) bool {
	if strings.TrimSpace(tz) == "" || tz == "Local" {
		return false
	}
	_, err := time.LoadLocation(tz)
	return err == nil
}

// jsonString is JS JSON.stringify for the shapes a JSON body can hold.
func jsonString(v any) string {
	if s, ok := v.(string); ok {
		b, err := json.Marshal(s)
		if err != nil {
			return `"` + s + `"`
		}
		return string(b)
	}
	switch value := v.(type) {
	case json.Number:
		return value.String()
	case bool:
		if value {
			return "true"
		}
		return "false"
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return "null"
		}
		return string(b)
	}
}
