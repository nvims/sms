# 1. Database migrations: embedded SQL run by goose through `sms migrate`

- Status: Accepted (2026-12-22)
- Date proposed: 2026-12-22

## Context

The schema must change in a controlled way on every RTO's self-hosted install.
Migrations have to ship with the binary, be reviewable as plain SQL, never run
by surprise, and be safe if two operators start them at once.

## Decision

- Migrations are plain SQL files in `internal/platform/migrate/sql/`, named
  `NNNNN_description.sql`, embedded in the binary with `embed`.
- They run only through the explicit `sms migrate` command, never at startup.
  `sms serve` does not change the schema.
- [goose](https://github.com/pressly/goose) v3 applies them, through its
  `Provider` API with the global registry disabled. A PostgreSQL session
  advisory lock (`lock.NewPostgresSessionLocker`) stops overlapping runs.
- Applied versions are recorded in `public.schema_migrations`. It sits in
  `public` because it must exist before the first migration creates the
  module schemas.
- The first migration creates one schema per module: `platform`, `identity`,
  `audit`, `students`, `catalogue` and `enrolments`.

## Alternatives considered

- **A hand-written runner.** It is small, but locking, version bookkeeping and
  error handling are easy to get subtly wrong. Its bookkeeping queries would
  also be hand-written SQL outside sqlc.
- **golang-migrate.** Also mature. goose's `Provider` API works directly with
  an `embed.FS` and a `*sql.DB`, has built-in Postgres session locking, and
  needs fewer dependencies.
- **Running migrations at startup.** Rejected: several replicas would race,
  and an upgrade would change the schema without an operator choosing to.

## Consequences

- An upgrade is two steps: `sms migrate`, then restart `sms serve`.
- Migrations are written to be backward compatible with the running version
  where possible.
- One migration directory serves all modules for now. If modules need
  independent migration streams, that will need a new decision record.
