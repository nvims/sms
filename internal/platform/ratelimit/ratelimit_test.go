package ratelimit_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/nvims/sms/api"
	"github.com/nvims/sms/internal/platform/ratelimit"
)

func TestClientAddr(t *testing.T) {
	t.Parallel()

	trusted := []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("2001:db8:ffff::/48"),
	}

	tests := []struct {
		name   string
		remote string
		xff    []string
		want   string
	}{
		{"direct client", "203.0.113.7:5000", nil, "203.0.113.7"},
		{"untrusted peer's header is ignored", "203.0.113.7:5000", []string{"198.51.100.1"}, "203.0.113.7"},
		{"trusted proxy", "10.0.0.2:5000", []string{"198.51.100.1"}, "198.51.100.1"},
		{"client-written entries left of the proxy's are ignored", "10.0.0.2:5000", []string{"1.1.1.1, 198.51.100.1"}, "198.51.100.1"},
		{"chain of trusted proxies", "10.0.0.2:5000", []string{"198.51.100.1, 10.9.9.9"}, "198.51.100.1"},
		{"several header copies", "10.0.0.2:5000", []string{"1.1.1.1", "198.51.100.1"}, "198.51.100.1"},
		{"no header from a trusted proxy", "10.0.0.2:5000", nil, "10.0.0.2"},
		{"malformed entry stops at the last trusted hop", "10.0.0.2:5000", []string{"198.51.100.1, garbage"}, "10.0.0.2"},
		{"all hops trusted", "10.0.0.2:5000", []string{"10.1.1.1"}, "10.1.1.1"},
		{"IPv6 proxy", "[2001:db8:ffff::1]:443", []string{"2001:db8:1::5"}, "2001:db8:1::5"},
		{"IPv4-mapped peer", "[::ffff:203.0.113.7]:5000", nil, "203.0.113.7"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			r.RemoteAddr = tt.remote

			for _, v := range tt.xff {
				r.Header.Add(ratelimit.HeaderForwardedFor, v)
			}

			if got := ratelimit.ClientAddr(r, trusted); got != netip.MustParseAddr(tt.want) {
				t.Errorf("ClientAddr() = %v, want %s", got, tt.want)
			}
		})
	}
}

func TestClientAddrTrustsNothingByDefault(t *testing.T) {
	t.Parallel()

	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.2:5000"
	r.Header.Set(ratelimit.HeaderForwardedFor, "198.51.100.1")

	if got := ratelimit.ClientAddr(r, nil); got != netip.MustParseAddr("10.0.0.2") {
		t.Errorf("ClientAddr() = %v, want the connecting address", got)
	}
}

func TestMiddleware(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer

	log := slog.New(slog.NewJSONHandler(&logs, nil))
	l := ratelimit.New(map[string]ratelimit.Rule{"tight": {Burst: 2, Every: 30 * time.Second}})
	classes := map[string]string{"Limited": "tight", "Open": api.RateLimitNone}
	mw := ratelimit.Middleware(classes, l, nil, log)

	calls := 0
	next := func(context.Context, http.ResponseWriter, *http.Request, any) (any, error) {
		calls++

		return nil, nil
	}

	call := func(op, remote string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil)
		r.RemoteAddr = remote
		_, _ = mw(next, op)(r.Context(), w, r, nil)

		return w
	}

	for range 2 {
		if w := call("Limited", "192.0.2.1:1"); w.Code != http.StatusOK {
			t.Fatalf("within burst: status %d", w.Code)
		}
	}

	w := call("Limited", "192.0.2.1:1")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("over burst: status %d, want 429", w.Code)
	}

	if got := w.Header().Get("Retry-After"); got != "30" {
		t.Errorf("Retry-After = %q, want 30", got)
	}

	call("Limited", "192.0.2.1:1")

	if calls != 2 {
		t.Errorf("handler called %d times, want 2: refused requests must not reach it", calls)
	}

	if n := strings.Count(logs.String(), "rate limit exceeded"); n != 1 {
		t.Errorf("logged %d refusals, want 1 per burst", n)
	}

	if strings.Contains(logs.String(), "192.0.2.1") {
		t.Error("the log holds the client address")
	}

	if w := call("Limited", "192.0.2.2:1"); w.Code != http.StatusOK {
		t.Errorf("another client: status %d", w.Code)
	}

	for range 10 {
		if w := call("Open", "192.0.2.1:1"); w.Code != http.StatusOK {
			t.Fatalf("x-rate-limit none: status %d", w.Code)
		}

		if w := call("Undeclared", "192.0.2.1:1"); w.Code != http.StatusOK {
			t.Fatalf("no class: status %d", w.Code)
		}
	}
}
