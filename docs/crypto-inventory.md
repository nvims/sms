# Cryptography inventory

Every use of cryptography in the system, as CLAUDE.md requires. We never write
our own cryptography: everything here comes from Go's standard library or a
well-maintained library built on it.

| Where | What | Library | Purpose | Notes |
| ----- | ---- | ------- | ------- | ----- |
| `internal/platform/httpserver` (`RequestID`) | Random 128-bit value, base32 text | `crypto/rand.Text` | Request (correlation) IDs | Not a secret and not used for authentication. It only needs to be unique. |
| `internal/platform/database` (connection to PostgreSQL) | TLS | `crypto/tls` via `github.com/jackc/pgx/v5` | Encrypt and authenticate the database connection | Controlled by `sslmode` in `SMS_DATABASE_URL`. Local development uses `sslmode=disable` over loopback only. Every other deployment must use `sslmode=verify-full`. Go's default TLS settings are kept, including hybrid post-quantum key exchange. |
| `internal/platform/outbox`, `internal/audit` | UUIDv7 (48-bit timestamp plus 74 random bits) | `github.com/google/uuid` (`NewV7`, which reads `crypto/rand`) | IDs for outbox messages and audit events | Not secrets. The randomness only has to make IDs unique, and the timestamp makes them sort by creation time. |
| PostgreSQL authentication | SCRAM-SHA-256 | `github.com/jackc/pgx/v5` | Database password authentication | Negotiated by the server. The PostgreSQL 19 image defaults to `scram-sha-256`. |
