# NVIMS Student Management System

Open-source (MIT) Student Management System for Australian RTOs, built for the
VET Information Standard and reporting to NCVER's STARS through its APIs.
No AVETMISS. Self-hosted by RTOs. Early development: synthetic data only.

## Commands

- `make check` — format, lint, tests, vulnerability scan. Must pass before any task is done.
- `docker compose up -d db` — start PostgreSQL for local work.
- `go generate ./...` — regenerate code from the OpenAPI spec and SQL. Commit the output.

## Stack (pinned — do not change without a new decision record)

- Go 1.27.5 (`toolchain` line in go.mod); PostgreSQL 19 (pinned in compose.yaml)
- OpenAPI 3.2.1, contract first: edit `api/openapi.yaml`, then generate. Never hand-write handlers that bypass the spec.
- Server-rendered HTML; mobile-first responsive layout; light and dark mode via `prefers-color-scheme` plus a user toggle
- Containers: multi-stage builds, distroless static nonroot runtime images
- Docker Compose for local development and the RTO install
- GitHub Actions for CI; every action pinned to a full commit SHA

## Architecture rules

- Modular monolith. Modules live in `internal/<module>/` and own their own database schema.
- Modules talk only through each module's public Go interface. Never import another module's internals, never query another module's tables, never share a transaction across modules.
- Cross-module side effects go through events written to the outbox in the same transaction.
- A separate service only where a decision record justifies it. Current: the STARS connector (`cmd/stars-connector`).
- Integrations (STARS, Moodle, Canvas, training.gov.au) sit behind interfaces in their own packages. Core modules never depend on a specific external product.
- STARS records use UUIDs created with the record and never changed.

## Security rules

- Secure by design: deny by default, least privilege, validate all input at the boundary, parameterised SQL only (sqlc).
- RBAC: every HTTP route declares the permission it requires. A test fails if any route lacks one.
- Sign-in is SSO through OpenID Connect; MFA is enforced by the identity provider. The only local account is a break-glass administrator protected with passkeys or TOTP.
- Never write your own cryptography. Use Go's standard library. TLS keeps Go's default hybrid post-quantum key exchange; do not disable it. Record every new use of cryptography in `docs/crypto-inventory.md`.
- Event logging: log security events (sign-in, access denied, permission changes, record views and changes, STARS submissions) as structured JSON with UTC timestamps and a correlation ID. Never log passwords, tokens, keys or personal details.
- Never read `.env` files or anything under `~/.stars-ci`. Never put real student data anywhere — tests and seeds use synthetic data only.

## Working rules

- One task per branch. Open a pull request; never push to `main`.
- Write or update tests with every change.
- If a task conflicts with a rule here or a decision record in `docs/adr/`, stop and ask rather than working around it.
- When you make a significant design choice, propose a new decision record.
