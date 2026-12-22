# 3. Transactional outbox and audit trail

- Status: Accepted (2026-12-22)
- Date proposed: 2026-12-22

## Context

CLAUDE.md requires:

- cross-module side effects to go through events written to an outbox in the
  same transaction as the change, with no transaction shared across modules;
- security events (sign-in, access denied, permission changes, record views
  and changes, STARS submissions) logged as structured JSON with UTC
  timestamps and a correlation ID, and never personal details;
- all SQL to be parameterised and go through sqlc.

## Decision

### Outbox

- **One table, `platform.outbox`.** A module writes a message with
  `outbox.Write(ctx, tx, msg)`, which takes the module's own `pgx.Tx`, so the
  message commits or rolls back with the change. The table belongs to
  platform infrastructure, not to a module, so modules still never touch each
  other's tables.
- **Relay inside `sms serve`.** It claims due messages with
  `FOR UPDATE SKIP LOCKED`, so several replicas can run without delivering a
  message twice under normal operation. It calls every handler subscribed to
  the message type, then deletes the message.
- **At-least-once delivery.** Handlers must be idempotent, for example by
  keying on the message ID. If any handler fails, the message is retried with
  exponential backoff (1s doubling, capped at 5 minutes). After 10 attempts
  it is marked failed and left in the table, with its last error, for an
  operator. Each handler call has a 10-second timeout.
- **Correlation.** The request ID at write time is stored with the message
  and put back into the handler's context, so logs from the consumer line up
  with the request that caused them.
- Message IDs are UUIDv7, which are time-ordered and index well.

### Audit trail

- **Table `audit.events`.** An append-only trigger rejects `UPDATE`,
  `DELETE` and `TRUNCATE`.
- **A closed event model.** Fixed event types (`auth.sign_in`,
  `access.denied`, `permission.changed`, `record.viewed`, `record.changed`,
  `stars.submitted`, …) and outcomes (`success`, `failure`, `denied`). Actor
  and record are UUIDs. Operation, permission, reason codes and changed field
  *names* are format-checked. There are no free-text fields, so names,
  contact details and field values cannot be stored. IP addresses are not
  recorded.
- **Two ways in:**
  - `audit.Recorder.Record` writes at once, in its own transaction. It is for
    events that are not part of a change: sign-in, access denied, record
    viewed.
  - `audit.OutboxMessage` builds an outbox message that the changing module
    writes in its own transaction. The relay delivers it to
    `Recorder.HandleOutbox`, which inserts with `ON CONFLICT DO NOTHING`. A
    change therefore cannot commit without its audit entry, and a redelivered
    message is stored once.
- **Also logged.** Every stored event is also written to the log as one JSON
  line (`"event":"security"`). If the database write fails, the event is
  still logged, at error level.
- **First use.** `identity.Authorize` records every refusal as
  `access.denied`.

### sqlc

- sqlc (pinned with the `go.mod` `tool` directive) generates the query code
  from `queries.sql` files, checked against the schema in the migrations.
- Generated code lives under each owner's `internal/` directory, so only that
  module can use it.
- `go generate ./...` runs it, and CI fails if the output is not committed.

## Alternatives considered

- **One outbox table per module schema.** Each module's transaction would
  touch only its own schema, which is purer. But sqlc cannot parameterise
  table names, so the queries would have to be copied for every module or
  built as strings. Rejected for now. This can be revisited if modules are
  ever split into separate databases.
- **Audit events sent only to the log.** That is simpler, but logs are easy
  to lose or rotate away, and they cannot guarantee that a change and its
  audit entry are recorded together.
- **Hash-chained audit records for tamper evidence.** Worth doing, but it
  needs key management and a crypto inventory entry. It is deferred to its
  own decision.
- **LISTEN/NOTIFY to wake the relay.** That gives lower latency than polling
  every second. It is deferred until latency matters.

## Consequences

- Every consumer of outbox messages must be idempotent.
- Failed messages need an operator: inspect
  `platform.outbox WHERE failed_at IS NOT NULL`, fix the cause, then reset
  `failed_at`, `attempts` and `next_attempt_at`. A runbook or admin screen
  will follow.
- The append-only trigger stops the application and accidental changes. It
  does not stop a database superuser. A separate, less-privileged database
  role for the application is a later decision.
- Audit retention and archiving are not yet decided.
