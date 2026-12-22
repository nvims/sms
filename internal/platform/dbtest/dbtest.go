// Package dbtest gives integration tests a throwaway PostgreSQL database.
//
// SMS_TEST_DATABASE_URL names a server where the user may create databases.
// Each test gets its own database, dropped when the test ends. Without that
// variable the test is skipped locally, but fails in CI (CI is set), so
// integration tests can never be skipped silently there.
package dbtest

import (
	"context"
	"crypto/rand"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nvims/sms/internal/platform/database"
	"github.com/nvims/sms/internal/platform/migrate"
)

// EnvURL names the server the integration tests may use.
const EnvURL = "SMS_TEST_DATABASE_URL"

// EmptyURL creates an empty database and returns its URL.
func EmptyURL(t testing.TB) string {
	t.Helper()

	adminURL := os.Getenv(EnvURL)
	if adminURL == "" {
		if os.Getenv("CI") != "" {
			t.Fatalf("%s must be set in CI", EnvURL)
		}

		t.Skipf("%s not set; start the compose db to run integration tests (see README)", EnvURL)
	}

	admin, err := pgx.Connect(t.Context(), adminURL)
	if err != nil {
		t.Fatalf("connect to %s: %v", EnvURL, err)
	}
	defer func() { _ = admin.Close(context.WithoutCancel(t.Context())) }()

	name := "sms_test_" + strings.ToLower(rand.Text())
	ident := pgx.Identifier{name}.Sanitize() //nolint:misspell // pgx API name

	if _, err := admin.Exec(t.Context(), "CREATE DATABASE "+ident); err != nil {
		t.Fatalf("create test database: %v", err)
	}

	t.Cleanup(func() {
		ctx := context.WithoutCancel(t.Context())

		c, err := pgx.Connect(ctx, adminURL)
		if err != nil {
			t.Errorf("drop test database: %v", err)

			return
		}
		defer func() { _ = c.Close(ctx) }()

		if _, err := c.Exec(ctx, "DROP DATABASE "+ident+" WITH (FORCE)"); err != nil {
			t.Errorf("drop test database: %v", err)
		}
	})

	u, err := url.Parse(adminURL)
	if err != nil {
		t.Fatalf("parse %s: %v", EnvURL, err)
	}

	u.Path = "/" + name

	return u.String()
}

// Migrated creates a database, applies every migration, and returns a pool
// that is closed when the test ends.
func Migrated(t testing.TB) *pgxpool.Pool {
	t.Helper()

	pool, err := database.Open(t.Context(), EmptyURL(t))
	if err != nil {
		t.Fatal(err)
	}

	// Registered after EmptyURL's cleanup, so it runs first: close, then drop.
	t.Cleanup(pool.Close)

	if err := migrate.Up(t.Context(), pool, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	return pool
}
