// Package ratelimit limits how often one client may call an operation. It
// keeps a token bucket per client address and rate-limit class, in memory
// (ADR 0008). Operations name their class in the OpenAPI contract with
// x-rate-limit.
package ratelimit

import (
	"math"
	"net/netip"
	"sync"
	"time"
)

// Rule allows a burst of Burst requests, refilled at one request every Every.
type Rule struct {
	Burst int
	Every time.Duration
}

// DefaultMaxClients caps how many client buckets are kept. Past it, new
// clients are let through rather than refused (ADR 0008), and the limiter
// reports the overflow so it can be logged.
const DefaultMaxClients = 100_000

// sweepInterval is how often buckets that have refilled completely, and so
// carry no state worth keeping, are dropped.
const sweepInterval = time.Minute

// Decision is the result of Allow.
type Decision struct {
	// Allowed is false when the client has used up its burst.
	Allowed bool
	// RetryAfter is how long until the next request would be allowed. Zero
	// when Allowed.
	RetryAfter time.Duration
	// FirstRefusal is true for the first refusal after an allowed request,
	// so a burst of refusals is logged once, not once per request.
	FirstRefusal bool
	// Overflow is true when the request was let through only because the
	// limiter was holding its maximum number of buckets already. It is
	// reported once per sweep interval, so a flood is logged once a minute.
	Overflow bool
}

type key struct {
	class  string
	client netip.Prefix
}

type bucket struct {
	tokens  float64
	last    time.Time
	refused bool
}

// Limiter is safe for concurrent use.
type Limiter struct {
	rules      map[string]Rule
	now        func() time.Time
	maxClients int

	mu        sync.Mutex
	buckets   map[key]*bucket
	lastSweep time.Time
	// overflowed is set once an overflow has been reported, until the next
	// sweep.
	overflowed bool
}

// New returns a limiter for the given classes. A class with no rule is
// never limited, so callers must check their classes with Has.
func New(rules map[string]Rule) *Limiter {
	return newLimiter(rules, time.Now, DefaultMaxClients)
}

func newLimiter(rules map[string]Rule, now func() time.Time, maxClients int) *Limiter {
	return &Limiter{
		rules:      rules,
		now:        now,
		maxClients: maxClients,
		buckets:    map[key]*bucket{},
		lastSweep:  now(),
	}
}

// Has reports whether class has a rule.
func (l *Limiter) Has(class string) bool {
	_, ok := l.rules[class]

	return ok
}

// Allow takes one request from client's bucket for class. IPv6 clients are
// grouped by their /64 network, because one host commonly holds a whole /64
// and could otherwise rotate addresses to escape the limit.
func (l *Limiter) Allow(class string, client netip.Addr) Decision {
	rule, ok := l.rules[class]
	if !ok || rule.Burst <= 0 || rule.Every <= 0 {
		return Decision{Allowed: true}
	}

	k := key{class: class, client: clientPrefix(client)}

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	l.sweep(now)

	b, ok := l.buckets[k]
	if !ok {
		if len(l.buckets) >= l.maxClients {
			report := !l.overflowed
			l.overflowed = true

			return Decision{Allowed: true, Overflow: report}
		}

		b = &bucket{tokens: float64(rule.Burst), last: now}
		l.buckets[k] = b
	}

	b.tokens = refill(b, rule, now)
	b.last = now

	if b.tokens >= 1 {
		b.tokens--
		b.refused = false

		return Decision{Allowed: true}
	}

	first := !b.refused
	b.refused = true
	wait := time.Duration(math.Ceil((1 - b.tokens) * float64(rule.Every)))

	return Decision{RetryAfter: wait, FirstRefusal: first}
}

// sweep drops buckets that have refilled completely: forgetting them changes
// nothing, because a new bucket starts full. It runs at most once per
// sweepInterval, even when the limiter is full, so a flood of new clients
// cannot make every request walk the whole map.
func (l *Limiter) sweep(now time.Time) {
	if now.Sub(l.lastSweep) < sweepInterval {
		return
	}

	l.lastSweep = now
	l.overflowed = false

	for k, b := range l.buckets {
		if refill(b, l.rules[k.class], now) >= float64(l.rules[k.class].Burst) {
			delete(l.buckets, k)
		}
	}
}

func refill(b *bucket, rule Rule, now time.Time) float64 {
	elapsed := now.Sub(b.last)
	if elapsed <= 0 {
		return b.tokens
	}

	return math.Min(float64(rule.Burst), b.tokens+float64(elapsed)/float64(rule.Every))
}

func clientPrefix(a netip.Addr) netip.Prefix {
	a = a.Unmap()
	bits := 32

	if a.Is6() {
		bits = 64
	}

	p, err := a.Prefix(bits)
	if err != nil {
		// Only an invalid (zero) address gets here; it gets one shared bucket.
		return netip.Prefix{}
	}

	return p
}
