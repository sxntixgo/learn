package auth

import (
	"testing"
	"time"
)

// fakeClock drives the limiter without sleeping, mirroring rate-limit.ts's
// injectable `now`.
type fakeClock struct{ at time.Time }

func (c *fakeClock) Now() time.Time          { return c.at }
func (c *fakeClock) Advance(d time.Duration) { c.at = c.at.Add(d) }

func newTestLimiter(t *testing.T) (*LoginRateLimiter, *fakeClock) {
	t.Helper()
	clock := &fakeClock{at: time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)}
	lim := NewLoginRateLimiter(RateLimitOptions{
		MaxAttempts: 5,
		Window:      15 * time.Minute,
		BaseLockout: time.Minute,
		MaxLockout:  30 * time.Minute,
		Now:         clock.Now,
	})
	return lim, clock
}

func TestAllowedUntilThresholdThenLocked(t *testing.T) {
	lim, _ := newTestLimiter(t)
	keys := []string{"ip:1.2.3.4", "account:a@b.c"}

	for i := 0; i < 5; i++ {
		if d := lim.Check(keys); !d.Allowed {
			t.Fatalf("attempt %d should be allowed (threshold is 5 failures)", i+1)
		}
		lim.RecordFailure(keys)
	}

	d := lim.Check(keys)
	if d.Allowed {
		t.Fatal("6th attempt must be locked after 5 failures")
	}
	if d.RetryAfterSeconds != 60 {
		t.Fatalf("first lockout is the base minute, got %ds", d.RetryAfterSeconds)
	}

	// Either key alone still refuses — neither attack shape slips past.
	if lim.Check([]string{"ip:1.2.3.4"}).Allowed || lim.Check([]string{"account:a@b.c"}).Allowed {
		t.Fatal("both keys must lock")
	}
	// An unrelated caller is untouched.
	if !lim.Check([]string{"ip:9.9.9.9", "account:z@z.z"}).Allowed {
		t.Fatal("unrelated keys must stay allowed")
	}
}

func TestBackoffDoublesAndCaps(t *testing.T) {
	lim, clock := newTestLimiter(t)
	keys := []string{"ip:x"}

	for i := 0; i < 5; i++ {
		lim.RecordFailure(keys)
	}
	// failures=5 → steps=0 → base 60s.
	if d := lim.Check(keys); d.RetryAfterSeconds != 60 {
		t.Fatalf("steps 0: want 60, got %d", d.RetryAfterSeconds)
	}

	for _, want := range []int{120, 240, 480, 960, 1800, 1800} { // 30min cap holds
		clock.Advance(time.Duration(want/2) * time.Second) // still inside the current lockout? no — advance half then record another failure anyway to step up
		lim.RecordFailure(keys)
		d := lim.Check(keys)
		if d.Allowed {
			t.Fatalf("expected locked, got allowed")
		}
		if d.RetryAfterSeconds != want {
			t.Fatalf("backoff step: want %ds, got %ds", want, d.RetryAfterSeconds)
		}
	}
}

func TestLockoutExpiresAndForgotten(t *testing.T) {
	lim, clock := newTestLimiter(t)
	keys := []string{"ip:x"}
	for i := 0; i < 5; i++ {
		lim.RecordFailure(keys)
	}

	clock.Advance(60*time.Second + time.Millisecond) // forgetAfter = max(window=15m, cap=30m) — still remembered…
	if d := lim.Check(keys); !d.Allowed {
		t.Fatal("waiting out the 60s lockout must allow again")
	} else if d.RetryAfterSeconds != 0 {
		t.Fatalf("allowed decision carries no retry-after, got %d", d.RetryAfterSeconds)
	}

	// But the failure count is still remembered inside forgetAfter: one more
	// failure steps the backoff to its second level.
	lim.RecordFailure(keys)
	if d := lim.Check(keys); d.Allowed || d.RetryAfterSeconds != 120 {
		t.Fatalf("second step expected (120s), got %+v", d)
	}

	// Past forgetAfter the slate is clean: a lone failure never locks.
	clock.Advance(31 * time.Minute)
	lim.RecordFailure(keys)
	if !lim.Check(keys).Allowed {
		t.Fatal("failures older than forgetAfter must be forgotten")
	}
}

func TestResetClearsCounters(t *testing.T) {
	lim, _ := newTestLimiter(t)
	keys := []string{"ip:x", "account:a"}
	for i := 0; i < 5; i++ {
		lim.RecordFailure(keys)
	}
	if lim.Check(keys).Allowed {
		t.Fatal("locked before reset")
	}
	lim.Reset(keys)
	if !lim.Check(keys).Allowed {
		t.Fatal("successful login must clear both counters")
	}
}

func TestSweepPrunesDeadEntries(t *testing.T) {
	lim, clock := newTestLimiter(t)
	for i := 0; i < 10; i++ {
		lim.RecordFailure([]string{"ip:" + string(rune('a'+i))})
	}
	if lim.Size() != 10 {
		t.Fatalf("want 10 entries, got %d", lim.Size())
	}

	clock.Advance(31 * time.Minute) // past forgetAfter and the sweep cadence
	lim.RecordFailure([]string{"ip:z"})
	if lim.Size() != 1 {
		t.Fatalf("sweep must drop the ten dead entries, size is %d", lim.Size())
	}
}
