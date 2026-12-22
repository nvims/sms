package ratelimit

import (
	"net/netip"
	"testing"
	"time"
)

// clock is a manual time source for tests.
type clock struct{ t time.Time }

func (c *clock) now() time.Time              { return c.t }
func (c *clock) advance(d time.Duration)     { c.t = c.t.Add(d) }
func newClock() *clock                       { return &clock{t: time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)} }
func addr(t *testing.T, s string) netip.Addr { t.Helper(); return netip.MustParseAddr(s) }

var testRules = map[string]Rule{"tight": {Burst: 3, Every: 10 * time.Second}}

func TestAllowBurstThenRefuse(t *testing.T) {
	t.Parallel()

	c := newClock()
	l := newLimiter(testRules, c.now, 100)
	client := addr(t, "192.0.2.1")

	for i := range 3 {
		if d := l.Allow("tight", client); !d.Allowed {
			t.Fatalf("request %d refused, want allowed within burst", i+1)
		}
	}

	d := l.Allow("tight", client)
	if d.Allowed {
		t.Fatal("request 4 allowed, want refused after burst")
	}

	if !d.FirstRefusal {
		t.Error("FirstRefusal = false on first refusal")
	}

	if d.RetryAfter != 10*time.Second {
		t.Errorf("RetryAfter = %v, want 10s", d.RetryAfter)
	}

	if d := l.Allow("tight", client); d.Allowed || d.FirstRefusal {
		t.Errorf("second refusal = %+v, want refused and not first", d)
	}
}

func TestAllowRefills(t *testing.T) {
	t.Parallel()

	c := newClock()
	l := newLimiter(testRules, c.now, 100)
	client := addr(t, "192.0.2.1")

	for range 3 {
		l.Allow("tight", client)
	}

	c.advance(4 * time.Second)

	if d := l.Allow("tight", client); d.Allowed || d.RetryAfter != 6*time.Second {
		t.Errorf("after 4s = %+v, want refused with RetryAfter 6s", d)
	}

	c.advance(6 * time.Second)

	if d := l.Allow("tight", client); !d.Allowed {
		t.Error("after 10s refused, want one request allowed")
	}

	if d := l.Allow("tight", client); d.Allowed {
		t.Error("second request after 10s allowed, want refused")
	}

	c.advance(time.Hour)

	for i := range 3 {
		if d := l.Allow("tight", client); !d.Allowed {
			t.Fatalf("after an hour, request %d refused: refill must cap at the burst, not exceed it", i+1)
		}
	}

	if d := l.Allow("tight", client); d.Allowed {
		t.Error("refill went past the burst")
	}
}

func TestAllowKeysByClientAndClass(t *testing.T) {
	t.Parallel()

	rules := map[string]Rule{
		"a": {Burst: 1, Every: time.Minute},
		"b": {Burst: 1, Every: time.Minute},
	}
	l := newLimiter(rules, newClock().now, 100)

	l.Allow("a", addr(t, "192.0.2.1"))

	if d := l.Allow("a", addr(t, "192.0.2.2")); !d.Allowed {
		t.Error("another IPv4 client shares the bucket")
	}

	if d := l.Allow("b", addr(t, "192.0.2.1")); !d.Allowed {
		t.Error("another class shares the bucket")
	}

	if d := l.Allow("a", addr(t, "::ffff:192.0.2.1")); d.Allowed {
		t.Error("an IPv4-mapped address escapes its IPv4 bucket")
	}

	l.Allow("a", addr(t, "2001:db8:1:2::1"))

	if d := l.Allow("a", addr(t, "2001:db8:1:2:ffff::9")); d.Allowed {
		t.Error("an address in the same IPv6 /64 escapes the limit")
	}

	if d := l.Allow("a", addr(t, "2001:db8:1:3::1")); !d.Allowed {
		t.Error("another IPv6 /64 shares the bucket")
	}
}

func TestAllowUnknownClassIsUnlimited(t *testing.T) {
	t.Parallel()

	l := newLimiter(testRules, newClock().now, 100)
	if l.Has("other") {
		t.Fatal(`Has("other") = true`)
	}

	for range 100 {
		if d := l.Allow("other", addr(t, "192.0.2.1")); !d.Allowed {
			t.Fatal("unknown class limited")
		}
	}
}

func TestAllowFullLimiterLetsNewClientsThrough(t *testing.T) {
	t.Parallel()

	c := newClock()
	l := newLimiter(testRules, c.now, 2)

	l.Allow("tight", addr(t, "192.0.2.1"))
	l.Allow("tight", addr(t, "192.0.2.2"))

	d := l.Allow("tight", addr(t, "192.0.2.3"))
	if !d.Allowed || !d.Overflow {
		t.Fatalf("new client on a full limiter = %+v, want allowed with Overflow", d)
	}

	if d := l.Allow("tight", addr(t, "192.0.2.4")); !d.Allowed || d.Overflow {
		t.Errorf("second overflow = %+v, want allowed and not reported again", d)
	}

	// Clients already tracked are still limited.
	for range 2 {
		l.Allow("tight", addr(t, "192.0.2.1"))
	}

	if d := l.Allow("tight", addr(t, "192.0.2.1")); d.Allowed {
		t.Error("tracked client not limited while the limiter is full")
	}

	// Once buckets refill, a sweep frees room.
	c.advance(time.Hour)

	if d := l.Allow("tight", addr(t, "192.0.2.5")); !d.Allowed || d.Overflow {
		t.Errorf("after refill and sweep = %+v, want a tracked bucket", d)
	}

	l.mu.Lock()
	n := len(l.buckets)
	l.mu.Unlock()

	if n != 1 {
		t.Errorf("buckets after sweep = %d, want 1", n)
	}
}

func TestSweepKeepsPartlyUsedBuckets(t *testing.T) {
	t.Parallel()

	c := newClock()
	slow := map[string]Rule{"slow": {Burst: 3, Every: time.Minute}}
	l := newLimiter(slow, c.now, 100)

	for range 3 {
		l.Allow("slow", addr(t, "192.0.2.1"))
	}

	// One minute refills one token of three, so a sweep must keep the
	// bucket: dropping it would hand the client a fresh burst.
	c.advance(sweepInterval)
	l.Allow("slow", addr(t, "192.0.2.2"))

	l.Allow("slow", addr(t, "192.0.2.1"))

	if d := l.Allow("slow", addr(t, "192.0.2.1")); d.Allowed {
		t.Error("sweep dropped a partly used bucket, resetting the client's burst")
	}
}
