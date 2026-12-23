package auth

import (
	"fmt"
	"testing"
	"time"
)

const (
	testMaxAttempts = 3
	testLockout     = 15 * time.Minute
)

func newThrottle(t *testing.T, clock Clock) *Throttle {
	t.Helper()
	return NewThrottle(clock,
		func() int { return testMaxAttempts },
		func() time.Duration { return testLockout },
	)
}

// allowed is the common assertion: Check reports no lockout for ip.
func allowed(th *Throttle, ip string) bool {
	_, locked := th.Check(ip)
	return !locked
}

func TestThrottleLocksOutAfterMaxAttempts(t *testing.T) {
	clock := newFakeClock()
	th := newThrottle(t, clock)
	const ip = "203.0.113.7"

	for i := 1; i < testMaxAttempts; i++ {
		if _, locked := th.Fail(ip); locked {
			t.Fatalf("locked out after %d failures, want %d", i, testMaxAttempts)
		}
		if !allowed(th, ip) {
			t.Fatalf("not allowed after %d failures, want allowed", i)
		}
	}

	until, locked := th.Fail(ip)
	if !locked {
		t.Fatalf("not locked out after %d failures", testMaxAttempts)
	}
	if want := clock.Now().Add(testLockout); !until.Equal(want) {
		t.Errorf("lockout until %v, want %v", until, want)
	}
	if allowed(th, ip) {
		t.Fatal("Check reported allowed while locked out")
	}
}

func TestThrottleRecoversAfterTheLockoutWindow(t *testing.T) {
	clock := newFakeClock()
	th := newThrottle(t, clock)
	const ip = "203.0.113.7"

	for range testMaxAttempts {
		th.Fail(ip)
	}
	if allowed(th, ip) {
		t.Fatal("Check reported allowed inside the lockout window")
	}

	// One nanosecond short of the window, still locked.
	clock.advance(testLockout - time.Nanosecond)
	if allowed(th, ip) {
		t.Fatal("Check reported allowed before the lockout expired")
	}

	clock.advance(time.Nanosecond)
	if !allowed(th, ip) {
		t.Fatal("Check reported locked after the lockout expired")
	}
}

// The lockout is fixed, not extended: a client that keeps knocking must not be
// able to push its own deadline out.
func TestThrottleDoesNotExtendAnActiveLockout(t *testing.T) {
	clock := newFakeClock()
	th := newThrottle(t, clock)
	const ip = "203.0.113.7"

	for range testMaxAttempts {
		th.Fail(ip)
	}
	first, _ := th.LockedUntil(ip)

	clock.advance(time.Minute)
	th.Fail(ip)
	th.Fail(ip)

	got, locked := th.LockedUntil(ip)
	if !locked {
		t.Fatal("LockedUntil reports no lockout")
	}
	if !got.Equal(first) {
		t.Fatalf("lockout moved from %v to %v; it must not be extended", first, got)
	}
}

func TestThrottleCountsPerIPIndependently(t *testing.T) {
	clock := newFakeClock()
	th := newThrottle(t, clock)

	const offender, bystander = "203.0.113.7", "203.0.113.8"
	for range testMaxAttempts {
		th.Fail(offender)
	}
	if allowed(th, offender) {
		t.Fatal("the offender is not locked out")
	}
	if !allowed(th, bystander) {
		t.Fatal("an unrelated IP was locked out by another IP's failures")
	}
}

// The global counter answers an attacker who rotates source addresses. It must
// put the browser check in front of everyone and lock nobody out: the operator is
// one of the clients it would lock.
func TestThrottleGlobalLimitChallengesInsteadOfLocking(t *testing.T) {
	clock := newFakeClock()
	th := newThrottle(t, clock)
	const operator = "192.0.2.99"

	// Distinct IPs each stay below the per-IP limit, so only the global counter
	// can be what trips.
	for i := range testMaxAttempts * globalMultiplier {
		if th.Challenged(operator) {
			t.Fatalf("an unrelated client is challenged after %d failures", i)
		}
		if _, locked := th.Fail(fmt.Sprintf("198.51.%d.%d", i/250, i%250+1)); locked {
			t.Fatalf("failure %d locked out a client with one failure", i+1)
		}
	}

	if !allowed(th, operator) {
		t.Fatal("other clients' failures locked the operator out")
	}
	if !th.Challenged(operator) {
		t.Fatal("no browser check although the global limit is exhausted")
	}

	clock.advance(testLockout)
	if th.Challenged(operator) {
		t.Fatal("the global check did not lapse with its window")
	}
}

