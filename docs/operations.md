# Operations

Running the SMS: deployment, settings, upgrades, users, the break-glass
administrator, logs and health. For a local development setup, see the
[README](../README.md).

> **Early development.** There is no supported RTO install yet, and the
> RTO install compose file has not been written. Use synthetic data only.
> This guide covers what exists today and will grow into the install guide.

## What you run

- **One binary.** `sms`, shipped as a container image (distroless, static,
  non-root, about 30 MB).
- **One database.** PostgreSQL 19.
- **A reverse proxy** that terminates TLS in front of `sms serve`.

The image's entry point is `/sms`, so container arguments are `sms`
commands. For example, `docker compose run --rm app migrate` runs
`sms migrate`.

## Settings

All settings are environment variables; the full table is in the
[README](../README.md#configuration). The service refuses to start if any
setting is missing or invalid, and names each one that is.

- `SMS_DATABASE_URL` must use `sslmode=verify-full` unless the database is on
  loopback.
- `SMS_PUBLIC_URL` must be exactly the address people type, such as
  `https://sms.rto.edu.au`, with `https` and a host name. Sign-in redirects
  and passkeys are tied to it: change the host name and the break-glass
  passkeys stop working, so enrol new ones.
- Keep `SMS_OIDC_CLIENT_SECRET` and the database password in your secrets
  store. They are never logged, and `sms` prints configuration with secrets
  redacted.
- Never set `SMS_OIDC_ALLOW_ANY_GOOGLE_ACCOUNT` in production.

## TLS and the reverse proxy

`sms serve` speaks plain HTTP. It must sit behind a reverse proxy that:

- serves HTTPS on the host name in `SMS_PUBLIC_URL`, with HTTP redirected to
  HTTPS;
- passes the `Host` header and the browser's `Origin` and `Sec-Fetch-*`
  headers through unchanged, because cross-origin protection uses them;
- sets `Strict-Transport-Security`;
- is the only thing that can reach the `sms` port, which compose publishes on
  loopback only;
- appends the address it received each request from to `X-Forwarded-For`,
  rather than passing the client's own header through unchecked.

Set `SMS_TRUSTED_PROXIES` to the address the proxy connects to `sms` from,
so rate limits apply to each client rather than to the proxy (ADR 0008).
Behind Docker's published port that is usually the compose network's
gateway, such as `172.18.0.1`, not `127.0.0.1`: check
`docker network inspect nvims-sms_default`. If it is not set, `sms serve`
warns at startup, and every client behind the proxy shares one limit.

### Rate limits

The sign-in and break-glass endpoints are limited per client address. Past
the limit a client gets `429 Too Many Requests` with `Retry-After`, and one
`rate limit exceeded` warning is logged per burst.

| Endpoints | Limit per client |
| --------- | ---------------- |
| `/auth/login`, `/auth/callback` | 60 at once, then 1 a second |
| `/break-glass/enrol/*`, `/break-glass/login/*` | 10 at once, then 1 every 6 seconds |

Limits are held in memory, so they reset when `sms serve` restarts. A
limit at the proxy as well does no harm.

Session cookies use the `__Host-` prefix, so browsers accept them only over
HTTPS (or on `localhost` during development).

## Installing and upgrading

1. Back up the database (see below).
2. Pull or build the new image.
3. Run the migrations: `sms migrate`. They never run at startup, so a
   rolling restart cannot race a schema change.
4. Restart `sms serve`. On SIGTERM it stops accepting connections and gives
   requests in flight up to 20 seconds to finish.
5. Check `/readyz` returns 200.

Migrations only move forward in production. Each has a `Down` section for
development, but restoring the backup is the way back.

## Protecting personal details at rest

The database holds student records: names, dates of birth, USIs and
contact details. The SMS does not encrypt them itself (ADR 0012), so every
install must:

- keep the PostgreSQL data directory on an encrypted disk or volume (for
  example LUKS, BitLocker, or the cloud provider's encrypted volumes);
- let only the SMS reach PostgreSQL: no published database port, and
  `sslmode=verify-full` if it is on another host;
- encrypt backups (below), and keep them only as long as the RTO's
  retention obligations require.

## Backups

[DATABASE.md](DATABASE.md) describes what each schema holds.

The database holds everything: records, users, roles, sessions, passkeys and
the audit trail. Back it up with PostgreSQL's own tools, for example
`pg_dump --format=custom`, on a schedule your RTO's retention obligations
require. Encrypt the backups, store them away from the server, and test
restoring them. Restoring brings back the sessions and passkeys that existed
when the backup was taken. Run `sms breakglass reset` and enrol again if a
backup may have been exposed.

## Health checks and logs

| Check | Meaning |
| ----- | ------- |
| `GET /healthz` | 200 while the process is alive. Use it for liveness. |
| `GET /readyz` | 200 when the database answers, otherwise 503. Use it for readiness and load balancers. |
| `sms healthcheck` | Exits 0 if the local server answers `/healthz`. It is the container's health probe, because the image has no shell or curl. |

Logs are JSON on standard output, one object per line, with UTC timestamps.
Collect them with your container platform. Every request has a
`request_id`, which is also returned in the `X-Request-ID` header. Watch for:

- `WARN` entries from break-glass sign-ins and enrolments: each should match
  a known emergency or setup;
- `outbox message failed permanently`: an event that ran out of retries (see
  below);
- `session lookup failed`: the database was unreachable, and users were
  treated as signed out;
- `rate limit exceeded`: a client went past a sign-in limit. Many of them
  from many clients at once suggest a flood, or `SMS_TRUSTED_PROXIES` not
  being set;
- `rate limiter is full`: more distinct clients than the limiter tracks;
  new ones are let through unlimited until it frees room.

## Users and roles

Anyone who can sign in through the identity provider gets a user record, but
no roles. Grant roles from the command line, wherever `sms` runs with the
production settings:

```sh
sms users                                                   # issuer, subject and roles of each user
sms roles grant  https://accounts.google.com <subject> administrator
sms roles revoke https://accounts.google.com <subject> administrator
```

The roles are `administrator`, `catalogue_manager`, `student_viewer` (looks
students up) and `student_officer` (adds and changes students).
[security.md](security.md#roles-and-permissions) lists what each permits.

A role can be granted before the person first signs in. Every change is an
audit event. Removing someone at the identity provider stops new sign-ins,
but an existing session lasts until it expires: up to 12 hours, or 1 hour
idle.

## The break-glass administrator

The break-glass administrator signs in with a passkey when the identity
provider is unavailable (ADR 0006). It holds the `administrator` role.

**Set it up when you install, not in an emergency:**

1. Run `sms breakglass enrol`. It prints a link that works once, for 15
   minutes. Treat the link as a secret: don't paste it into chat or tickets.
2. Open it in a browser on the `SMS_PUBLIC_URL` host. Register a security key
   or device that asks for a PIN or biometric.
3. Repeat with a second key, and keep it somewhere safe, such as a safe.
4. Test it: sign in at `/break-glass`, then sign out.

**In an emergency:** go to `/break-glass` and use the key. The session lasts
at most an hour. Every sign-in is audited and logged at `WARN`, so record
why it was used.

**If a key is lost or stolen,** or a sign-in is refused because a key looks
cloned, run `sms breakglass reset`. It removes every break-glass passkey,
pending link and session. Then enrol again.

## Outbox messages that failed

The outbox delivers events, today only audit events, at least once. A
message that fails 10 times is kept in `platform.outbox` with `failed_at`
set, and the relay leaves it alone. To see them:

```sql
SELECT id, source, event_type, attempts, last_error, occurred_at
FROM platform.outbox WHERE failed_at IS NOT NULL ORDER BY occurred_at;
```

Fix the cause, then let the relay retry a message:

```sql
UPDATE platform.outbox SET failed_at = NULL, attempts = 0, next_attempt_at = now()
WHERE id = '<id>';
```

A failed audit event means the audit trail is missing an entry until it is
delivered, so treat these as urgent.

## Not built yet

- **The RTO install compose file.**
- **Admin pages** for users and roles.
- **The STARS connector.**
