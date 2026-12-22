# 5. Sessions, login state and roles: implementation

- Status: Accepted (2026-12-22)
- Date proposed: 2026-12-22

## Context

ADR 0004 settles the approach to sign-in. This record covers the
implementation choices it leaves open.

## Decision

### Sessions

- **A random token, stored as a hash.** The session cookie holds a random
  256-bit token (`crypto/rand`, base64url). The database stores only its
  SHA-256 hash (`identity.sessions.token_hash`), so a database copy cannot be
  used to sign in.
- **Lifetimes.** A session lasts at most 12 hours and ends after 1 hour
  unused. Its last-use time is updated at most once a minute. Stale sessions
  are deleted whenever a new one starts.
- **The cookie.** It is called `__Host-sms_session`: `Secure`, `HttpOnly`,
  `SameSite=Lax`, `Path=/`, no `Domain`. The `__Host-` prefix makes browsers
  enforce those attributes. `Lax`, not `Strict`, because the provider's
  redirect back is a cross-site navigation. Browsers accept `Secure` cookies
  on `http://localhost` for development.
- **Every sign-in gets a new token.** Sign-out deletes the session row and
  clears the cookie.

### Login state

- **Server-side, so no encryption key is needed.** `/auth/login` creates a
  random `state` and `nonce` and a PKCE verifier. The nonce and verifier are
  stored in `identity.login_attempts`, keyed by a hash of the state, for 10
  minutes. The state also goes in the `__Host-sms_login` cookie.
- **The callback.** `/auth/callback` requires the `state` parameter to equal
  the cookie, compared in constant time. That binds the sign-in to the browser
  that started it and stops login CSRF. It then takes the attempt, which is
  single use. It exchanges the code with the PKCE verifier and verifies the ID
  token: signature against the provider's published keys, issuer, audience
  and expiry, then the nonce. Finally it checks `hd` when a hosted domain is
  configured.
- **Failures.** The caller sees only "sign-in failed". The specific reason
  (`state_mismatch`, `nonce_mismatch`, `id_token_invalid`,
  `domain_not_allowed`, …) goes in the audit trail.
- **Lazy discovery.** The provider's configuration is fetched on first use,
  so the SMS starts even while the provider is unreachable. `/auth/*` answers
  503 until it can be fetched.

### Users and roles

- **Users.** `identity.users` is keyed on issuer plus subject. Email and
  display name are refreshed at each sign-in, for display only; they are never
  used for authorization.
- **Roles.** What each role permits is defined in code (`roles.go`), so
  changes are reviewed. Assignments are stored in `identity.role_assignments`.
  There is one role so far, `administrator`.
- **Reserved permission values.** Besides `public`, `signed_in` means any
  signed-in user. `Authorize` answers 401 when nobody is signed in and 403
  when the user lacks the permission. Every refusal is audited with the actor.
- **Granting roles.** Until the break-glass administrator and an admin
  screen exist, roles are granted from the command line:
  `sms roles grant|revoke <issuer> <subject> <role>` and `sms users`. A grant
  can come before the person's first sign-in. Each change writes a
  `permission.changed` audit event through the outbox, in the same
  transaction.

### Configuration and CSRF

- **Optional sign-in.** It is configured by `SMS_PUBLIC_URL` and `SMS_OIDC_*`,
  all or nothing. With none set, sign-in is disabled with a warning, which
  keeps the container smoke test simple.
- **Validated at startup.** URLs must be https, except on loopback. Google
  requires `SMS_OIDC_HOSTED_DOMAIN` unless
  `SMS_OIDC_ALLOW_ANY_GOOGLE_ACCOUNT=true`, and that switch is refused for
  non-Google issuers. When it is on, startup logs a warning.
- **CSRF.** Unsafe cross-origin browser requests are refused by Go's
  `net/http.CrossOriginProtection` (using `Sec-Fetch-Site` and `Origin`),
  applied to every route.
- **Several cookies per response.** The generated 302 and 204 response types
  can set only one `Set-Cookie` header. Identity returns its own types that
  implement the generated response interfaces, for the same documented
  statuses.

## Alternatives considered

- **Encrypted or signed login-state cookie.** It needs no table, but needs a
  key to generate, rotate and record. Server-side state avoids new
  cryptography.
- **Signed session cookies (stateless).** They cannot be revoked before they
  expire. Rejected in ADR 0004.
- **Roles defined in the database.** That would be more flexible, but changes
  to what a role permits would bypass code review. It can be revisited when
  RTOs need custom roles.

## Consequences

- Revoking a role takes effect on the user's next request.
- Sessions are not bound to IP address or device, for privacy and because of
  mobile networks. Stolen cookies are limited by `HttpOnly`, `Secure`, the
  idle timeout and the absolute lifetime.
- Single logout at the provider is not implemented. Signing out of the SMS
  does not sign the user out of Google or Microsoft.
