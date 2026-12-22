// Package config loads the service configuration from environment variables.
// Environment variables are the only source of configuration.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

// Environment variable names.
const (
	EnvDatabaseURL = "SMS_DATABASE_URL"
	EnvHTTPAddr    = "SMS_HTTP_ADDR"
	EnvLogLevel    = "SMS_LOG_LEVEL"
)

const defaultHTTPAddr = ":8080"

// Config is the validated service configuration.
type Config struct {
	// DatabaseURL is a PostgreSQL connection string. It contains a password:
	// never log it.
	DatabaseURL string
	HTTPAddr    string
	LogLevel    slog.Level
}

// String hides the database URL so a Config can never leak it into logs.
func (c Config) String() string {
	return fmt.Sprintf("Config{DatabaseURL:[redacted] HTTPAddr:%q LogLevel:%s}", c.HTTPAddr, c.LogLevel)
}

// LogValue implements slog.LogValuer so structured logging also redacts.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("http_addr", c.HTTPAddr),
		slog.String("log_level", c.LogLevel.String()),
	)
}

// Load reads the configuration using getenv (normally os.Getenv). It reports
// every missing or invalid variable at once, so a misconfigured deployment
// fails at startup with one clear message.
func Load(getenv func(string) string) (Config, error) {
	var (
		cfg  Config
		errs []error
	)

	cfg.DatabaseURL = strings.TrimSpace(getenv(EnvDatabaseURL))
	if cfg.DatabaseURL == "" {
		errs = append(errs, fmt.Errorf("%s is required (a PostgreSQL connection URL)", EnvDatabaseURL))
	}

	cfg.HTTPAddr = strings.TrimSpace(getenv(EnvHTTPAddr))
	if cfg.HTTPAddr == "" {
		cfg.HTTPAddr = defaultHTTPAddr
	}

	cfg.LogLevel = slog.LevelInfo
	if v := strings.TrimSpace(getenv(EnvLogLevel)); v != "" {
		if err := cfg.LogLevel.UnmarshalText([]byte(v)); err != nil {
			errs = append(errs, fmt.Errorf("%s must be one of debug, info, warn, error: got %q", EnvLogLevel, v))
		}
	}

	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %w", errors.Join(errs...))
	}

	return cfg, nil
}
