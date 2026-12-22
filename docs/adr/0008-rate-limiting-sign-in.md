# 8. Rate limiting the sign-in endpoints: in-process, per client, declared in the contract

- Status: Accepted (2026-12-23)
- Date proposed: 2026-12-23

## Context

ADRs 0005 and 0006 left rate limiting as future work. Several `public`
operations do real work for anyone who asks:

- **`/auth/login`** writes a login-state row.
- **`/auth/callback`** can make the server call the identity provider.
- **The break-glass JSON endpoints** write ceremony rows and verify
  passkeys. They protect the one local account.

Expired rows are cleaned up, but nothing stops one client from sending
thousands of requests a minute. Until now, `docs/operations.md` told RTOs to
rate-limit at the reverse proxy. That is easy to forget, and differs for
every proxy.

**Constraints:**

- **Install size.** The SMS is self-hosted, usually as one `sms serve`
  container with PostgreSQL, behind a reverse proxy that the RTO chooses.
- **Shared addresses.** A campus can put all of its staff behind one
  address.
- **Break-glass must stay reachable.** It exists for emergencies, so an
  attacker must not be able to lock the administrator out by tripping the
  limit.
- **Personal details.** CLAUDE.md forbids logging them, and IP addresses
  count.

## Decision

### Declared in the contract

- **`x-rate-limit`.** Operations name a rate-limit class in
  `api/openapi.yaml`, beside `x-permission`.
- **Required on public operations.** Every `public` operation must declare
  one, even if it is `none`, so leaving an unauthenticated endpoint
  unlimited is a visible choice in review.
- **Enforced at startup and in tests.** `api.RateLimits()` fails if a public
  operation lacks a class. `newHandler` refuses to start if the contract
  names a class with no rule. `api/ratelimits_test.go` pins the sign-in
  operations to a limit, not `none`.
- **Documented responses.** Limited operations document a `429` response
  with `Retry-After`.

### The classes

| Class | Operations | Rule per client |
| ----- | ---------- | --------------- |
| `sign-in` | `GET /auth/login`, `GET /auth/callback` | burst 60, then 1 a second |
| `break-glass` | the four `POST /break-glass/{enrol,login}/{options,finish}` | burst 10, then 1 every 6 seconds |
| `none` | health probes, pages, assets, `POST /auth/logout` | not limited |

- **Why `sign-in` is generous.** A sign-in takes two requests, and the
  identity provider does the real checking. The limit damps floods without
  getting in the way of a campus signing in at 9am behind one address.
- **Why `break-glass` is tight.** One administrator needs two requests per
  sign-in or enrolment. Each request writes a row, and the account matters
  most.
- **Where the rules live.** In `cmd/sms` (`rateLimitRules`), not in
  settings. Changing them is a code change, reviewed like any other.

### How it limits

- **One token bucket per client address and class**
  (`internal/platform/ratelimit`), using only the standard library. An IPv6
  client is keyed by its /64, because one host often holds a whole /64.
- **Per client only, with no global limit.** A global cap would let anyone
  lock everyone out, including the break-glass administrator. An attacker
  can only exhaust their own buckets.
- **In memory, in each process.** Running several `sms serve` replicas
  multiplies the effective limit by the replica count. That is acceptable
  for an install of this size.
- **Strict-server middleware, before the permission check.** A refused
  request never reaches the handler, so it writes nothing to the database.
- **Bounded memory.** At most 100,000 buckets are kept. Buckets that have
  refilled completely are swept once a minute.
- **When the table is full, new clients are let through (fail open).**
  Breaking break-glass for everyone is worse than briefly unlimiting new
  addresses. Clients already tracked stay limited. A warning is logged at
  most once a minute.

### The client's address

- **New setting `SMS_TRUSTED_PROXIES`.** A comma-separated list of addresses
  or CIDR ranges. Empty by default.
- **When it is empty,** the connecting address is the client, and
  `X-Forwarded-For` is ignored.
- **When the connecting address is a trusted proxy,** `X-Forwarded-For` is
  read from right to left. Trusted entries are skipped, and the first
  untrusted entry is the client. Entries to its left were written by the
  client and are never believed.
- **A missing or malformed header** falls back to the last trusted hop. The
  result is a shared, stricter limit, never a looser one.
- **The startup warning.** `sms serve` warns when `SMS_TRUSTED_PROXIES` is
  empty but `SMS_PUBLIC_URL` is not local, because every client behind the
  proxy then shares one limit.

### What happens on refusal

- **The response.** `429 Too Many Requests`, with `Retry-After` in whole
  seconds.
- **The log.** A `WARN` line, `rate limit exceeded`, with the operation and
  class. It is written once per burst per client, so a flood does not flood
  the logs.
- **No client address in the log,** because it is a personal detail. The
  reverse proxy's access log has it, correlated by `X-Request-ID`.
- **No audit event.** Writing a row for every refusal would recreate the
  database load the limit exists to prevent.

## Alternatives considered

- **Only at the reverse proxy.** This was the status quo. It depends on
  every RTO configuring its own proxy correctly, and the SMS cannot check
  that it was done. Proxy limits remain a good extra layer.
- **Stored in PostgreSQL.** This would share limits across replicas, but it
  needs a database write for every request it is meant to protect, so the
  database becomes the thing under attack.
- **`golang.org/x/time/rate`.** A well-known token bucket, but a new
  dependency for about 40 lines of logic, and it still needs the per-client
  table, the sweep and the size cap written around it.
- **Rules in environment variables.** More flexible, but another set of
  settings to get wrong. The rules can move to settings later if RTOs need
  that.
- **Limiting per account instead of per address.** Before sign-in there is
  no account. The break-glass account is a single fixed one, so a
  per-account limit is exactly the lockout this design avoids.
- **An audit event per refusal.** It would write to the database under
  attack. Logs are enough.

## Consequences

- **RTOs must set `SMS_TRUSTED_PROXIES`** to the address their reverse proxy
  connects from, and the proxy must append `X-Forwarded-For` rather than
  pass the client's copy through. If it is left unset, all clients share one
  limit per class. That is safe, but could slow a busy campus at
  `/auth/login`.
- **The value under Docker.** Behind Docker's published port, the
  connecting address is the bridge gateway, such as `172.18.0.1`, not the
  host's loopback address. The RTO install guide must say so.
- **New public operations** must pick a class in the contract, or the tests
  fail.
- **Limits reset on restart,** and are per replica.
- **Left for later:** limits for signed-in operations (none needed yet), and
  making the rules configurable if real installs need it.
