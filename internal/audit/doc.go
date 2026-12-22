// Package audit records security events: sign-in, access denied, permission
// changes, record views and changes, and STARS submissions.
//
// Each event goes to the append-only audit trail (audit.events) and to the
// log as structured JSON with a UTC timestamp and correlation ID. Events hold
// identifiers and codes only, never personal details.
//
// Two ways in:
//   - Recorder.Record writes at once, for events that are not part of a
//     change (sign-in, access denied, record viewed).
//   - OutboxMessage builds an outbox message that the changing module writes
//     in its own transaction, so a change cannot commit without its audit
//     entry. The relay delivers it to Recorder.HandleOutbox.
//
// Other modules may use only the exported API of this package. Its
// subpackages are internal to the module and must not be imported from
// outside it; depguard enforces this.
package audit
