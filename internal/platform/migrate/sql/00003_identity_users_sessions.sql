-- Sign-in with OpenID Connect: users, role assignments, sessions and
-- in-progress logins (ADR 0004, ADR 0005).

-- +goose Up

-- A user is identified by the identity provider's issuer plus its subject
-- (sub) claim, never by email address. Email and display name are kept only
-- to help administrators recognise people; never use them for authorisation.
CREATE TABLE identity.users (
    id              uuid        PRIMARY KEY,
    issuer          text        NOT NULL CHECK (issuer <> ''),
    subject         text        NOT NULL CHECK (subject <> ''),
    email           text        NOT NULL DEFAULT '',
    display_name    text        NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    last_sign_in_at timestamptz,
    UNIQUE (issuer, subject)
);

-- Roles are assigned inside the SMS. The permissions of each role are
-- defined in code (internal/identity/roles.go).
CREATE TABLE identity.role_assignments (
    user_id    uuid        NOT NULL REFERENCES identity.users (id) ON DELETE CASCADE,
    role       text        NOT NULL CHECK (role ~ '^[a-z][a-z0-9_]{0,62}$'),
    granted_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, role)
);

-- Server-side sessions. Only a SHA-256 hash of the cookie's random token is
-- stored, so a copy of this table cannot be used to sign in.
CREATE TABLE identity.sessions (
    token_hash   bytea       PRIMARY KEY CHECK (length(token_hash) = 32),
    user_id      uuid        NOT NULL REFERENCES identity.users (id) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    last_seen_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX sessions_user_idx ON identity.sessions (user_id);
CREATE INDEX sessions_expires_idx ON identity.sessions (expires_at);

-- Logins in progress: the OIDC nonce and PKCE verifier, keyed by a hash of
-- the state value. Single use, and they expire after a few minutes.
CREATE TABLE identity.login_attempts (
    state_hash    bytea       PRIMARY KEY CHECK (length(state_hash) = 32),
    nonce         text        NOT NULL,
    pkce_verifier text        NOT NULL,
    expires_at    timestamptz NOT NULL
);

-- +goose Down
DROP TABLE identity.login_attempts;
DROP TABLE identity.sessions;
DROP TABLE identity.role_assignments;
DROP TABLE identity.users;
