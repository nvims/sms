package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nvims/sms/internal/audit/internal/auditdb"
	"github.com/nvims/sms/internal/platform/logging"
	"github.com/nvims/sms/internal/platform/outbox"
)

// OutboxType is the outbox message type for audit events. Subscribe
// Recorder.HandleOutbox to it.
const OutboxType = "audit.event"

// Recorder writes security events to the audit trail (audit.events) and to
// the log as structured JSON.
type Recorder struct {
	q   *auditdb.Queries
	log *slog.Logger
}

// New returns a Recorder using pool.
func New(pool *pgxpool.Pool, log *slog.Logger) *Recorder {
	return &Recorder{q: auditdb.New(pool), log: log}
}

// Record writes e straight away, in its own transaction. Use it for events
// that are not part of a change: sign-in, access denied, record viewed.
//
// For an event caused by a change, use OutboxMessage instead and write the
// message in the same transaction as the change, so the change cannot be
// committed without its audit entry.
//
// If the database write fails, the event is still logged, and the error is
// returned.
func (r *Recorder) Record(ctx context.Context, e Event) error {
	e, err := complete(ctx, e)
	if err != nil {
		return err
	}

	if _, err := r.insert(ctx, e); err != nil {
		r.logEvent(ctx, slog.LevelError, e, slog.Bool("persisted", false), slog.Any("error", err))

		return err
	}

	r.logEvent(ctx, slog.LevelInfo, e)

	return nil
}

// OutboxMessage turns e into an outbox message. Write it with outbox.Write
// inside the transaction that makes the change.
func OutboxMessage(ctx context.Context, e Event) (outbox.Message, error) {
	e, err := complete(ctx, e)
	if err != nil {
		return outbox.Message{}, err
	}

	payload, err := json.Marshal(e)
	if err != nil {
		return outbox.Message{}, fmt.Errorf("audit: encode event: %w", err)
	}

	return outbox.Message{Source: e.Source, Type: OutboxType, Payload: payload}, nil
}

// HandleOutbox stores an audit event delivered by the outbox relay. A
// repeated delivery is ignored, so each event is stored and logged once.
func (r *Recorder) HandleOutbox(ctx context.Context, d outbox.Delivery) error {
	var e Event
	if err := json.Unmarshal(d.Payload, &e); err != nil {
		return fmt.Errorf("audit: decode outbox message %s: %w", d.ID, err)
	}

	if err := e.Validate(); err != nil {
		return err
	}

	inserted, err := r.insert(ctx, e)
	if err != nil {
		return err
	}

	if inserted {
		r.logEvent(ctx, slog.LevelInfo, e)
	}

	return nil
}

// complete fills in the ID, time and correlation ID, then validates.
func complete(ctx context.Context, e Event) (Event, error) {
	if e.ID == uuid.Nil {
		id, err := uuid.NewV7()
		if err != nil {
			return Event{}, fmt.Errorf("audit: new event ID: %w", err)
		}

		e.ID = id
	}

	if e.OccurredAt.IsZero() {
		e.OccurredAt = time.Now()
	}

	e.OccurredAt = e.OccurredAt.UTC()

	if e.CorrelationID == "" {
		e.CorrelationID = logging.RequestID(ctx)
	}

	if err := e.Validate(); err != nil {
		return Event{}, err
	}

	return e, nil
}

func (r *Recorder) insert(ctx context.Context, e Event) (bool, error) {
	fields := e.Fields
	if fields == nil {
		fields = []string{}
	}

	n, err := r.q.InsertEvent(ctx, auditdb.InsertEventParams{
		ID:            e.ID,
		OccurredAt:    e.OccurredAt,
		EventType:     string(e.Type),
		Outcome:       string(e.Outcome),
		ActorID:       nullUUID(e.ActorID),
		RecordType:    e.RecordType,
		RecordID:      nullUUID(e.RecordID),
		Operation:     e.Operation,
		Permission:    e.Permission,
		Reason:        e.Reason,
		Fields:        fields,
		Source:        e.Source,
		CorrelationID: e.CorrelationID,
	})
	if err != nil {
		return false, fmt.Errorf("audit: store event: %w", err)
	}

	return n == 1, nil
}

// logEvent writes the event as one structured log line. The correlation ID
// goes in as request_id so it lines up with the request's other log lines.
func (r *Recorder) logEvent(ctx context.Context, level slog.Level, e Event, extra ...slog.Attr) {
	ctx = logging.WithRequestID(ctx, e.CorrelationID)

	attrs := []slog.Attr{
		slog.String("event", "security"),
		slog.String("audit_id", e.ID.String()),
		slog.String("event_type", string(e.Type)),
		slog.String("outcome", string(e.Outcome)),
		slog.String("source", e.Source),
		slog.Time("occurred_at", e.OccurredAt),
	}

	add := func(key, v string) {
		if v != "" {
			attrs = append(attrs, slog.String(key, v))
		}
	}

	if e.ActorID != uuid.Nil {
		add("actor_id", e.ActorID.String())
	}

	add("record_type", e.RecordType)

	if e.RecordID != uuid.Nil {
		add("record_id", e.RecordID.String())
	}

	add("operation", e.Operation)
	add("permission", e.Permission)
	add("reason", e.Reason)

	if len(e.Fields) > 0 {
		attrs = append(attrs, slog.Any("fields", e.Fields))
	}

	r.log.LogAttrs(ctx, level, "security event", append(attrs, extra...)...)
}

func nullUUID(id uuid.UUID) uuid.NullUUID {
	return uuid.NullUUID{UUID: id, Valid: id != uuid.Nil}
}
