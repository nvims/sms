package outbox_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nvims/sms/internal/platform/dbtest"
	"github.com/nvims/sms/internal/platform/logging"
	"github.com/nvims/sms/internal/platform/outbox"
)

func TestDefaultBackoff(t *testing.T) {
	t.Parallel()

	for attempt, want := range map[int]time.Duration{1: time.Second, 2: 2 * time.Second, 4: 8 * time.Second, 20: 5 * time.Minute, 200: 5 * time.Minute} {
		if got := outbox.DefaultBackoff(attempt); got != want {
			t.Errorf("DefaultBackoff(%d) = %v, want %v", attempt, got, want)
		}
	}
}

func write(t *testing.T, pool *pgxpool.Pool, ctx context.Context, m outbox.Message) uuid.UUID { //nolint:revive // test helper
	t.Helper()

	var id uuid.UUID

	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var err error

		id, err = outbox.Write(ctx, tx, m)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return id
}

func msg(typ string) outbox.Message {
	return outbox.Message{Source: "students", Type: typ, Payload: json.RawMessage(`{"n":1}`)}
}

func TestIntegrationWriteRejectsInvalidMessages(t *testing.T) {
	t.Parallel()

	pool := dbtest.Migrated(t)

	for name, m := range map[string]outbox.Message{
		"bad source":  {Source: "Students", Type: "a.b", Payload: json.RawMessage(`{}`)},
		"bad type":    {Source: "students", Type: "A B", Payload: json.RawMessage(`{}`)},
		"bad payload": {Source: "students", Type: "a.b", Payload: json.RawMessage(`{`)},
	} {
		err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
			_, err := outbox.Write(t.Context(), tx, m)

			return err
		})
		if err == nil {
			t.Errorf("%s: Write() = nil error", name)
		}
	}
}

type outboxRow struct {
	attempts    int
	lastError   string
	failed      bool
	nextAttempt time.Time
}

func row(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) (outboxRow, bool) {
	t.Helper()

	var r outboxRow

	err := pool.QueryRow(t.Context(),
		"SELECT attempts, last_error, failed_at IS NOT NULL, next_attempt_at FROM platform.outbox WHERE id = $1", id).
		Scan(&r.attempts, &r.lastError, &r.failed, &r.nextAttempt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false
	}

	if err != nil {
		t.Fatal(err)
	}

	return r, true
}

func TestIntegrationRelayDeliversAndDeletes(t *testing.T) {
	t.Parallel()

	pool := dbtest.Migrated(t)
	relay := outbox.NewRelay(pool, slog.New(slog.DiscardHandler), outbox.Options{})

	var got outbox.Delivery

	relay.Subscribe("students.enrolled", func(ctx context.Context, d outbox.Delivery) error {
		got = d
		if logging.RequestID(ctx) != "req-9" {
			return fmt.Errorf("handler context has request ID %q", logging.RequestID(ctx))
		}

		return nil
	})

	id := write(t, pool, logging.WithRequestID(t.Context(), "req-9"), msg("students.enrolled"))

	n, err := relay.ProcessBatch(t.Context())
	if err != nil || n != 1 {
		t.Fatalf("ProcessBatch() = %d, %v", n, err)
	}

	if got.ID != id || got.Source != "students" || got.Attempt != 1 || got.CorrelationID != "req-9" || string(got.Payload) != `{"n": 1}` {
		t.Errorf("delivery = %+v", got)
	}

	if _, ok := row(t, pool, id); ok {
		t.Error("delivered message still in the outbox")
	}
}

func TestIntegrationRelayRetriesThenGivesUp(t *testing.T) {
	t.Parallel()

	pool := dbtest.Migrated(t)

	var calls atomic.Int32

	relay := outbox.NewRelay(pool, slog.New(slog.DiscardHandler), outbox.Options{
		MaxAttempts: 3,
		Backoff:     func(int) time.Duration { return 0 }, // due again at once
	})
	relay.Subscribe("students.enrolled", func(context.Context, outbox.Delivery) error {
		calls.Add(1)

		return errors.New("consumer unavailable")
	})

	id := write(t, pool, t.Context(), msg("students.enrolled"))

	for i := 1; i <= 3; i++ {
		if _, err := relay.ProcessBatch(t.Context()); err != nil {
			t.Fatal(err)
		}

		r, ok := row(t, pool, id)
		if !ok || r.attempts != i || r.lastError != "consumer unavailable" || r.failed != (i == 3) {
			t.Fatalf("after attempt %d: row = %+v, present %v", i, r, ok)
		}
	}

	// Failed for good: not delivered again.
	if n, _ := relay.ProcessBatch(t.Context()); n != 0 || calls.Load() != 3 {
		t.Errorf("after giving up: claimed %d, handler calls %d", n, calls.Load())
	}
}

func TestIntegrationRelayBacksOff(t *testing.T) {
	t.Parallel()

	pool := dbtest.Migrated(t)
	relay := outbox.NewRelay(pool, slog.New(slog.DiscardHandler), outbox.Options{})

	// No subscriber: a configuration error, retried like any failure.
	id := write(t, pool, t.Context(), msg("nobody.listens"))

	if _, err := relay.ProcessBatch(t.Context()); err != nil {
		t.Fatal(err)
	}

	r, _ := row(t, pool, id)
	if r.attempts != 1 || r.failed || time.Until(r.nextAttempt) <= 0 {
		t.Errorf("row = %+v, want one attempt and a retry scheduled in the future", r)
	}

	if n, _ := relay.ProcessBatch(t.Context()); n != 0 {
		t.Errorf("message delivered again before its retry time (claimed %d)", n)
	}
}

func TestIntegrationRelaysShareWorkWithoutDuplicates(t *testing.T) {
	t.Parallel()

	pool := dbtest.Migrated(t)

	const messages = 200

	for range messages {
		write(t, pool, t.Context(), msg("students.enrolled"))
	}

	var (
		mu   sync.Mutex
		seen = map[uuid.UUID]int{}
	)

	handler := func(_ context.Context, d outbox.Delivery) error {
		mu.Lock()
		defer mu.Unlock()

		seen[d.ID]++

		return nil
	}

	var wg sync.WaitGroup

	for range 2 { // two replicas
		relay := outbox.NewRelay(pool, slog.New(slog.DiscardHandler), outbox.Options{BatchSize: 7})
		relay.Subscribe("students.enrolled", handler)

		wg.Go(func() {
			for {
				n, err := relay.ProcessBatch(t.Context())
				if err != nil {
					t.Error(err)

					return
				}

				if n == 0 {
					return
				}
			}
		})
	}

	wg.Wait()

	if len(seen) != messages {
		t.Errorf("delivered %d distinct messages, want %d", len(seen), messages)
	}

	for id, n := range seen {
		if n != 1 {
			t.Errorf("message %s delivered %d times", id, n)
		}
	}
}

func TestIntegrationRunStopsOnCancel(t *testing.T) {
	t.Parallel()

	pool := dbtest.Migrated(t)
	relay := outbox.NewRelay(pool, slog.New(slog.DiscardHandler), outbox.Options{PollInterval: 10 * time.Millisecond})

	delivered := make(chan struct{})

	relay.Subscribe("students.enrolled", func(context.Context, outbox.Delivery) error {
		close(delivered)

		return nil
	})

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})

	go func() {
		defer close(done)
		relay.Run(ctx)
	}()

	write(t, pool, t.Context(), msg("students.enrolled"))

	select {
	case <-delivered:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not deliver the message")
	}

	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}
}
