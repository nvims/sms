package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/identity"
	"github.com/nvims/sms/internal/platform/config"
	"github.com/nvims/sms/internal/platform/database"
	"github.com/nvims/sms/internal/platform/dbtest"
	"github.com/nvims/sms/internal/platform/logging"
)

func TestIntegrationMigrateAndReady(t *testing.T) {
	t.Parallel()

	dbURL := dbtest.EmptyURL(t)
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

	log := logging.New(&logs, slog.LevelInfo)

	auditor := audit.New(pool, log)

	h, err := newHandler(pool, identity.New(pool, auditor, log, identity.Options{}), newCatalogue(pool, auditor, log, testRenderer(false)), testRenderer(false), auditor, testLimits(), log)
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
