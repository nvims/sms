package config_test

import (
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/nvims/sms/internal/platform/config"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// testURL holds a synthetic password so tests can check it never leaks.
const testURL = "postgres://u:secret@localhost/db" //nolint:gosec // synthetic test value, not a credential

func TestLoadDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(env(map[string]string{config.EnvDatabaseURL: testURL}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.HTTPAddr != ":8080" {
		t.Errorf("HTTPAddr = %q, want :8080", cfg.HTTPAddr)
	}

	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v, want info", cfg.LogLevel)
	}
}

func TestLoadReportsEveryProblem(t *testing.T) {
	t.Parallel()

	_, err := config.Load(env(map[string]string{config.EnvLogLevel: "loud"}))
	if err == nil {
		t.Fatal("Load() error = nil, want error")
	}

	for _, want := range []string{config.EnvDatabaseURL, config.EnvLogLevel} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %s", err, want)
		}
	}
}

func TestConfigNeverPrintsDatabaseURL(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(env(map[string]string{config.EnvDatabaseURL: testURL}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	var logged strings.Builder

	slog.New(slog.NewJSONHandler(&logged, nil)).Info("config", "cfg", cfg)

	for _, s := range []string{fmt.Sprint(cfg), fmt.Sprintf("%+v", cfg), logged.String()} {
		if strings.Contains(s, "secret") {
			t.Errorf("output leaks the password: %s", s)
		}
	}
}

func oidcEnv(extra map[string]string) func(string) string {
	m := map[string]string{
		config.EnvDatabaseURL:      testURL,
		config.EnvPublicURL:        "https://sms.example.edu.au/",
		config.EnvOIDCIssuer:       "https://login.microsoftonline.com/0000/v2.0",
		config.EnvOIDCClientID:     "client-id",
		config.EnvOIDCClientSecret: "client-shhh",
	}
	for k, v := range extra {
		m[k] = v
	}

	return env(m)
}

func TestLoadOIDC(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(oidcEnv(nil))
	if err != nil {
		t.Fatalf("Load() = %v", err)
	}

	if cfg.OIDC == nil || cfg.OIDC.RedirectURL() != "https://sms.example.edu.au/auth/callback" {
		t.Fatalf("OIDC = %+v", cfg.OIDC)
	}

	var logged strings.Builder

	slog.New(slog.NewJSONHandler(&logged, nil)).Info("config", "cfg", cfg, "oidc", cfg.OIDC)

	for _, s := range []string{fmt.Sprintf("%+v", cfg), fmt.Sprintf("%+v", *cfg.OIDC), fmt.Sprint(cfg.OIDC), logged.String()} {
		if strings.Contains(s, "shhh") || strings.Contains(s, "secret@") {
			t.Errorf("output leaks a secret: %s", s)
		}
	}
}

func TestLoadWithoutOIDCDisablesSignIn(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(env(map[string]string{config.EnvDatabaseURL: testURL}))
	if err != nil || cfg.OIDC != nil {
		t.Fatalf("Load() = %+v, %v; want sign-in disabled", cfg.OIDC, err)
	}
}

func TestLoadPublicURLAloneIsNotSignIn(t *testing.T) {
	t.Parallel()

	// The break-glass administrator needs only the public URL.
	cfg, err := config.Load(env(map[string]string{
		config.EnvDatabaseURL: testURL, config.EnvPublicURL: "https://sms.example.edu.au/",
	}))
	if err != nil || cfg.OIDC != nil || cfg.PublicURL != "https://sms.example.edu.au" {
		t.Fatalf("Load() = PublicURL %q, OIDC %+v, %v", cfg.PublicURL, cfg.OIDC, err)
	}

	_, err = config.Load(env(map[string]string{config.EnvDatabaseURL: testURL, config.EnvPublicURL: "http://sms.example"}))
	if err == nil || !strings.Contains(err.Error(), "must use https") {
		t.Errorf("plain-http public URL: Load() error = %v", err)
	}

	// Sign-in still needs it.
	_, err = config.Load(oidcEnv(map[string]string{config.EnvPublicURL: ""}))
	if err == nil || !strings.Contains(err.Error(), config.EnvPublicURL+" is required") {
		t.Errorf("sign-in without public URL: Load() error = %v", err)
	}
}

func TestLoadOIDCRejects(t *testing.T) {
	t.Parallel()

	google := map[string]string{config.EnvOIDCIssuer: config.GoogleIssuer}

	tests := map[string]struct {
		env  map[string]string
		want string
	}{
		"partly configured":     {map[string]string{config.EnvOIDCClientSecret: ""}, config.EnvOIDCClientSecret + " is required"},
		"http public URL":       {map[string]string{config.EnvPublicURL: "http://sms.example.edu.au"}, "must use https"},
		"public URL path":       {map[string]string{config.EnvPublicURL: "https://x.example/sms"}, "must not have a path"},
		"http issuer":           {map[string]string{config.EnvOIDCIssuer: "http://idp.example"}, "must use https"},
		"google without domain": {google, config.EnvOIDCHostedDomain + " is required for Google"},
		"both domain and allow-any": {map[string]string{
			config.EnvOIDCIssuer: config.GoogleIssuer, config.EnvOIDCHostedDomain: "rto.edu.au",
			config.EnvOIDCAllowAnyGoogleAccount: "true",
		}, "not both"},
		"allow-any for non-Google": {map[string]string{config.EnvOIDCAllowAnyGoogleAccount: "true"}, "applies only to Google"},
		"allow-any not a bool":     {map[string]string{config.EnvOIDCIssuer: config.GoogleIssuer, config.EnvOIDCAllowAnyGoogleAccount: "yes please"}, "must be true or false"},
	}

	for name, tt := range tests {
		_, err := config.Load(oidcEnv(tt.env))
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: Load() error = %v, want it to contain %q", name, err, tt.want)
		}
	}
}

func TestLoadOIDCAccepts(t *testing.T) {
	t.Parallel()

	tests := map[string]map[string]string{
		"google workspace domain": {config.EnvOIDCIssuer: config.GoogleIssuer, config.EnvOIDCHostedDomain: "RTO.edu.au"},
		"google any account (dev)": {
			config.EnvOIDCIssuer: config.GoogleIssuer, config.EnvOIDCAllowAnyGoogleAccount: "true",
			config.EnvPublicURL: "http://localhost:8080",
		},
		"loopback issuer (tests)": {config.EnvOIDCIssuer: "http://127.0.0.1:5556", config.EnvPublicURL: "http://127.0.0.1:8080"},
	}

	for name, extra := range tests {
		cfg, err := config.Load(oidcEnv(extra))
		if err != nil {
			t.Errorf("%s: Load() = %v", name, err)

			continue
		}

		if name == "google workspace domain" && cfg.OIDC.HostedDomain != "rto.edu.au" {
			t.Errorf("hosted domain not normalised: %q", cfg.OIDC.HostedDomain)
		}
	}
}

func TestLoadTrustedProxies(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(env(map[string]string{config.EnvDatabaseURL: testURL}))
	if err != nil || cfg.TrustedProxies != nil {
		t.Fatalf("unset: TrustedProxies = %v, %v; want none", cfg.TrustedProxies, err)
	}

	cfg, err = config.Load(env(map[string]string{
		config.EnvDatabaseURL:    testURL,
		config.EnvTrustedProxies: " 172.18.0.1, 10.1.2.3/8 ,2001:db8::/32,::ffff:192.0.2.9",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	want := []netip.Prefix{
		netip.MustParsePrefix("172.18.0.1/32"),
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("192.0.2.9/32"),
	}
	if !slices.Equal(cfg.TrustedProxies, want) {
		t.Errorf("TrustedProxies = %v, want %v", cfg.TrustedProxies, want)
	}

	for _, bad := range []string{"proxy.example", "10.0.0.0/33", "172.18.0.1,", "fe80::1%eth0", "10.0.0.1:80"} {
		_, err := config.Load(env(map[string]string{config.EnvDatabaseURL: testURL, config.EnvTrustedProxies: bad}))
		if err == nil || !strings.Contains(err.Error(), config.EnvTrustedProxies) {
			t.Errorf("%q: Load() error = %v, want one naming %s", bad, err, config.EnvTrustedProxies)
		}
	}
}
