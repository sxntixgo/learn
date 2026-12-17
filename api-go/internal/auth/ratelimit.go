package auth

import (
	"math"
	"sync"
	"time"
)

// LoginRateLimiter mirrors api/src/auth/rate-limit.ts exactly: two keys per
// attempt (ip and account), refusal if EITHER is locked, lockout doubling
// past the threshold with a cap so the mechanism cannot become a DoS on a
// real account. Per-process in memory — same scope note as the original:
// one replica only.

type RateLimitOptions struct {
	MaxAttempts int
	Window      time.Duration
	BaseLockout time.Duration
	MaxLockout  time.Duration
	Now         func() time.Time // injectable clock, so backoff is testable without sleeping
}

var defaultLoginRateLimit = RateLimitOptions{
	MaxAttempts: 5,
	Window:      15 * time.Minute,
	BaseLockout: time.Minute,
	MaxLockout:  30 * time.Minute,
}

type rateEntry struct {
	failures      int
	lastFailureAt time.Time
}

// RateLimitDecision mirrors RateLimitDecision. RetryAfterSeconds is always
// >= 1 while locked (a zero header would invite hammering).
type RateLimitDecision struct {
	Allowed           bool
	RetryAfterSeconds int
}

type LoginRateLimiter struct {
	opts    RateLimitOptions
	now     func() time.Time
	mu      sync.Mutex
	entries map[string]*rateEntry
	// forgetAfter is never shorter than the longest lockout: waiting out a
	// lockout must not also erase the failures that caused it, or the backoff
	// could never reach its second step.
	forgetAfter time.Duration
	lastSweepAt time.Time
}

func NewLoginRateLimiter(opts RateLimitOptions) *LoginRateLimiter {
	if opts.MaxAttempts == 0 && opts.Window == 0 {
		opts = defaultLoginRateLimit
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	forget := opts.Window
	if opts.MaxLockout > forget {
		forget = opts.MaxLockout
	}
	return &LoginRateLimiter{
		opts:        opts,
		now:         now,
		entries:     map[string]*rateEntry{},
		forgetAfter: forget,
		lastSweepAt: now(),
	}
}

// Size exposes the live entry count so pruning is testable.
func (l *LoginRateLimiter) Size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.entries)
}

// lockoutRemaining is #lockoutRemaining, called with l.mu held.
func (l *LoginRateLimiter) lockoutRemaining(key string, at time.Time) time.Duration {
	entry := l.entries[key]
	if entry == nil {
		return 0
	}
	if at.Sub(entry.lastFailureAt) > l.forgetAfter {
		return 0
	}
	if entry.failures < l.opts.MaxAttempts {
		return 0
	}
	steps := uint(entry.failures - l.opts.MaxAttempts)
	lockout := time.Duration(float64(l.opts.BaseLockout) * math.Pow(2, float64(steps)))
	if lockout > l.opts.MaxLockout {
		lockout = l.opts.MaxLockout
	}
	remaining := entry.lastFailureAt.Add(lockout).Sub(at)
	if remaining < 0 {
		return 0
	}
	return remaining
}

// Check may an attempt carrying these keys proceed? The worst (longest)
// lockout of any key wins.
func (l *LoginRateLimiter) Check(keys []string) RateLimitDecision {
	if l.opts.MaxAttempts <= 0 {
		return RateLimitDecision{Allowed: true} // maxAttempts 0 disables, as in rate-limit.ts
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	at := l.now()
	var worst time.Duration
	for _, key := range keys {
		if r := l.lockoutRemaining(key, at); r > worst {
			worst = r
		}
	}
	if worst == 0 {
		return RateLimitDecision{Allowed: true}
	}
	seconds := int(math.Ceil(float64(worst) / float64(time.Second)))
	if seconds < 1 {
		seconds = 1
	}
	return RateLimitDecision{Allowed: false, RetryAfterSeconds: seconds}
}

// RecordFailure records one failed attempt against every key. A failure
// after the window has fully elapsed starts a fresh count rather than
// resuming an old one.
func (l *LoginRateLimiter) RecordFailure(keys []string) {
	if l.opts.MaxAttempts <= 0 {
		return // a disabled limiter never counts, so it can never lock anyone
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	at := l.now()
	l.sweep(at)

	for _, key := range keys {
		entry := l.entries[key]
		if entry == nil || at.Sub(entry.lastFailureAt) > l.forgetAfter {
			l.entries[key] = &rateEntry{failures: 1, lastFailureAt: at}
		} else {
			entry.failures++
			entry.lastFailureAt = at
		}
	}
}

// Reset clears the counters for these keys — called on a successful login.
func (l *LoginRateLimiter) Reset(keys []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, key := range keys {
		delete(l.entries, key)
	}
}

// sweep drops entries that can no longer affect a decision: write path only,
// at most once per window.
func (l *LoginRateLimiter) sweep(at time.Time) {
	if at.Sub(l.lastSweepAt) < l.opts.Window {
		return
	}
	l.lastSweepAt = at
	for key, entry := range l.entries {
		if at.Sub(entry.lastFailureAt) > l.forgetAfter {
			delete(l.entries, key)
		}
	}
}
