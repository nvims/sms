package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nvims/sms/api"
	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/identity"
	"github.com/nvims/sms/internal/platform/config"
	"github.com/nvims/sms/internal/platform/ratelimit"
	"github.com/nvims/sms/internal/platform/web"
)

func TestRunUsage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		args []string
		want int
	}{
		{nil, 2},
		{[]string{"bogus"}, 2},
		{[]string{"serve", "extra"}, 2},
		{[]string{"roles", "grant", "only-issuer"}, 2},
		{[]string{"roles", "promote", "i", "s", "administrator"}, 2},
		{[]string{"breakglass"}, 2},
		{[]string{"breakglass", "enroll"}, 2}, // Australian spelling: enrol
		{[]string{"breakglass", "enrol", "extra"}, 2},
		{[]string{"help"}, 0},
	}

	for _, tt := range tests {
		var out, errOut bytes.Buffer
		if got := run(t.Context(), tt.args, func(string) string { return "" }, &out, &errOut); got != tt.want {
			t.Errorf("run(%q) = %d, want %d", tt.args, got, tt.want)
		}

		if !strings.Contains(out.String()+errOut.String(), "usage: sms") {
			t.Errorf("run(%q) printed no usage", tt.args)
		}
	}
}

func TestRunFailsClearlyWithoutConfig(t *testing.T) {
	t.Parallel()

	for _, cmd := range []string{"serve", "migrate"} {
		var out, errOut bytes.Buffer
		if got := run(t.Context(), []string{cmd}, func(string) string { return "" }, &out, &errOut); got != 1 {
			t.Errorf("run(%s) = %d, want 1", cmd, got)
		}

		if !strings.Contains(errOut.String(), config.EnvDatabaseURL+" is required") {
			t.Errorf("run(%s) stderr = %q, want it to name %s", cmd, errOut.String(), config.EnvDatabaseURL)
		}
	}
}

type fakeDB struct{}

func (fakeDB) Ping(context.Context) error { return nil }

type fakeAuditor struct{}

func (fakeAuditor) Record(context.Context, audit.Event) error { return nil }

func TestHandlerServesContractRoutesOnly(t *testing.T) {
	t.Parallel()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	// No pool: these requests carry no session cookie, so nothing touches it.
	h, err := newHandler(fakeDB{}, identity.New(nil, fakeAuditor{}, log, identity.Options{}), newCatalogue(nil, fakeAuditor{}, log, testRenderer(false)), testRenderer(false), fakeAuditor{}, newLimits(nil), log)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(h)
	defer srv.Close()

	tests := []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/healthz", http.StatusOK},
		{http.MethodGet, "/readyz", http.StatusOK},
		{http.MethodGet, "/nope", http.StatusNotFound},
		{http.MethodPost, "/healthz", http.StatusMethodNotAllowed},
	}

	for _, tt := range tests {
		req, _ := http.NewRequestWithContext(t.Context(), tt.method, srv.URL+tt.path, nil)

		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}

		var body struct{ Status string }
		if tt.want == http.StatusOK {
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.Status != "ok" {
				t.Errorf("%s %s: body status %q, err %v", tt.method, tt.path, body.Status, err)
			}
		}

		_ = resp.Body.Close()

		if resp.StatusCode != tt.want {
			t.Errorf("%s %s = %d, want %d", tt.method, tt.path, resp.StatusCode, tt.want)
		}

		if resp.Header.Get("X-Request-ID") == "" {
			t.Errorf("%s %s: no X-Request-ID header", tt.method, tt.path)
		}
	}
}

// testLimits has the production classes with limits no test reaches, for
// integration tests that make many requests from one address.
func testLimits() limits {
	rules := map[string]ratelimit.Rule{}
	for class := range rateLimitRules {
		rules[class] = ratelimit.Rule{Burst: 1 << 20, Every: time.Millisecond}
	}

	return limits{limiter: ratelimit.New(rules)}
}

