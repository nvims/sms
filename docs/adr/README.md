# Decision records

Significant design choices are recorded here as architecture decision
records (ADRs), so the reasons survive after the conversation that produced
them. `CLAUDE.md` holds the rules; these records explain the choices made
within them.

| ADR | Decision | Status |
| --- | -------- | ------ |
| [0001](0001-database-migrations.md) | Database migrations: embedded SQL run by goose through `sms migrate` | Accepted |
| [0002](0002-openapi-code-generation-and-route-permissions.md) | OpenAPI code generation with oapi-codegen; route permissions in the contract | Accepted |
| [0003](0003-outbox-and-audit-trail.md) | Transactional outbox and audit trail | Accepted |
| [0004](0004-sign-in-with-openid-connect.md) | Sign-in with OpenID Connect | Accepted |
| [0005](0005-sessions-login-state-and-roles.md) | Sessions, login state and roles: implementation | Accepted |
| [0006](0006-break-glass-administrator-passkeys.md) | Break-glass administrator with passkeys | Accepted |
| [0007](0007-server-rendered-pages-and-shared-layout.md) | Server-rendered pages in one shared layout | Accepted |
| [0008](0008-rate-limiting-sign-in.md) | Rate limiting the sign-in endpoints: in-process, per client, declared in the contract | Accepted |
| [0009](0009-catalogue-of-training-products.md) | The catalogue of training products: programs and subjects, as the VET Information Standard defines them | Accepted |
| [0010](0010-program-and-subject-offerings.md) | Program and subject offerings: one per product, created with it, linked through the program's subjects | Accepted |
| [0011](0011-one-rto-per-install.md) | One RTO per install: hosted services run one isolated install per RTO; the RTO's identity comes from configuration | Accepted |
| [0012](0012-student-records.md) | Student records: identity and contact details first, separate read and edit roles, every view audited | Proposed |

## When to write one

Write one for any choice that would be costly to reverse or that a future
contributor would otherwise question. Examples: adding a dependency that
shapes the code, changing the pinned stack, a new data model pattern, a
security mechanism, or splitting out a service. If a task conflicts with an
accepted record, stop and raise it rather than working around it.

## How

1. Copy the template below to `NNNN-short-title.md`, numbered after the last
   record.
2. Open it with status **Proposed**, in the same pull request as the work or
   before it.
3. The maintainer accepts it, and the status becomes
   `Accepted (YYYY-MM-DD)`. Add it to the table above.
4. Never rewrite an accepted record to change the decision. Write a new one
   that supersedes it, and mark the old one `Superseded by NNNN`.

## Template

```markdown
# N. Title: the decision in a few words

- Status: Proposed
- Date proposed: YYYY-MM-DD

## Context

What problem needs a decision, and what constrains it.

## Decision

What we will do, specifically enough to check the code against.

## Alternatives considered

Each serious option and why it was not chosen.

## Consequences

What becomes easier or harder, what is now required, and what is left for
later.
```
