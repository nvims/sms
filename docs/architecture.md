# Architecture

How the SMS is put together. The rules behind it are in `CLAUDE.md`, and the
reasons for each choice are in the [decision records](adr/README.md).

## Overview

The SMS is a **modular monolith**: one Go binary, `sms`, and one PostgreSQL
database. Each business area is a module with its own schema, and modules
talk only through each other's public Go interface or through events. A
module can be split out into its own service later only if a decision record
justifies it. The one planned exception is the STARS connector
(`cmd/stars-connector`), which does not exist yet.

```
                 browser / API client
                          │ HTTPS (TLS ends at a reverse proxy)
                          ▼
┌──────────────────────── sms serve ────────────────────────┐
│  middleware: request ID → access log → recover →          │
│    cross-origin protection → 64 KiB body cap → session    │
│                          │                                │
│  generated router (api/openapi.yaml) → rate limit →       │
│    Authorize                                              │
│                          │                                │
│   ┌──────────┐  ┌──────────┐  ┌──────────┐  ┌──────────┐  │
│   │ identity │  │ students │  │catalogue │  │enrolments│  │
│   └────┬─────┘  └──────────┘  └──────────┘  └──────────┘  │
│        │ outbox.Write (same transaction)                  │
│        ▼                                                  │
│   outbox relay ──► audit.Recorder ──► audit.events + log  │
└──────────────────────────┬────────────────────────────────┘
                           ▼
                 PostgreSQL (one schema per module)
```

## Modules

| Package | Owns | State |
| ------- | ---- | ----- |
| `internal/identity` | Users, role assignments, sessions, sign-in (OIDC), the break-glass administrator and its passkeys | Built |
| `internal/audit` | The append-only audit trail of security events | Built |
| `internal/students` | Student records: identity and contact details as the VET Information Standard defines them, with its business rules; every view and list audited (ADR 0012) | Built (first slice) |
| `internal/catalogue` | Programs and subjects the RTO offers, as the VET Information Standard defines them, with its business rules, which subjects make up each program, and their offerings (ADR 0009, ADR 0010) | Built |
| `internal/enrolments` | Enrolments of students in programs and subjects | Placeholder |
| `internal/platform` | Shared infrastructure, with no business rules: config, logging, database, HTTP server, page layout, migrations, outbox, test helpers | Built |

Each module's public API is the package at `internal/<module>`. Anything
under `internal/<module>/internal/` (for example the sqlc-generated
`identitydb`) belongs to that module alone, and the depguard lint rule in
`.golangci.yaml` stops other modules importing it. `internal/platform` is the
exception: its subpackages are its public API, and it must not import
business modules.

## Database

- **One schema per module.** `identity`, `audit`, `students`, `catalogue`,
  `enrolments`, plus `platform` for the outbox. A module never queries
  another module's tables.
- **Migrations** are SQL files embedded in the binary
  (`internal/platform/migrate/sql/`), applied by goose only when you run
  `sms migrate`, never at startup (ADR 0001).
- **Queries** are plain SQL in each module's `queries.sql`, turned into typed
  Go by sqlc. There is no string-built SQL.

| Migration | Adds |
| --------- | ---- |
| `00001_create_module_schemas.sql` | The module schemas |
| `00002_outbox_and_audit_events.sql` | `platform.outbox` and the append-only `audit.events` |
| `00003_identity_users_sessions.sql` | Users, role assignments, sessions and OIDC login attempts |
| `00004_identity_break_glass_passkeys.sql` | Passkeys, enrolment links and passkey ceremonies |
| `00005_catalogue_training_products.sql` | Programs and subjects, and the subjects of each program |
| `00006_catalogue_offerings.sql` | One offering per program and subject (ADR 0010) |
| `00007_students.sql` | Students: identity and contact details, and the student identifier sequence (ADR 0012) |

[DATABASE.md](DATABASE.md) describes every schema and table, with diagrams.

## The HTTP API

The API is **contract first** (ADR 0002). `api/openapi.yaml` (OpenAPI 3.2.1)
is the source of truth, and oapi-codegen generates `api/api.gen.go`: the
router, request and response types, and a strict server interface that the
modules implement. Handlers cannot bypass the spec.

Every operation declares its permission in `x-permission`. `public` and
`signed_in` are the two reserved values; anything else must be a permission
a role grants. A test fails if any operation lacks one, and
`identity.Authorize` refuses an operation it does not recognise. The routes
and their permissions are listed in [security.md](security.md#routes).

## Pages

Pages are server-rendered HTML in one shared layout (ADR 0007).
`internal/platform/web` holds the layout (header, navigation, sign-in or
sign-out, footer with the theme toggle), the shared stylesheet and script at
`/assets/`, and the security headers every page carries. Each module keeps
its own page templates, embedded in its package. Each defines a `main`
template that the renderer places in the layout. The main navigation is one
list in `cmd/sms`, and each link is shown only to people who hold the
permission its route declares. The pages so far are the home page (`/`) and
the break-glass pages, all in `internal/identity/web/`. They work without
JavaScript, except the passkey pages, which need it for WebAuthn.

## Events between modules: the outbox

A module that changes data and needs something else to happen (an audit
entry, or later a change in another module) writes an `outbox.Message` with
`outbox.Write` **in the same transaction** as the change (ADR 0003). Either
both commit or neither does.

The relay in `sms serve` polls `platform.outbox` every second, in batches of
50, and calls the handlers subscribed to each message type. A handler that
fails is retried with backoff (1 s doubling, capped at 5 minutes), up to 10
attempts. After that the message is kept, marked as failed, for someone to
look at. Delivery is at least once, so handlers must be idempotent.

Today the only subscriber is the audit trail. Modules never share a
transaction, and never call each other to make a change on their behalf.

## Audit trail and logs

Security events go to `audit.events` and to the log at the same time, as
structured JSON with a UTC timestamp and the request's correlation ID
(ADR 0003). Events with no data change, such as a sign-in or a refusal, are
recorded directly with `audit.Recorder.Record`. Changes write an
`audit.OutboxMessage` in their own transaction, so a change cannot commit
without its audit entry. The event catalogue is in
[security.md](security.md#audit-events).

## Configuration and processes

The binary reads only environment variables (`internal/platform/config`). It
never reads `.env` itself. One binary does everything:

| Command | Does |
| ------- | ---- |
| `sms serve` | Runs the HTTP server and the outbox relay |
| `sms migrate` | Applies pending migrations, then exits |
| `sms healthcheck` | Container health probe: exits 0 if `/healthz` answers |
| `sms users` | Lists users and their roles |
| `sms roles grant\|revoke <issuer> <subject> <role>` | Changes a user's roles |
| `sms breakglass enrol\|reset` | Manages the break-glass administrator |

`sms serve` shuts down gracefully on SIGTERM or Ctrl+C: it stops accepting
connections and gives requests in flight up to 20 seconds to finish.

## Repository layout

```
api/                 OpenAPI contract, generator config, generated code, permission test
cmd/sms/             the binary: commands, wiring, integration tests
internal/<module>/   one module each: public API, queries.sql, internal/ generated code
internal/platform/   shared infrastructure
docs/                these documents; docs/adr/ holds the decision records
compose.yaml         local PostgreSQL and the app container
Dockerfile           multi-stage build onto distroless static nonroot
Makefile             make check
sqlc.yaml            sqlc configuration
example.env          development-only settings template, copied to .env
```
