# Cryptography inventory

Every use of cryptography in the system, as CLAUDE.md requires. We never write
our own cryptography: everything here comes from Go's standard library or a
well-maintained library built on it.

| Where | What | Library | Purpose | Notes |
| ----- | ---- | ------- | ------- | ----- |
| `internal/platform/httpserver` (`RequestID`) | Random 128-bit value, base32 text | `crypto/rand.Text` | Request (correlation) IDs | Not a secret and not used for authentication. It only needs to be unique. |
| `internal/platform/database` (connection to PostgreSQL) | TLS | `crypto/tls` via `github.com/jackc/pgx/v5` | Encrypt and authenticate the database connection | Controlled by `sslmode` in `SMS_DATABASE_URL`. Local development uses `sslmode=disable` over loopback only. Every other deployment must use `sslmode=verify-full`. Go's default TLS settings are kept, including hybrid post-quantum key exchange. |
| `internal/platform/outbox`, `internal/audit` | UUIDv7 (48-bit timestamp plus 74 random bits) | `github.com/google/uuid` (`NewV7`, which reads `crypto/rand`) | IDs for outbox messages and audit events | Not secrets. The randomness only has to make IDs unique, and the timestamp makes them sort by creation time. |
| `internal/identity` (sessions) | Random 256-bit tokens; SHA-256 | `crypto/rand`, `crypto/sha256` | Session tokens in the `__Host-sms_session` cookie; only their SHA-256 hash is stored | Hashing stops a database copy being used to sign in. No key is involved. |
| `internal/identity` (sign-in) | Random 256-bit state and nonce; PKCE S256 | `crypto/rand`, `golang.org/x/oauth2` (`GenerateVerifier`, `S256ChallengeOption`) | OIDC login CSRF protection, replay protection and code-interception protection | State and nonce are compared in constant time (`crypto/subtle`). The state is stored hashed. |
| `internal/identity` (sign-in) | JWS signature verification (RS256, ES256 and others the provider advertises) | `github.com/coreos/go-oidc/v3` (uses `github.com/go-jose/go-jose/v4`) | Verifying ID tokens against the provider's published keys (JWKS) | The provider's keys are fetched over TLS from its discovery document. No keys are held by the SMS. |
| `internal/identity` → identity provider | TLS | `crypto/tls` (default `http.Client`) | Discovery, key fetches and the code exchange | The issuer must use https, except loopback in tests. Default TLS settings, including hybrid post-quantum key exchange. |
| `internal/platform/oidctest` (**tests only**) | ECDSA P-256 key generation; ES256 signing | `crypto/ecdsa`, `github.com/go-jose/go-jose/v4` | The fake identity provider signs synthetic ID tokens | Throwaway keys made per test run. Never used outside tests. |
| PostgreSQL authentication | SCRAM-SHA-256 | `github.com/jackc/pgx/v5` | Database password authentication | Negotiated by the server. The PostgreSQL 19 image defaults to `scram-sha-256`. |
