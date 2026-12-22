package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/identity"
	"github.com/nvims/sms/internal/platform/config"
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
	h, err := newHandler(fakeDB{}, identity.New(nil, fakeAuditor{}, log, identity.Options{}), testRenderer(false), fakeAuditor{}, log)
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

// testRenderer is the page layout as runServe builds it, with or without
// sign-in configured.
func testRenderer(signIn bool) *web.Renderer {
	cfg := config.Config{}
	if signIn {
		cfg.OIDC = &config.OIDC{}
	}

	return newRenderer(cfg)
}