// testRenderer is the page layout as runServe builds it, with or without
// sign-in configured.
func testRenderer(signIn bool) *web.Renderer {
	cfg := config.Config{}
	if signIn {
		cfg.OIDC = &config.OIDC{}
	}

	return newRenderer(cfg)
}

// TestHandlerRateLimits checks the limiter is wired in front of the sign-in
// and break-glass routes with the production rules, and not in front of the
// health probes.
func TestHandlerRateLimits(t *testing.T) {
	t.Parallel()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	// Neither sign-in nor break-glass is configured, so these routes answer
	// 503 without a database; the limit applies before the handler runs.
	h, err := newHandler(fakeDB{}, identity.New(nil, fakeAuditor{}, log, identity.Options{}), newCatalogue(nil, fakeAuditor{}, log, testRenderer(false)), testRenderer(false), fakeAuditor{}, newLimits(nil), log)
	if err != nil {
		t.Fatal(err)
	}

	do := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
		r.RemoteAddr = "192.0.2.10:4000"
		h.ServeHTTP(w, r)

		return w
	}

	for _, tt := range []struct{ method, path, class string }{
		{http.MethodGet, "/auth/login", "sign-in"},
		{http.MethodPost, "/break-glass/login/options", "break-glass"},
	} {
		burst := rateLimitRules[tt.class].Burst
		for i := range burst {
			if w := do(tt.method, tt.path); w.Code == http.StatusTooManyRequests {
				t.Fatalf("%s: request %d of a burst of %d refused", tt.path, i+1, burst)
			}
		}

		w := do(tt.method, tt.path)
		if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
			t.Errorf("%s past the burst: status %d, Retry-After %q; want 429 with Retry-After",
				tt.path, w.Code, w.Header().Get("Retry-After"))
		}
	}

	for range 100 {
		if w := do(http.MethodGet, "/healthz"); w.Code != http.StatusOK {
			t.Fatalf("/healthz status %d: health probes must not be limited", w.Code)
		}
	}
}

func TestHandlerRefusesClassWithoutRule(t *testing.T) {
	t.Parallel()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	lim := limits{limiter: ratelimit.New(nil)}

	_, err := newHandler(fakeDB{}, identity.New(nil, fakeAuditor{}, log, identity.Options{}), newCatalogue(nil, fakeAuditor{}, log, testRenderer(false)), testRenderer(false), fakeAuditor{}, lim, log)
	if err == nil || !strings.Contains(err.Error(), "has no rule") {
		t.Errorf("newHandler() error = %v, want a missing-rule error", err)
	}
}

func TestBehindProxy(t *testing.T) {
	t.Parallel()

	for url, want := range map[string]bool{
		"":                           false,
		"http://localhost:8080":      false,
		"http://127.0.0.1:8080":      false,
		"http://[::1]:8080":          false,
		"https://sms.example.edu.au": true,
	} {
		if got := behindProxy(url); got != want {
			t.Errorf("behindProxy(%q) = %t, want %t", url, got, want)
		}
	}
}

// TestEveryContractPermissionIsGranted fails if a route requires a
// permission that no role grants, which would make it unusable.
func TestEveryContractPermissionIsGranted(t *testing.T) {
	t.Parallel()

	perms, err := api.Permissions()
	if err != nil {
		t.Fatal(err)
	}

	granted := identity.GrantedPermissions()

	for op, perm := range perms {
		if perm == api.PermissionPublic || perm == api.PermissionSignedIn {
			continue
		}

		if !slices.Contains(granted, perm) {
			t.Errorf("%s requires %q, which no role grants", op, perm)
		}
	}

	for _, item := range siteNav {
		if item.Permission != api.PermissionPublic && item.Permission != api.PermissionSignedIn && !slices.Contains(granted, item.Permission) {
			t.Errorf("navigation link %s needs %q, which no role grants", item.Href, item.Permission)
		}
	}
}
