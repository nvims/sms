// Package outbox implements the transactional outbox (ADR 0003).
//
// A module that needs another module to react to a change writes a Message
// with Write, in the same transaction as the change. Either both commit or
// neither does. The Relay, running in `sms serve`, then delivers each message
// to the handlers subscribed to its type, at least once: handlers must be
// idempotent, for example by keying on Delivery.ID.
package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/nvims/sms/internal/platform/logging"
	"github.com/nvims/sms/internal/platform/outbox/internal/outboxdb"
)

var (
	validSource = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	validType   = regexp.MustCompile(`^[a-z][a-z0-9_.]{0,126}$`)
)

// Message is an event to deliver to other modules.
type Message struct {
	// Source is the module that wrote the message, e.g. "students".
	Source string
	// Type selects the subscribers, e.g. "audit.event".
	Type string
	// Payload is the event body as JSON. It is stored in the database until
	// delivered: keep personal details out of it unless the receiving module
	// needs them, and then only what it needs.
	Payload json.RawMessage
}

// Delivery is a message handed to a subscriber.
type Delivery struct {
	ID            uuid.UUID
	Source        string
	Type          string
	Payload       json.RawMessage
	CorrelationID string
	OccurredAt    time.Time
	// Attempt counts from 1.
	Attempt int
}

// Write stores m in the outbox inside tx, the caller's transaction, and
// returns its ID. The request ID in ctx is kept as the correlation ID.
func Write(ctx context.Context, tx pgx.Tx, m Message) (uuid.UUID, error) {
	if err := m.validate(); err != nil {
		return uuid.Nil, err
	}

	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, fmt.Errorf("outbox: new message ID: %w", err)
	}

	err = outboxdb.New(tx).InsertMessage(ctx, outboxdb.InsertMessageParams{
		ID:            id,
		Source:        m.Source,
		EventType:     m.Type,
		Payload:       m.Payload,
		CorrelationID: logging.RequestID(ctx),
		OccurredAt:    time.Now().UTC(),
	})
	if err != nil {
		return uuid.Nil, fmt.Errorf("outbox: write %s message: %w", m.Type, err)
	}

	return id, nil
}

func (m Message) validate() error {
	var errs []error

	if !validSource.MatchString(m.Source) {
		errs = append(errs, fmt.Errorf("source %q must be a lower_snake_case module name", m.Source))
	}

	if !validType.MatchString(m.Type) {
		errs = append(errs, fmt.Errorf("type %q must be lower case, e.g. audit.event", m.Type))
	}

	if !json.Valid(m.Payload) {
		errs = append(errs, errors.New("payload must be valid JSON"))
	}

	if len(errs) > 0 {
		return fmt.Errorf("outbox: invalid message: %w", errors.Join(errs...))
	}

	return nil
}
