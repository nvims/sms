# NVIMS Student Management System

Open-source (MIT) Student Management System for Australian registered
training organisations (RTOs). It is built for the VET Information Standard
and reports to NCVER's STARS through its APIs. RTOs host it themselves.

> **Early development.** Not ready for production. Use synthetic data only:
> never put real student data in a development or test database.

## Status

Built so far: the platform (configuration, logging, database, migrations,
HTTP server, health checks, container image), the transactional outbox and
append-only audit trail, sign-in with OpenID Connect (Google Workspace or
Microsoft Entra ID), server-side sessions and roles, a break-glass
administrator who signs in with a passkey, the shared page layout with a
home page, the catalogue of programs and subjects (entered by staff, and
checked against the VET Information Standard's business rules), and student
records with identity and contact details (every view audited).

Not built yet: student addresses and other student details, enrolments,
admin pages, training.gov.au lookup, STARS reporting, and the RTO install.

## Documentation

| Document | For |
| -------- | --- |
| This README | Running it locally, configuration and day-to-day development |
| [docs/architecture.md](docs/architecture.md) | How the system is put together: modules, database, API, outbox |
| [docs/DATABASE.md](docs/DATABASE.md) | The database: schemas, tables, constraints and migrations, with diagrams |
| [docs/security.md](docs/security.md) | Sign-in, sessions, roles, routes and permissions, audit events |
| [docs/operations.md](docs/operations.md) | Deploying and running it: TLS, upgrades, backups, break-glass |
| [docs/crypto-inventory.md](docs/crypto-inventory.md) | Every use of cryptography |
| [docs/adr/](docs/adr/README.md) | Decision records: why things are the way they are |
| [CONTRIBUTING.md](CONTRIBUTING.md) | How to contribute |
| [SECURITY.md](SECURITY.md) | Reporting a vulnerability |
| [CLAUDE.md](CLAUDE.md) | The project's rules: stack, architecture, security, working rules |

## Run it locally

You need Go (the version in `go.mod` is fetched automatically), Docker with
Compose, and `make`.

1. **Create your local settings.** `.env` is gitignored and holds dev-only
   values:

   ```sh
   cp example.env .env
   ```

2. **Start PostgreSQL 19.** It listens on `127.0.0.1:5432` only:

   ```sh
   docker compose up -d --wait db
   ```

3. **Load the settings into your shell.** The `sms` binary reads only
   environment variables, never `.env` itself:

   ```sh
   set -a; . ./.env; set +a
   ```

4. **Apply the database migrations.** They never run automatically:

   ```sh
   go run ./cmd/sms migrate
   ```

5. **Run the server:**

   ```sh
   go run ./cmd/sms serve
   ```

6. **Check it:**

   ```sh
   curl -i http://127.0.0.1:8080/healthz   # 200 while the process is alive
   curl -i http://127.0.0.1:8080/readyz    # 200 when the database is reachable, else 503
   ```

Stop the server with Ctrl+C: it stops accepting connections and waits up to
20 seconds for requests in flight. Stop the database with
`docker compose down`; add `-v` to delete its data too.

### Run it in containers

The same binary runs in a production-style image: distroless, static, non-root,
about 30 MB. It runs in compose with a read-only filesystem and no Linux
capabilities. With `.env` in place (step 1):

```sh
docker compose build app                 # build the image (nvims-sms:dev)
docker compose up -d --wait db
docker compose run --rm app migrate      # migrations are always explicit
docker compose up -d --wait app          # waits until the container is healthy
curl -i http://127.0.0.1:8080/readyz
docker compose logs -f app               # JSON logs
docker compose down                      # stop; add -v to delete the data
```

The app container uses port 8080 too, so stop it before running
`go run ./cmd/sms serve`. Inside the container, `sms healthcheck` is the
health probe: the image has no shell or curl.

### Configuration

| Variable           | Required | Default | Meaning                                    |
| ------------------ | -------- | ------- | ------------------------------------------ |
| `SMS_DATABASE_URL` | yes      |         | PostgreSQL URL. Use `sslmode=verify-full` anywhere but loopback. |
| `SMS_HTTP_ADDR`    | no       | `:8080` | Address the HTTP server listens on.        |
| `SMS_LOG_LEVEL`    | no       | `info`  | `debug`, `info`, `warn` or `error`.        |
| `SMS_PUBLIC_URL`   | for sign-in and break-glass |  | The URL people use, e.g. `https://sms.rto.edu.au`. Must be a host name, not an IP address. |
| `SMS_OIDC_ISSUER`  | for sign-in |      | The identity provider: `https://accounts.google.com`, or `https://login.microsoftonline.com/<tenant-id>/v2.0` for Entra. |
| `SMS_OIDC_CLIENT_ID`, `SMS_OIDC_CLIENT_SECRET` | for sign-in | | The OAuth client registered with the provider. |
| `SMS_OIDC_HOSTED_DOMAIN` | for Google | | The RTO's Workspace domain; only its accounts may sign in. |
| `SMS_OIDC_ALLOW_ANY_GOOGLE_ACCOUNT` | no | `false` | Development only: accept any Google account instead of a domain. |
| `SMS_TRUSTED_PROXIES` | behind a reverse proxy | | Addresses or CIDR ranges of the reverse proxies, comma-separated, whose `X-Forwarded-For` is believed for rate limiting (ADR 0008). |

The service exits at startup with a message naming every missing or invalid
variable. Logs are JSON on standard output, with UTC timestamps and a
`request_id` on every request (also returned in the `X-Request-ID` header).

### Signing in

Sign-in is OpenID Connect against the RTO's identity provider (ADR 0004).
Without the `SMS_OIDC_*` settings the SMS runs with sign-in disabled.

To try it locally with Google:

1. In Google Cloud, create an OAuth client of type **Web application** with
   the authorised redirect URI `http://localhost:8080/auth/callback`.
2. In your `.env` (never committed), set `SMS_PUBLIC_URL=http://localhost:8080`,
   `SMS_OIDC_ISSUER=https://accounts.google.com`, the client ID and secret,
   and either your Workspace domain in `SMS_OIDC_HOSTED_DOMAIN` or, for an
   ordinary Google account, `SMS_OIDC_ALLOW_ANY_GOOGLE_ACCOUNT=true`.
3. Run the server as above, open `http://localhost:8080` (use `localhost`,
   not `127.0.0.1`, so the cookies match) and choose **Sign in**.
4. You land back on the home page, signed in but with no roles. Give
   yourself one, then reload the page to see it:

   ```sh
   go run ./cmd/sms users       # find your issuer and subject
   go run ./cmd/sms roles grant https://accounts.google.com <subject> administrator
   ```

   With containers, use `docker compose run --rm app users` and so on.

Sign out with the button in the header. Automated tests use
an in-process fake identity provider instead of Google, so they need no
accounts or network.

### Break-glass administrator

When the identity provider is down or misconfigured, the break-glass
administrator can still sign in, with a passkey (ADR 0006). It needs only
`SMS_PUBLIC_URL`. Set it up before you need it:

```sh
go run ./cmd/sms breakglass enrol      # or: docker compose run --rm app breakglass enrol
```

This prints a one-time link, valid for 15 minutes. Open it in a browser, on
the same host name as `SMS_PUBLIC_URL`, and create a passkey with a security
key or device that asks for a PIN or biometric. Run it again to add a second
passkey, and keep one somewhere safe. In an emergency, sign in at
`/break-glass`. The session lasts at most an hour, and every use is logged
and audited.

If a passkey is lost or stolen, `sms breakglass reset` removes every
break-glass passkey and ends its sessions; then enrol again. Changing the
host name in `SMS_PUBLIC_URL` also means enrolling again. Tests use a
software passkey (`internal/platform/passkeytest`), not real devices. The
production runbook is in [docs/operations.md](docs/operations.md#the-break-glass-administrator).

## Checks and tests

```sh
make check
```

runs the format check, image pin check, lint, tests and vulnerability scan.
It must pass before any change is done, and CI runs it on every pull request.

The integration tests need a database. With the compose database running and
`.env` loaded (step 3), `SMS_TEST_DATABASE_URL` is set and `make check` runs
them. Each run creates its own throwaway database and drops it afterwards.
Without that variable they are skipped locally; in CI they always run.

## Changing the API or the database

- **API:** edit `api/openapi.yaml` (contract first), then run
  `go generate ./...` and commit the output. Every operation must declare the
  permission it requires in `x-permission`; a test fails if one is missing.
- **Database:** add a SQL file to `internal/platform/migrate/sql/`, numbered
  after the last one (e.g. `00005_description.sql`), with `-- +goose Up` and
  `-- +goose Down` sections.
- **Queries:** write SQL in the owning package's `queries.sql`, list it in
  `sqlc.yaml`, then run `go generate ./...` (sqlc) and commit the output.
  Never build SQL strings.
- **Events between modules:** write an `outbox.Message` with `outbox.Write`
  inside the transaction that makes the change; subscribe a handler to its
  type in `cmd/sms`. Handlers must be idempotent (ADR 0003).
- **Security events:** use `audit.Recorder.Record` for events with no change
  (sign-in, access denied, record viewed). For changes, write
  `audit.OutboxMessage` in the same transaction. Identifiers and codes only:
  never personal details.
- **Roles and permissions:** define permissions and what each role grants in
  `internal/identity/roles.go`, then name the permission in the operation's
  `x-permission`. Update the tables in `docs/security.md`.
- **Cryptography:** any new use gets a row in `docs/crypto-inventory.md`.

## Commands

| Command | Does |
| ------- | ---- |
| `sms serve` | Run the HTTP server and the outbox relay |
| `sms migrate` | Apply pending database migrations, then exit |
| `sms healthcheck` | Exit 0 if the local server answers `/healthz` (the container probe) |
| `sms users` | List users and their roles |
| `sms roles grant <issuer> <subject> <role>` | Give a user a role (they need not have signed in yet) |
| `sms roles revoke <issuer> <subject> <role>` | Take a role away |
| `sms breakglass enrol` | Print a one-time link (15 minutes) to register a break-glass passkey |
| `sms breakglass reset` | Remove every break-glass passkey and end its sessions |

## Licence

MIT. See [LICENSE](LICENSE).
