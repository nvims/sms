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

-- name: DeleteUserSessions :execrows
DELETE FROM identity.sessions WHERE user_id = sqlc.arg(user_id);

-- Break-glass administrator (ADR 0006).

-- name: FindUser :one
SELECT id FROM identity.users WHERE issuer = sqlc.arg(issuer) AND subject = sqlc.arg(subject);

-- name: InsertPasskeyEnrolment :exec
INSERT INTO identity.passkey_enrolments (token_hash, id, user_id, expires_at)
VALUES (sqlc.arg(token_hash), sqlc.arg(id), sqlc.arg(user_id), sqlc.arg(expires_at));

-- name: DeleteExpiredPasskeyEnrolments :exec
DELETE FROM identity.passkey_enrolments WHERE expires_at <= now();

-- name: PeekPasskeyEnrolment :one
-- Checks a link without using it up: it is used up when the passkey is saved.
SELECT user_id FROM identity.passkey_enrolments
WHERE token_hash = sqlc.arg(token_hash) AND expires_at > now();

-- name: TakePasskeyEnrolment :one
-- Single use: the row is deleted as it is read.
DELETE FROM identity.passkey_enrolments
WHERE token_hash = sqlc.arg(token_hash) AND expires_at > now()
RETURNING id, user_id;

-- name: DeleteUserPasskeyEnrolments :execrows
DELETE FROM identity.passkey_enrolments WHERE user_id = sqlc.arg(user_id);

-- name: InsertPasskeyCeremony :exec
INSERT INTO identity.passkey_ceremonies (state_hash, kind, user_id, enrolment_hash, session_data, expires_at)
VALUES (sqlc.arg(state_hash), sqlc.arg(kind), sqlc.arg(user_id), sqlc.narg(enrolment_hash), sqlc.arg(session_data), sqlc.arg(expires_at));

-- name: DeleteExpiredPasskeyCeremonies :exec
DELETE FROM identity.passkey_ceremonies WHERE expires_at <= now();

-- name: TakePasskeyCeremony :one
-- Single use: the row is deleted as it is read.
DELETE FROM identity.passkey_ceremonies
WHERE state_hash = sqlc.arg(state_hash) AND kind = sqlc.arg(kind) AND expires_at > now()
RETURNING user_id, enrolment_hash, session_data;

-- name: DeleteUserPasskeyCeremonies :exec
DELETE FROM identity.passkey_ceremonies WHERE user_id = sqlc.arg(user_id);

-- name: ListPasskeys :many
SELECT id, credential_id, public_key, attestation_type, attestation_format, transports,
       aaguid, sign_count, clone_warning, attachment, flags
FROM identity.passkeys
WHERE rp_id = sqlc.arg(rp_id) AND user_id = sqlc.arg(user_id)
ORDER BY created_at, id;

-- name: InsertPasskey :exec
INSERT INTO identity.passkeys (
    id, user_id, rp_id, credential_id, public_key, attestation_type, attestation_format,
    transports, aaguid, sign_count, attachment, flags
) VALUES (
    sqlc.arg(id), sqlc.arg(user_id), sqlc.arg(rp_id), sqlc.arg(credential_id), sqlc.arg(public_key),
    sqlc.arg(attestation_type), sqlc.arg(attestation_format), sqlc.arg(transports), sqlc.arg(aaguid),
    sqlc.arg(sign_count), sqlc.arg(attachment), sqlc.arg(flags)
);

-- name: UpdatePasskeyAfterUse :exec
-- Written back after every sign-in, as WebAuthn requires.
UPDATE identity.passkeys
SET sign_count = sqlc.arg(sign_count),
    clone_warning = sqlc.arg(clone_warning),
    flags = sqlc.arg(flags),
    last_used_at = CASE WHEN sqlc.arg(used)::boolean THEN now() ELSE last_used_at END
WHERE rp_id = sqlc.arg(rp_id) AND credential_id = sqlc.arg(credential_id);

-- name: DeleteUserPasskeys :many
DELETE FROM identity.passkeys WHERE user_id = sqlc.arg(user_id) RETURNING id;

-- name: CountPasskeys :one
SELECT count(*) FROM identity.passkeys WHERE rp_id = sqlc.arg(rp_id) AND user_id = sqlc.arg(user_id);
