package outbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nvims/sms/internal/platform/logging"
	"github.com/nvims/sms/internal/platform/outbox/internal/outboxdb"
)

// Handler processes one delivery. Returning an error schedules a retry.
// Handlers must be idempotent: a delivery can repeat after a crash or when
// another handler for the same type fails.
type Handler func(ctx context.Context, d Delivery) error

// Options tune the relay. Zero values take the defaults.
type Options struct {
	// PollInterval is how long the relay waits when there is nothing due.
	PollInterval time.Duration
	// BatchSize is the most messages claimed at once.
	BatchSize int
	// MaxAttempts is how many failed deliveries mark a message failed.
	MaxAttempts int
	// HandlerTimeout bounds each handler call.
	HandlerTimeout time.Duration
	// Backoff gives the wait before retry n (n counts from 1).
	Backoff func(attempt int) time.Duration
}

const (
	defaultPollInterval   = time.Second
	defaultBatchSize      = 50
	defaultMaxAttempts    = 10
	defaultHandlerTimeout = 10 * time.Second
	maxBackoff            = 5 * time.Minute
	maxErrorLength        = 500
)

// DefaultBackoff doubles from one second, capped at five minutes.
func DefaultBackoff(attempt int) time.Duration {
	d := time.Second * time.Duration(math.Pow(2, float64(attempt-1)))
	if d <= 0 || d > maxBackoff {
		return maxBackoff
	}

	return d
}

// Relay delivers outbox messages to subscribed handlers.
type Relay struct {
	pool *pgxpool.Pool
	log  *slog.Logger
	opts Options

	mu       sync.RWMutex
	handlers map[string][]Handler
}

// NewRelay returns a relay reading the outbox through pool.
func NewRelay(pool *pgxpool.Pool, log *slog.Logger, opts Options) *Relay {
	if opts.PollInterval <= 0 {
		opts.PollInterval = defaultPollInterval
	}

	if opts.BatchSize <= 0 {
		opts.BatchSize = defaultBatchSize
	}

	if opts.MaxAttempts <= 0 {
		opts.MaxAttempts = defaultMaxAttempts
	}

	if opts.HandlerTimeout <= 0 {
		opts.HandlerTimeout = defaultHandlerTimeout
	}

	if opts.Backoff == nil {
		opts.Backoff = DefaultBackoff
	}

	return &Relay{pool: pool, log: log, opts: opts, handlers: map[string][]Handler{}}
}

// Subscribe registers h for messages of the given type. Register handlers
// before Run.
func (r *Relay) Subscribe(eventType string, h Handler) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.handlers[eventType] = append(r.handlers[eventType], h)
}

// Run delivers messages until ctx is cancelled. It finishes the batch in
// hand before returning.
func (r *Relay) Run(ctx context.Context) {
	r.log.InfoContext(ctx, "outbox relay started")
	defer r.log.InfoContext(ctx, "outbox relay stopped")

	for {
		n, err := r.ProcessBatch(context.WithoutCancel(ctx))
		if err != nil {
			r.log.WarnContext(ctx, "outbox relay: batch failed", slog.Any("error", err))
		}

		if err == nil && n == r.opts.BatchSize {
			if ctx.Err() != nil {
				return
			}

			continue // more may be due
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(r.opts.PollInterval):
		}
	}
}

// ProcessBatch claims the messages that are due, delivers each one, and
// deletes it or schedules a retry. It returns how many it claimed.
func (r *Relay) ProcessBatch(ctx context.Context) (int, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := outboxdb.New(tx)

	rows, err := q.ClaimDue(ctx, int32(r.opts.BatchSize)) //nolint:gosec // bounded by Options
	if err != nil {
		return 0, fmt.Errorf("claim: %w", err)
	}

	for _, row := range rows {
		if err := r.settle(ctx, q, row); err != nil {
			return 0, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit: %w", err)
	}

	return len(rows), nil
}

func (r *Relay) settle(ctx context.Context, q *outboxdb.Queries, row outboxdb.ClaimDueRow) error {
	d := Delivery{
		ID:            row.ID,
		Source:        row.Source,
		Type:          row.EventType,
		Payload:       row.Payload,
		CorrelationID: row.CorrelationID,
		OccurredAt:    row.OccurredAt,
		Attempt:       int(row.Attempts) + 1,
	}

	// Handlers log with the correlation ID of the request that caused the event.
	hctx := logging.WithRequestID(ctx, d.CorrelationID)

	deliverErr := r.deliver(hctx, d)
	if deliverErr == nil {
		if err := q.DeleteMessage(ctx, row.ID); err != nil {
			return fmt.Errorf("delete delivered message: %w", err)
		}

		return nil
	}

	failed := d.Attempt >= r.opts.MaxAttempts
	retry := r.opts.Backoff(d.Attempt)

	err := q.RecordFailure(ctx, outboxdb.RecordFailureParams{
		ID:                row.ID,
		LastError:         truncate(deliverErr.Error(), maxErrorLength),
		RetryAfterSeconds: retry.Seconds(),
		MaxAttempts:       int32(r.opts.MaxAttempts), //nolint:gosec // bounded by Options
	})
	if err != nil {
		return fmt.Errorf("record delivery failure: %w", err)
	}

	attrs := []any{
		slog.String("message_id", d.ID.String()),
		slog.String("type", d.Type),
		slog.Int("attempt", d.Attempt),
		slog.Any("error", deliverErr),
	}

	if failed {
		r.log.ErrorContext(hctx, "outbox message failed permanently; no more retries", attrs...)
	} else {
		r.log.WarnContext(hctx, "outbox delivery failed; will retry", append(attrs, slog.Duration("retry_in", retry))...)
	}

	return nil
}

// deliver calls every handler for the message's type. It reports an error if
// there is no handler or any handler fails; on retry all handlers run again.
func (r *Relay) deliver(ctx context.Context, d Delivery) error {
	r.mu.RLock()
	hs := r.handlers[d.Type]
	r.mu.RUnlock()

	if len(hs) == 0 {
		return fmt.Errorf("no handler subscribed to %q", d.Type)
	}

	var errs []error

	for _, h := range hs {
		if err := r.call(ctx, h, d); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

func (r *Relay) call(ctx context.Context, h Handler, d Delivery) (err error) {
	ctx, cancel := context.WithTimeout(ctx, r.opts.HandlerTimeout)
	defer cancel()

	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("handler panicked: %v", v)
		}
	}()

	return h(ctx, d)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}

	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}

	return s[:n]
}

// Compile-time check that the generated queries accept a transaction.
var _ outboxdb.DBTX = pgx.Tx(nil)
