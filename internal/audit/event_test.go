package audit_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/platform/logging"
)

func validEvent() audit.Event {
	return audit.Event{
		Type:       audit.RecordChanged,
		Outcome:    audit.Success,
		ActorID:    uuid.MustParse("0193f1a2-0000-7000-8000-000000000001"),
		RecordType: "student",
		RecordID:   uuid.MustParse("0193f1a2-0000-7000-8000-000000000002"),
		Operation:  "UpdateStudent",
		Permission: "students:write",
		Fields:     []string{"usi", "date_of_birth"},
		Source:     "students",
	}
}

func TestValidateAcceptsAWellFormedEvent(t *testing.T) {
	t.Parallel()

	if err := validEvent().Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
}

// The formats are what keep personal details out of the audit trail: a value
// smuggled into a field name, reason or operation is rejected.
func TestValidateRejects(t *testing.T) {
	t.Parallel()

	tests := map[string]func(*audit.Event){
		"unknown type":              func(e *audit.Event) { e.Type = "student.renamed" },
		"unknown outcome":           func(e *audit.Event) { e.Outcome = "maybe" },
		"missing source":            func(e *audit.Event) { e.Source = "" },
		"field value not name":      func(e *audit.Event) { e.Fields = []string{"jane.citizen@example.com"} },
		"field with spaces":         func(e *audit.Event) { e.Fields = []string{"first name"} },
		"free-text reason":          func(e *audit.Event) { e.Reason = "Jane Citizen asked for this" },
		"record type without id":    func(e *audit.Event) { e.RecordID = uuid.Nil },
		"record id without type":    func(e *audit.Event) { e.RecordType = "" },
		"operation with spaces":     func(e *audit.Event) { e.Operation = "update student" },
		"malformed permission":      func(e *audit.Event) { e.Permission = "Students Read" },
		"malformed correlation id":  func(e *audit.Event) { e.CorrelationID = "has space" },
		"overlong reason":           func(e *audit.Event) { e.Reason = strings.Repeat("a", 64) },
		"upper-case record type":    func(e *audit.Event) { e.RecordType = "Student" },
		"injection in source":       func(e *audit.Event) { e.Source = "students\n{" },
		"empty field name in slice": func(e *audit.Event) { e.Fields = []string{""} },
	}

	for name, mutate := range tests {
		e := validEvent()
		mutate(&e)

		if err := e.Validate(); err == nil {
			t.Errorf("%s: Validate() = nil, want error", name)
		}
	}
}

func TestOutboxMessageCompletesAndEncodes(t *testing.T) {
	t.Parallel()

	ctx := logging.WithRequestID(context.Background(), "req-42")

	m, err := audit.OutboxMessage(ctx, validEvent())
	if err != nil {
		t.Fatalf("OutboxMessage() = %v", err)
	}

	if m.Type != audit.OutboxType || m.Source != "students" {
		t.Errorf("message = %+v", m)
	}

	var e audit.Event
	if err := json.Unmarshal(m.Payload, &e); err != nil {
		t.Fatal(err)
	}

	if e.ID == uuid.Nil || e.OccurredAt.IsZero() || e.OccurredAt.Location().String() != "UTC" || e.CorrelationID != "req-42" {
		t.Errorf("event not completed: %+v", e)
	}

	if _, err := audit.OutboxMessage(ctx, audit.Event{Type: "nope"}); err == nil {
		t.Error("OutboxMessage(invalid) = nil error")
	}
}
