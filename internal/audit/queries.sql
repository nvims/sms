-- name: InsertEvent :execrows
-- ON CONFLICT makes redelivery from the outbox harmless (at-least-once).
INSERT INTO audit.events (
    id, occurred_at, event_type, outcome, actor_id, record_type, record_id,
    operation, permission, reason, fields, source, correlation_id
) VALUES (
    sqlc.arg(id), sqlc.arg(occurred_at), sqlc.arg(event_type), sqlc.arg(outcome),
    sqlc.arg(actor_id), sqlc.arg(record_type), sqlc.arg(record_id),
    sqlc.arg(operation), sqlc.arg(permission), sqlc.arg(reason), sqlc.arg(fields),
    sqlc.arg(source), sqlc.arg(correlation_id)
)
ON CONFLICT (id) DO NOTHING;
