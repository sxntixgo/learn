package auth

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Port of api/src/auth/profile-rate-limit.ts. The knobs and refusals are the
// point of that module's header, so they are kept verbatim: API_PROFILE_RATE_LIMIT
// sets ONLY maxAttempts — windowMs/baseLockoutMs/maxLockoutMs stay at 60s
// because routes/profiles.ts documents an invariant between them (a lockout
// shorter than the forget window doubles every next lockout) and exposing
// them would let one .env line break it. "off" is not expressible at all:
// this bucket guards the only public, unauthenticated route, so every
// disable idiom refuses to boot by name.

const ProfileRateLimitEnv = "API_PROFILE_RATE_LIMIT"

// MaxProfileRateLimit (~1700 req/s from one address) and the two loud bounds
// are MAX/LOUD/CRAMPED_PROFILE_RATE_LIMIT in the TS original.
const (
	MaxProfileRateLimit    = 100_000
	loudProfileRateLimit   = 600
	crampedRateLimit       = 10
	defaultProfileAttempts = 60
)

// DefaultProfileRateLimit is DEFAULT_PROFILE_RATE_LIMIT: the shipped default,
// byte-identical to the behaviour before this variable existed.
func DefaultProfileRateLimit() RateLimitOptions {
	return RateLimitOptions{
		MaxAttempts: defaultProfileAttempts,
		Window:      60 * time.Second,
		BaseLockout: 60 * time.Second,
		MaxLockout:  60 * time.Second,
	}
}

var cannotBeDisabled = "There is no way to switch this limiter off: /api/v1/profiles/:handle is public and " +
	"unauthenticated, and the per-IP bucket is the only thing limiting handle enumeration. " +
	"Raise the number instead, or unset " + ProfileRateLimitEnv + " to get the default of " +
	strconv.Itoa(defaultProfileAttempts) + "."

var (
	offIdiomRe    = regexp.MustCompile(`(?i)^(off|none|no|false|unlimited|infinity|inf|disabled?)$`)
	negativeIntRe = regexp.MustCompile(`^-\d+$`)
	digitsOnlyRe  = regexp.MustCompile(`^\d+$`)
)

// ParseProfileRateLimit turns API_PROFILE_RATE_LIMIT into the profile
// limiter's options, or an error whose text is Node's boot refusal. The
// second return value is a line worth printing at boot — "" when the setting
// is unremarkable or unset.
func ParseProfileRateLimit(raw string) (RateLimitOptions, string, error) {
	value := strings.TrimSpace(raw)

	// Unset, or set-but-empty (a half-edited .env line): "I have not chosen",
	// answered with today's production behaviour and no noise.
	if value == "" {
		return DefaultProfileRateLimit(), "", nil
	}

	if offIdiomRe.MatchString(value) {
		return RateLimitOptions{}, "", fmt.Errorf(`%s="%s" is refused. %s`, ProfileRateLimitEnv, value, cannotBeDisabled)
	}

	// Before the digit check so `-1` — the "unlimited" idiom in other limiters
	// — gets the reason it is wrong here, not a shrug.
	if negativeIntRe.MatchString(value) {
		return RateLimitOptions{}, "", fmt.Errorf("%s=%s is refused. A negative limit does not mean "+
			`"unlimited" here — it locks every address out after its first request, taking the `+
			"public profile page down. %s", ProfileRateLimitEnv, value, cannotBeDisabled)
	}

	// Plain decimal digits only: 60.0, 1e3, +60, "60/min" and "sixty" would all
	// become NaN in the limiter's arithmetic, where every comparison is false.
	if !digitsOnlyRe.MatchString(value) {
		return RateLimitOptions{}, "", fmt.Errorf(`%s="%s" is not a whole number of requests per minute. `+
			`It is not a duration, a rate expression like "60/min", or an on/off switch — set it `+
			"to an integer between 1 and %d, or unset it for the default of %d.",
			ProfileRateLimitEnv, value, MaxProfileRateLimit, defaultProfileAttempts)
	}

	// A digits-only string can still overflow int64; that is certainly past
	// the maximum, which JS reaches as an imprecise float instead.
	maxAttempts := MaxProfileRateLimit + 1
	if n, err := strconv.Atoi(value); err == nil {
		maxAttempts = n
	}

	if maxAttempts == 0 { // "0", and also "00"/"000", which the check above does not see
		return RateLimitOptions{}, "", fmt.Errorf("%s=%s is refused. Zero does not mean \"unlimited\" — it "+
			"locks every address out after its first request, so the public profile page would "+
			"serve one view per minute per address. %s", ProfileRateLimitEnv, value, cannotBeDisabled)
	}

	if maxAttempts > MaxProfileRateLimit {
		return RateLimitOptions{}, "", fmt.Errorf("%s=%s exceeds the maximum of %d "+
			"requests per minute per address, which is indistinguishable from no limit at all on "+
			"a public, unauthenticated endpoint. %s",
			ProfileRateLimitEnv, value, MaxProfileRateLimit, cannotBeDisabled)
	}

	options := DefaultProfileRateLimit()
	options.MaxAttempts = maxAttempts

	if maxAttempts > loudProfileRateLimit {
		return options, fmt.Sprintf("%s=%d lets a single address read %d "+
			"public profiles a minute — %dx the default of %d. At that rate a scraper can "+
			"enumerate handles freely; this is a test-harness or trusted-network setting, not a "+
			"production one.",
			ProfileRateLimitEnv, maxAttempts, maxAttempts,
			int(math.Round(float64(maxAttempts)/defaultProfileAttempts)), defaultProfileAttempts), nil
	}

	if maxAttempts < crampedRateLimit {
		return options, fmt.Sprintf("%s=%d is below %d "+
			"requests per minute. One profile page view costs more than one request, and everyone "+
			"behind a shared address counts as one reader (see API_TRUST_PROXY), so ordinary "+
			"browsing will be refused with 429.",
			ProfileRateLimitEnv, maxAttempts, crampedRateLimit), nil
	}

	return options, "", nil
}

// DescribeProfileRateLimit is describeProfileRateLimit: how the effective
// setting reads in a boot log line.
func DescribeProfileRateLimit(options RateLimitOptions) string {
	windowSeconds := math.Round(options.Window.Seconds())
	lockoutSeconds := math.Round(options.MaxLockout.Seconds())
	return fmt.Sprintf("%d requests per %.0fs per address, then a %.0fs lockout",
		options.MaxAttempts, windowSeconds, lockoutSeconds)
}
