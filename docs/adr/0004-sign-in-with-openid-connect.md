# 4. Sign-in with OpenID Connect

- Status: Accepted (2026-12-22)
- Decided by: the project maintainer

## Context

CLAUDE.md requires single sign-on through OpenID Connect, with MFA enforced
by the identity provider, and a local break-glass administrator as the only
local account. RTOs mostly use Microsoft 365 (Entra ID) or Google Workspace.
We needed to decide how the SMS connects to them, how it is developed and
tested without them, and how roles are managed.

## Decision

- **A standard OIDC client.** The SMS uses `github.com/coreos/go-oidc/v3`
  and `golang.org/x/oauth2`: the authorization code flow with PKCE, state and
  nonce. In production each RTO connects its own identity provider, usually
  Microsoft Entra or Google Workspace, and that provider enforces MFA.
- **No local identity server.** Development does not use Keycloak or Dex.
  The maintainer develops against Google, configured through `.env`, which is
  never committed.
- **A fake provider for tests and CI.** Automated tests use an in-process
  fake OIDC provider in the Go test code (`internal/platform/oidctest`). It
  issues signed tokens for synthetic users, so the full sign-in flow is tested
  without external services.
- **Roles assigned inside the SMS.** Assignments are keyed on the provider's
  issuer plus the `sub` claim. Provider groups may only ever be an optional
  mapping, because Google does not send groups.
- **Google Workspace domain.** Google sign-ins are accepted only from the
  configured Workspace domain (the `hd` claim). For development with ordinary
  Google test accounts the check can be switched off.
- **Break-glass administrator.** It is a local account in the SMS, protected
  by a passkey. It will be built in its own change.
- **Deferred:** support for RTOs without an identity provider needs a later
  decision.
- **Sessions:** server-side, in PostgreSQL.

## Consequences

- The SMS never handles passwords for staff and never sees their MFA. Both
  are the RTO's identity provider's job, and the install guide must say so.
- Entra uses a tenant-specific issuer URL
  (`https://login.microsoftonline.com/<tenant>/v2.0`). The issuer check then
  limits sign-in to that tenant. The shared `common` endpoint is not supported.
- A new user can sign in but has no roles until one is granted, so a
  misconfigured or switched-off domain check does not by itself give anyone
  access.
- Implementation details are in ADR 0005.
