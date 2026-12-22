# 6. Break-glass administrator with passkeys

- Status: Accepted (2026-12-22)
- Date proposed: 2026-12-22
- Decided by the maintainer: the go-webauthn library, and enrolment by a
  one-time link from the command line. The rest was proposed and then
  accepted by the maintainer.

## Context

ADR 0004 requires one local account: a break-glass administrator protected
by a passkey, for when the RTO's identity provider is down or misconfigured.
Go's standard library has no WebAuthn, CBOR or COSE support, so verifying a
passkey needs code from outside it. CLAUDE.md says to use only the standard
library for cryptography, so the maintainer made that choice.

## Decision

### Library

- **go-webauthn.** Passkeys are verified by
  `github.com/go-webauthn/webauthn` (v0.18.2), a maintained and widely used
  library. It does the WebAuthn protocol checks and calls Go's standard
  `crypto` packages for the signatures.
- **Its dependencies.** It brings in `fxamacker/cbor`, `golang-jwt`,
  `go-tpm`, `tinylib/msgp` and `golang.org/x/crypto`, among others.
  govulncheck covers them all, and Dependabot keeps them up to date.
- **Recording.** This is recorded here and in the crypto inventory,
  alongside go-oidc (ADR 0004).

### The account

- **One user, no password.** The break-glass administrator is a row in
  `identity.users` with issuer `urn:nvims:sms:break-glass` and subject
  `administrator`. An identity provider cannot produce that issuer, because
  OIDC issuers are verified https URLs. The account has no password and signs
  in only with a passkey.
- **The administrator role.** It is granted when the first enrolment link
  is made. Sessions, roles and `/me` work exactly as for OIDC users.
- **Multi-factor.** User verification (the authenticator's PIN or
  biometric) is required both when a passkey is registered and at every
  sign-in. That makes the account multi-factor on its own: something you have
  plus something you know or are.
- **No attestation.** Any make of authenticator is accepted, and no device
  information is collected.
- **The relying party.** Its ID is the host of `SMS_PUBLIC_URL`, and that
  URL is the only accepted origin. A passkey therefore cannot be used through
  a look-alike (phishing) site.
  - **IP addresses.** WebAuthn does not allow an IP address as the host, so
    break-glass is then unavailable and startup logs a warning.
  - **Optional public URL.** `SMS_PUBLIC_URL` no longer requires the OIDC
    settings, so break-glass works without an identity provider configured.

### Enrolment: a one-time link from the command line

- **Shell access is the root of trust.** `sms breakglass enrol` prints a
  link valid for 15 minutes. Anyone who can run it already controls the
  server and its database.
- **The token stays out of logs.** It is in the URL fragment, which
  browsers never send to the server, so it stays out of access logs and
  `Referer` headers. The page removes it from the address bar. Only a
  SHA-256 hash of it is stored.
- **When the link is used up.** Opening the link starts a registration
  without using it up. It is used up when a verified passkey is saved, in the
  same transaction as the passkey and its audit event. A cancelled or failed
  attempt can be retried until the link expires.
- **More than one passkey.** Running `enrol` again adds another passkey.
  Keeping two, for example one in a safe, is recommended.
- **Reset.** `sms breakglass reset` removes every passkey and pending link
  and ends the account's sessions.

### Ceremonies

- **Server-side state.** The WebAuthn session data (challenge and
  expectations) is stored server-side in `identity.passkey_ceremonies`, keyed
  by a hash of a random value in the `__Host-sms_passkey` cookie. It is
  single use and expires after 5 minutes. This follows the go-webauthn
  storage guidance that the data must be kept tamper-proof, and repeats the
  login-state pattern of ADR 0005.
- **Stored passkeys.** Passkeys are stored one field per column, as
  go-webauthn recommends, scoped by relying-party ID. Only the public key is
  stored.
- **Cloned keys.** A signature counter that goes backwards suggests a cloned
  key. The sign-in is refused and the passkey is flagged. It stays refused
  until it is reset and re-enrolled.
- **Sessions.** Break-glass sessions last at most 1 hour.
- **Logging.** Every sign-in, failure, enrolment and reset is audited, and
  each sign-in is logged at warning level.

### Pages

- **What they are.** `/break-glass` (sign-in) and `/break-glass/enrol` are
  minimal server-rendered pages with a small script, because WebAuthn needs
  the browser's JavaScript API.
- **Security headers.** They are served with a strict Content-Security-Policy
  (`script-src 'self'`, no inline script or style, no framing),
  `nosniff` and `Referrer-Policy: no-referrer`.
- **Layout.** They are mobile-first, follow the system's light or dark
  setting, and have a theme toggle.
- **Request size.** Every request body is now capped at 64 KiB.

## Alternatives considered

- **Hand-written verification with only the standard library's crypto.**
  It needs fewer dependencies, but means writing and maintaining
  security-critical protocol parsing ourselves. The maintainer chose the
  library.
- **A first-run setup page.** Whoever reached it first would become the
  administrator.
- **TOTP.** CLAUDE.md allows it, but it can be phished and needs a shared
  secret stored on the server. ADR 0004 chose passkeys.

## Consequences

- **Changing the public URL's host.** That changes the relying-party ID, so
  existing passkeys stop working until they are re-enrolled.
- **Upgrades.** A go-webauthn upgrade can change the session-data format, so
  ceremonies in progress during a deployment may fail and need retrying. They
  last at most 5 minutes.
- **Unauthenticated writes.** The sign-in options endpoint is
  unauthenticated and writes a short-lived row, as `/auth/login` does. Rate
  limiting both is future work.
- **The HTML shell.** These pages' layout and theme handling will move into
  the shared HTML shell when it exists.
