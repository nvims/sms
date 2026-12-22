package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/nvims/sms/internal/platform/config"
	"github.com/nvims/sms/internal/platform/database"
	"github.com/nvims/sms/internal/platform/logging"
)

// envTestDatabaseURL names a PostgreSQL server the integration tests may use.
// The user needs permission to create databases: each run creates its own
// throwaway database and drops it afterwards.
const envTestDatabaseURL = "SMS_TEST_DATABASE_URL"

// testDatabase creates an empty database and returns its URL. Without
// SMS_TEST_DATABASE_URL the test is skipped locally, but fails in CI so the
// integration tests can never be skipped silently there.
func testDatabase(t *testing.T) string {
	t.Helper()

	adminURL := os.Getenv(envTestDatabaseURL)
	if adminURL == "" {
		if os.Getenv("CI") != "" {
			t.Fatalf("%s must be set in CI", envTestDatabaseURL)
		}

		t.Skipf("%s not set; start the compose db to run integration tests (see README)", envTestDatabaseURL)
	}

	admin, err := pgx.Connect(t.Context(), adminURL)
	if err != nil {
		t.Fatalf("connect to %s: %v", envTestDatabaseURL, err)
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
		t.Fatalf("parse %s: %v", envTestDatabaseURL, err)
	}

	u.Path = "/" + name

	return u.String()
}

func TestIntegrationMigrateAndReady(t *testing.T) {
	t.Parallel()

	dbURL := testDatabase(t)
	getenv := func(k string) string {
		if k == config.EnvDatabaseURL {
			return dbURL
		}

		return ""
	}

	// `sms migrate`, twice: the second run must find nothing to do.
	for i := range 2 {
		var out, errOut bytes.Buffer
		if code := run(t.Context(), []string{"migrate"}, getenv, &out, &errOut); code != 0 {
			t.Fatalf("sms migrate (run %d) = %d\nstdout: %s\nstderr: %s", i+1, code, out.String(), errOut.String())
		}
	}

	pool, err := database.Open(t.Context(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	rows, err := pool.Query(t.Context(), "SELECT schema_name FROM information_schema.schemata")
	if err != nil {
		t.Fatal(err)
	}

	schemas, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"platform", "identity", "audit", "students", "catalogue", "enrolments"} {
		if !slices.Contains(schemas, want) {
			t.Errorf("schema %q missing after migrate; have %v", want, schemas)
		}
	}

	var logs bytes.Buffer

	h, err := newHandler(pool, logging.New(&logs, slog.LevelInfo))
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(h)
	defer srv.Close()

	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/readyz", nil)

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	var body struct{ Status string }
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}

	if resp.StatusCode != http.StatusOK || body.Status != "ok" {
		t.Errorf("GET /readyz = %d %q, want 200 ok; logs:\n%s", resp.StatusCode, body.Status, logs.String())
	}
}
