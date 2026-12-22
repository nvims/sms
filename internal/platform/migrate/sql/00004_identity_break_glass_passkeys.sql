-- Break-glass administrator: passkeys, one-time enrolment links and passkey
-- ceremonies in progress (ADR 0006).

-- +goose Up

-- Passkeys (WebAuthn credentials). Laid out as the go-webauthn storage
-- guidance recommends: one column per field, scoped by relying party ID.
-- Only the public key is stored; the private key never leaves the
-- authenticator.
CREATE TABLE identity.passkeys (
    id                 uuid        PRIMARY KEY,
    user_id            uuid        NOT NULL REFERENCES identity.users (id) ON DELETE CASCADE,
    rp_id              text        NOT NULL CHECK (rp_id <> ''),
    credential_id      bytea       NOT NULL CHECK (length(credential_id) BETWEEN 16 AND 1023),
    public_key         bytea       NOT NULL CHECK (length(public_key) > 0),
    attestation_type   text        NOT NULL DEFAULT '',
    attestation_format text        NOT NULL DEFAULT '',
    transports         text[]      NOT NULL DEFAULT '{}',
    aaguid             bytea       NOT NULL DEFAULT '\x'::bytea,
    sign_count         bigint      NOT NULL DEFAULT 0 CHECK (sign_count BETWEEN 0 AND 4294967295),
    clone_warning      boolean     NOT NULL DEFAULT false,
    attachment         text        NOT NULL DEFAULT '',
    -- The authenticator data flags byte (user present, user verified,
    -- backup eligible, backup state).
    flags              smallint    NOT NULL CHECK (flags BETWEEN 0 AND 255),
    created_at         timestamptz NOT NULL DEFAULT now(),
    last_used_at       timestamptz,
    UNIQUE (rp_id, credential_id)
);

CREATE INDEX passkeys_user_idx ON identity.passkeys (rp_id, user_id);

-- One-time enrolment links made by `sms breakglass enrol`. Only a SHA-256
-- hash of the link's token is stored. Single use; they expire.
CREATE TABLE identity.passkey_enrolments (
    token_hash bytea       PRIMARY KEY CHECK (length(token_hash) = 32),
    id         uuid        NOT NULL UNIQUE,
    user_id    uuid        NOT NULL REFERENCES identity.users (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);

-- Passkey registrations and sign-ins in progress: the WebAuthn session data
-- (challenge and expectations), keyed by a hash of a random value held in
-- the browser's cookie. Kept server-side so the browser cannot alter it.
CREATE TABLE identity.passkey_ceremonies (
    state_hash     bytea       PRIMARY KEY CHECK (length(state_hash) = 32),
    kind           text        NOT NULL CHECK (kind IN ('register', 'login')),
    user_id        uuid        NOT NULL REFERENCES identity.users (id) ON DELETE CASCADE,
    -- For a registration: the enrolment link it was started from.
    enrolment_hash bytea       CHECK (length(enrolment_hash) = 32),
    session_data   jsonb       NOT NULL,
    expires_at     timestamptz NOT NULL,
    CHECK ((kind = 'register') = (enrolment_hash IS NOT NULL))
);

-- +goose Down
DROP TABLE identity.passkey_ceremonies;
DROP TABLE identity.passkey_enrolments;
DROP TABLE identity.passkeys;
