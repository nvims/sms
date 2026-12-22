-- Transactional outbox and the audit trail (ADR 0003).

-- +goose Up

-- Platform infrastructure, not a module table: a module writes its events
-- here in the same transaction as the change that caused them, and the relay
-- in `sms serve` delivers them to subscribers at least once.
CREATE TABLE platform.outbox (
    id              uuid        PRIMARY KEY,
    source          text        NOT NULL CHECK (source ~ '^[a-z][a-z0-9_]{0,62}$'),
    event_type      text        NOT NULL CHECK (event_type ~ '^[a-z][a-z0-9_.]{0,126}$'),
    payload         jsonb       NOT NULL,
    correlation_id  text        NOT NULL DEFAULT '' CHECK (correlation_id ~ '^[A-Za-z0-9._-]{0,64}$'),
    occurred_at     timestamptz NOT NULL,
    attempts        integer     NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    last_error      text        NOT NULL DEFAULT '',
    -- Set when delivery attempts run out; the relay then leaves the row alone.
    failed_at       timestamptz
);

CREATE INDEX outbox_due_idx ON platform.outbox (next_attempt_at, id) WHERE failed_at IS NULL;

-- Security events. Identifiers and codes only: never names, contact details,
-- field values or other personal details.
CREATE TABLE audit.events (
    id             uuid        PRIMARY KEY,
    occurred_at    timestamptz NOT NULL,
    recorded_at    timestamptz NOT NULL DEFAULT now(),
    event_type     text        NOT NULL CHECK (event_type ~ '^[a-z][a-z0-9_.]{0,62}$'),
    outcome        text        NOT NULL CHECK (outcome IN ('success', 'failure', 'denied')),
    actor_id       uuid,
    record_type    text        NOT NULL DEFAULT '',
    record_id      uuid,
    operation      text        NOT NULL DEFAULT '',
    permission     text        NOT NULL DEFAULT '',
    reason         text        NOT NULL DEFAULT '',
    fields         text[]      NOT NULL DEFAULT '{}',
    source         text        NOT NULL,
    correlation_id text        NOT NULL DEFAULT ''
);

CREATE INDEX events_occurred_at_idx ON audit.events (occurred_at);
CREATE INDEX events_record_idx ON audit.events (record_type, record_id, occurred_at) WHERE record_id IS NOT NULL;
CREATE INDEX events_actor_idx ON audit.events (actor_id, occurred_at) WHERE actor_id IS NOT NULL;

-- The audit trail is append-only.
-- +goose StatementBegin
CREATE FUNCTION audit.reject_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit.events is append-only'
        USING ERRCODE = 'insufficient_privilege';
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER events_append_only
    BEFORE UPDATE OR DELETE ON audit.events
    FOR EACH ROW EXECUTE FUNCTION audit.reject_change();

CREATE TRIGGER events_no_truncate
    BEFORE TRUNCATE ON audit.events
    FOR EACH STATEMENT EXECUTE FUNCTION audit.reject_change();

-- +goose Down
DROP TABLE audit.events;
DROP FUNCTION audit.reject_change();
DROP TABLE platform.outbox;
