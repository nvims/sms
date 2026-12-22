package audit

import (
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
)

// EventType says what happened. The set is closed: add a constant here (and
// to validTypes) rather than passing ad hoc strings.
type EventType string

// Security events required by CLAUDE.md.
const (
	SignIn            EventType = "auth.sign_in"
	SignOut           EventType = "auth.sign_out"
	AccessDenied      EventType = "access.denied"
	PermissionChanged EventType = "permission.changed"
	RecordViewed      EventType = "record.viewed"
	RecordCreated     EventType = "record.created"
	RecordChanged     EventType = "record.changed"
	RecordDeleted     EventType = "record.deleted"
	STARSSubmitted    EventType = "stars.submitted"
)

var validTypes = map[EventType]bool{
	SignIn: true, SignOut: true, AccessDenied: true, PermissionChanged: true,
	RecordViewed: true, RecordCreated: true, RecordChanged: true, RecordDeleted: true,
	STARSSubmitted: true,
}

// Outcome is how the action ended.
type Outcome string

// Outcomes.
const (
	Success Outcome = "success"
	Failure Outcome = "failure"
	Denied  Outcome = "denied"
)

// Event is one security event.
//
// It deliberately has no free-text fields: it holds identifiers and codes
// only, never names, email addresses, field values or other personal
// details. Validate enforces the formats that keep it that way.
type Event struct {
	// ID is set by the recorder when zero.
	ID uuid.UUID `json:"id"`
	// OccurredAt is set to now (UTC) when zero.
	OccurredAt time.Time `json:"occurred_at"`
	Type       EventType `json:"type"`
	Outcome    Outcome   `json:"outcome"`
	// ActorID is the user who acted; uuid.Nil for anonymous or the system.
	ActorID uuid.UUID `json:"actor_id"`
	// RecordType and RecordID identify the record viewed or changed,
	// e.g. "student" and its UUID.
	RecordType string    `json:"record_type,omitempty"`
	RecordID   uuid.UUID `json:"record_id"`
	// Operation is the API operation, e.g. "GetStudent".
	Operation string `json:"operation,omitempty"`
	// Permission is the permission required or changed, e.g. "students:read".
	Permission string `json:"permission,omitempty"`
	// Reason is a short code, e.g. "not_signed_in".
	Reason string `json:"reason,omitempty"`
	// Fields names the fields changed: names only, never values.
	Fields []string `json:"fields,omitempty"`
	// Source is the module reporting the event, e.g. "identity".
	Source string `json:"source"`
	// CorrelationID ties the event to a request. Set from the context when empty.
	CorrelationID string `json:"correlation_id,omitempty"`
}

var (
	validCode        = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	validOperation   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,62}$`)
	validPermission  = regexp.MustCompile(`^[a-z][a-z0-9_.:]{0,62}$`)
	validCorrelation = regexp.MustCompile(`^[A-Za-z0-9._-]{0,64}$`)
)

// Validate reports every problem with e.
func (e Event) Validate() error {
	var errs []error

	check := func(ok bool, format string, args ...any) {
		if !ok {
			errs = append(errs, fmt.Errorf(format, args...))
		}
	}

	check(validTypes[e.Type], "unknown event type %q", e.Type)
	check(e.Outcome == Success || e.Outcome == Failure || e.Outcome == Denied, "unknown outcome %q", e.Outcome)
	check(validCode.MatchString(e.Source), "source %q must be a lower_snake_case module name", e.Source)
	check(e.RecordType == "" || validCode.MatchString(e.RecordType), "record type %q must be lower_snake_case", e.RecordType)
	check((e.RecordType == "") == (e.RecordID == uuid.Nil), "record type and record ID go together")
	check(e.Operation == "" || validOperation.MatchString(e.Operation), "operation %q must be an operation name", e.Operation)
	check(e.Permission == "" || validPermission.MatchString(e.Permission), "permission %q must look like students:read", e.Permission)
	check(e.Reason == "" || validCode.MatchString(e.Reason), "reason %q must be a lower_snake_case code", e.Reason)
	check(validCorrelation.MatchString(e.CorrelationID), "correlation ID %q is malformed", e.CorrelationID)

	for _, f := range e.Fields {
		check(validCode.MatchString(f), "field %q must be a lower_snake_case field name", f)
	}

	if len(errs) > 0 {
		return fmt.Errorf("invalid audit event: %w", errors.Join(errs...))
	}

	return nil
}
