-- name: InsertLoginAttempt :exec
INSERT INTO identity.login_attempts (state_hash, nonce, pkce_verifier, expires_at)
VALUES (sqlc.arg(state_hash), sqlc.arg(nonce), sqlc.arg(pkce_verifier), sqlc.arg(expires_at));

-- name: DeleteExpiredLoginAttempts :exec
DELETE FROM identity.login_attempts WHERE expires_at <= now();

-- name: TakeLoginAttempt :one
-- Single use: the row is deleted as it is read.
DELETE FROM identity.login_attempts
WHERE state_hash = sqlc.arg(state_hash) AND expires_at > now()
RETURNING nonce, pkce_verifier;

-- name: UpsertUserOnSignIn :one
INSERT INTO identity.users (id, issuer, subject, email, display_name, last_sign_in_at)
VALUES (sqlc.arg(id), sqlc.arg(issuer), sqlc.arg(subject), sqlc.arg(email), sqlc.arg(display_name), now())
ON CONFLICT (issuer, subject) DO UPDATE
SET email = EXCLUDED.email,
    display_name = EXCLUDED.display_name,
    last_sign_in_at = now()
RETURNING id;

-- name: EnsureUser :one
-- For granting a role before the person's first sign-in.
INSERT INTO identity.users (id, issuer, subject)
VALUES (sqlc.arg(id), sqlc.arg(issuer), sqlc.arg(subject))
ON CONFLICT (issuer, subject) DO UPDATE SET issuer = EXCLUDED.issuer
RETURNING id;

-- name: ListUsers :many
SELECT u.id, u.issuer, u.subject, u.email, u.display_name, u.last_sign_in_at,
       coalesce(array_agg(r.role ORDER BY r.role) FILTER (WHERE r.role IS NOT NULL), '{}')::text[] AS roles
FROM identity.users u
LEFT JOIN identity.role_assignments r ON r.user_id = u.id
GROUP BY u.id
ORDER BY u.created_at, u.id;

-- name: UserRoles :many
SELECT role FROM identity.role_assignments WHERE user_id = sqlc.arg(user_id) ORDER BY role;

-- name: GrantRole :execrows
INSERT INTO identity.role_assignments (user_id, role)
VALUES (sqlc.arg(user_id), sqlc.arg(role))
ON CONFLICT DO NOTHING;

-- name: RevokeRole :execrows
DELETE FROM identity.role_assignments WHERE user_id = sqlc.arg(user_id) AND role = sqlc.arg(role);

-- name: InsertSession :exec
INSERT INTO identity.sessions (token_hash, user_id, expires_at)
VALUES (sqlc.arg(token_hash), sqlc.arg(user_id), sqlc.arg(expires_at));

-- name: DeleteStaleSessions :exec
DELETE FROM identity.sessions
WHERE expires_at <= now()
   OR last_seen_at <= now() - make_interval(secs => sqlc.arg(idle_seconds)::double precision);

-- name: LookupSession :one
-- A session is valid until its absolute expiry and while it has been used
-- within the idle timeout.
SELECT s.user_id, u.email, u.display_name
FROM identity.sessions s
JOIN identity.users u ON u.id = s.user_id
WHERE s.token_hash = sqlc.arg(token_hash)
  AND s.expires_at > now()
  AND s.last_seen_at > now() - make_interval(secs => sqlc.arg(idle_seconds)::double precision);

-- name: TouchSession :exec
-- Writes at most once a minute per session.
UPDATE identity.sessions SET last_seen_at = now()
WHERE token_hash = sqlc.arg(token_hash) AND last_seen_at < now() - interval '1 minute';

-- name: DeleteSession :execrows
DELETE FROM identity.sessions WHERE token_hash = sqlc.arg(token_hash);
