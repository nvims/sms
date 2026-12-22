-- name: InsertMessage :exec
INSERT INTO platform.outbox (id, source, event_type, payload, correlation_id, occurred_at)
VALUES (sqlc.arg(id), sqlc.arg(source), sqlc.arg(event_type), sqlc.arg(payload),
        sqlc.arg(correlation_id), sqlc.arg(occurred_at));

-- name: ClaimDue :many
-- Locks a batch of due messages. SKIP LOCKED lets several relays (one per
-- replica) work at once without delivering the same message twice.
SELECT id, source, event_type, payload, correlation_id, occurred_at, attempts
FROM platform.outbox
WHERE failed_at IS NULL AND next_attempt_at <= now()
ORDER BY next_attempt_at, id
LIMIT sqlc.arg(batch_size)
FOR UPDATE SKIP LOCKED;

-- name: DeleteMessage :exec
DELETE FROM platform.outbox WHERE id = sqlc.arg(id);

-- name: RecordFailure :exec
UPDATE platform.outbox
SET attempts        = attempts + 1,
    last_error      = sqlc.arg(last_error),
    next_attempt_at = now() + make_interval(secs => sqlc.arg(retry_after_seconds)::double precision),
    failed_at       = CASE WHEN attempts + 1 >= sqlc.arg(max_attempts)::integer THEN now() END
WHERE id = sqlc.arg(id);
