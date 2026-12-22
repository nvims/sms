// Package identity handles sign-in, sessions and role-based access control.
//
//   - Sign-in is OpenID Connect against the RTO's own identity provider
//     (authorization code flow with PKCE, state and nonce). The provider
//     enforces MFA (ADR 0004).
//   - Users are identified by issuer plus subject, never by email.
//   - Roles are assigned inside the SMS; what each role permits is defined
//     in roles.go. Operations declare the permission they need in the
//     OpenAPI contract, and Authorize enforces it, denying by default.
//   - Sessions are server-side in PostgreSQL; only a SHA-256 hash of each
//     session token is stored (ADR 0005).
//   - The break-glass administrator is the one local account: passkey only,
//     enrolled by a one-time link from `sms breakglass enrol` (ADR 0006).
//   - Sign-in, sign-out, refusals, role and passkey changes are audit events.
//
// Other modules may use only the exported API of this package. Its
// subpackages are internal to the module and must not be imported from
// outside it; depguard enforces this.
package identity
