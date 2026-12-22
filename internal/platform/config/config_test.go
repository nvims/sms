package config_test

import (
	"fmt"
	"log/slog"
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