// One IPv6 customer holds a whole /64, so its addresses share one counter.
func TestThrottleCountsAnIPv6NetworkAsOneClient(t *testing.T) {
	th := newThrottle(t, newFakeClock())

	for i := range testMaxAttempts {
		th.Fail(fmt.Sprintf("2001:db8:1:2::%x", i+1))
	}
	if allowed(th, "2001:db8:1:2:ffff::1") {
		t.Fatal("another address in the same /64 is not locked out")
	}
	if !allowed(th, "2001:db8:1:3::1") {
		t.Fatal("a neighbouring /64 was locked out")
	}
	th.Reset("2001:db8:1:2::abcd")
	if !allowed(th, "2001:db8:1:2::1") {
		t.Fatal("a login from the /64 did not clear its counter")
	}
}

func TestClientKey(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.7":        "203.0.113.7",
		"::ffff:203.0.113.7": "203.0.113.7",
		"2001:db8:1:2:3::4":  "2001:db8:1:2::/64",
		"fe80::1%eth0":       "fe80::/64",
		"@":                  "@",
	} {
		if got := clientKey(in); got != want {
			t.Errorf("clientKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// The global limit must not be reachable by one ordinary client: a handful of bad
// requests from anywhere should not put the browser check in front of everyone.
func TestGlobalLimitIsLooserThanPerIP(t *testing.T) {
	clock := newFakeClock()
	th := newThrottle(t, clock)

	for i := range testMaxAttempts {
		th.Fail(fmt.Sprintf("198.51.100.%d", i+1))
	}
	if th.Challenged("192.0.2.99") {
		t.Fatalf("%d failures across distinct IPs tripped the global counter; it must be looser than the per-IP limit", testMaxAttempts)
	}
}

// A successful login clears that IP's count but not the global one: one success
// must not erase the failures every other client produced.
func TestThrottleResetClearsOnlyThatIP(t *testing.T) {
	clock := newFakeClock()
	th := newThrottle(t, clock)
	const ip = "203.0.113.7"

	th.Fail(ip)
	th.Fail(ip)
	th.Reset(ip)

	// One more failure now leaves the count at one; without the reset it would
	// already be at three and locked.
	if _, locked := th.Fail(ip); locked {
		t.Fatal("locked out after a reset plus one failure")
	}
	if !allowed(th, ip) {
		t.Fatal("not allowed after a reset plus one failure")
	}
}

func TestThrottleGCForgetsExpiredEntries(t *testing.T) {
	clock := newFakeClock()
	th := newThrottle(t, clock)

	for _, ip := range []string{"203.0.113.1", "203.0.113.2", "203.0.113.3"} {
		th.Fail(ip)
	}
	if got := len(th.perIP); got != 3 {
		t.Fatalf("tracked %d IPs, want 3", got)
	}

	// Past the GC interval and past the lockout, the next call drops all three.
	clock.advance(th.gcEvery + testLockout + time.Minute)
	th.Check("203.0.113.4")
	if got := len(th.perIP); got != 0 {
		t.Fatalf("tracked %d IPs after GC, want 0", got)
	}

	// A recent count survives the same sweep, so GC ages entries rather than
	// clearing the map.
	th.Fail("203.0.113.5")
	clock.advance(time.Minute)
	th.Check("203.0.113.6")
	if got := len(th.perIP); got != 1 {
		t.Fatalf("tracked %d IPs after a second GC, want 1 (the recent entry)", got)
	}
}

// TestThrottleChallengedFromFirstFailureUntilSuccess proves the browser check is
// required from the first failed login, stays required through a lockout and
// after it, and is lifted only by a successful login.
func TestThrottleChallengedFromFirstFailureUntilSuccess(t *testing.T) {
	clock := newFakeClock()
	th := newThrottle(t, clock)
	const ip = "203.0.113.7"

	if th.Challenged(ip) {
		t.Fatal("a client with no failure is challenged")
	}

	th.Fail(ip)
	if !th.Challenged(ip) {
		t.Fatal("not challenged after the first failure")
	}

	for range testMaxAttempts - 1 {
		th.Fail(ip)
	}
	if _, locked := th.Check(ip); !locked {
		t.Fatal("expected a lockout after max attempts")
	}
	if !th.Challenged(ip) {
		t.Fatal("not challenged while locked out")
	}

	clock.advance(testLockout + time.Second)
	if !th.Challenged(ip) {
		t.Fatal("challenge lapsed as soon as the lockout ended")
	}

	th.Reset(ip)
	if th.Challenged(ip) {
		t.Fatal("still challenged after a successful login")
	}
}

// TestThrottleChallengeLapsesWhenIdle proves the record is dropped by GC once an
// address has been quiet for the GC interval, so a single old typo does not
// challenge a visitor forever.
func TestThrottleChallengeLapsesWhenIdle(t *testing.T) {
	clock := newFakeClock()
	th := newThrottle(t, clock)
	const ip = "203.0.113.7"

	th.Fail(ip)
	clock.advance(2 * time.Hour)
	if th.Challenged(ip) {
		t.Fatal("challenge still on after two idle hours")
	}
}
