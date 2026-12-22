package audit_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/platform/dbtest"
	"github.com/nvims/sms/internal/platform/logging"
	"github.com/nvims/sms/internal/platform/outbox"
)

func countEvents(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) int {
	t.Helper()

	var n int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM audit.events WHERE id = $1", id).Scan(&n); err != nil {
		t.Fatal(err)
	}

	return n
}

func TestIntegrationRecordStoresAndLogs(t *testing.T) {
	t.Parallel()

	pool := dbtest.Migrated(t)

	var logs bytes.Buffer

	rec := audit.New(pool, logging.New(&logs, slog.LevelInfo))

	e := validEvent()
	e.ID = uuid.Must(uuid.NewV7())
	ctx := logging.WithRequestID(t.Context(), "req-7")

	if err := rec.Record(ctx, e); err != nil {
		t.Fatalf("Record() = %v", err)
	}

	var (
		eventType, outcome, source, correlation string
		fields                                  []string
		occurredAt                              time.Time
	)

	err := pool.QueryRow(t.Context(),
		"SELECT event_type, outcome, source, correlation_id, fields, occurred_at FROM audit.events WHERE id = $1", e.ID).
		Scan(&eventType, &outcome, &source, &correlation, &fields, &occurredAt)
	if err != nil {
		t.Fatal(err)
	}

	if eventType != "record.changed" || outcome != "success" || source != "students" || correlation != "req-7" ||
		strings.Join(fields, ",") != "usi,date_of_birth" {
		t.Errorf("stored row = %s %s %s %s %v", eventType, outcome, source, correlation, fields)
	}

	var line map[string]any
	if err := json.Unmarshal(logs.Bytes(), &line); err != nil {
		t.Fatalf("log is not one JSON line: %v\n%s", err, logs.String())
	}

	if line["event"] != "security" || line["audit_id"] != e.ID.String() || line["request_id"] != "req-7" ||
		line["event_type"] != "record.changed" {
		t.Errorf("log line = %v", line)
	}
}

func TestIntegrationAuditTrailIsAppendOnly(t *testing.T) {
	t.Parallel()

	pool := dbtest.Migrated(t)
	rec := audit.New(pool, slog.New(slog.DiscardHandler))

	e := validEvent()
	e.ID = uuid.Must(uuid.NewV7())

	if err := rec.Record(t.Context(), e); err != nil {
		t.Fatal(err)
	}

	for _, stmt := range []string{
		"UPDATE audit.events SET outcome = 'failure' WHERE id = $1",
		"DELETE FROM audit.events WHERE id = $1",
	} {
		_, err := pool.Exec(t.Context(), stmt, e.ID)

		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("%q: err = %v, want insufficient_privilege (42501)", stmt, err)
		}
	}

	if _, err := pool.Exec(t.Context(), "TRUNCATE audit.events"); err == nil {
		t.Error("TRUNCATE succeeded, want it refused")
	}

	if countEvents(t, pool, e.ID) != 1 {
		t.Error("event was changed or removed")
	}
}

// A change and its audit entry commit together or not at all, and the relay
// stores the entry once even if it is delivered twice.
func TestIntegrationAuditThroughOutbox(t *testing.T) {
	t.Parallel()

	pool := dbtest.Migrated(t)

	var logs bytes.Buffer

	log := logging.New(&logs, slog.LevelInfo)
	rec := audit.New(pool, log)
	relay := outbox.NewRelay(pool, log, outbox.Options{})
	relay.Subscribe(audit.OutboxType, rec.HandleOutbox)

	write := func(commit bool) (uuid.UUID, json.RawMessage) {
		e := validEvent()
		e.ID = uuid.Must(uuid.NewV7())

		ctx := logging.WithRequestID(t.Context(), "req-"+map[bool]string{true: "commit", false: "rollback"}[commit])

		m, err := audit.OutboxMessage(ctx, e)
		if err != nil {
			t.Fatal(err)
		}

		err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			// ...the module's own change would be made here, in tx...
			if _, err := outbox.Write(ctx, tx, m); err != nil {
				return err
			}

			if !commit {
				return errors.New("change failed")
			}

			return nil
		})
		if commit && err != nil {
			t.Fatal(err)
		}

		return e.ID, m.Payload
	}

	committed, payload := write(true)
	rolledBack, _ := write(false)

	if _, err := relay.ProcessBatch(t.Context()); err != nil {
		t.Fatal(err)
	}

	if countEvents(t, pool, committed) != 1 {
		t.Error("committed change: audit entry missing")
	}

	if countEvents(t, pool, rolledBack) != 0 {
		t.Error("rolled-back change: audit entry stored anyway")
	}

	if !strings.Contains(logs.String(), `"request_id":"req-commit"`) {
		t.Errorf("relayed event lost its correlation ID:\n%s", logs.String())
	}

	// Redelivery (e.g. after a crash before the outbox row was deleted).
	before := strings.Count(logs.String(), `"msg":"security event"`)

	if err := rec.HandleOutbox(t.Context(), outbox.Delivery{ID: uuid.New(), Payload: payload}); err != nil {
		t.Fatalf("redelivery: %v", err)
	}

	if countEvents(t, pool, committed) != 1 {
		t.Error("redelivery stored a duplicate")
	}

	if after := strings.Count(logs.String(), `"msg":"security event"`); after != before {
		t.Errorf("redelivery logged the event again (%d -> %d)", before, after)
	}
}
