# 2. OpenAPI code generation with oapi-codegen; route permissions in the contract

- Status: Accepted (2026-12-22)
- Date proposed: 2026-12-22

## Context

CLAUDE.md requires the API to be contract first (OpenAPI 3.2.1, with code
generated from `api/openapi.yaml`). It also requires every HTTP route to
declare the permission it needs, with a test that fails if any route lacks one.

## Decision

- **Generator:** [oapi-codegen](https://github.com/oapi-codegen/oapi-codegen)
  v2, pinned with the `go.mod` `tool` directive. It generates a `net/http`
  (`std-http-server`) strict server, the models, and an embedded copy of the
  spec into package `api` (`api/api.gen.go`, committed). CI fails if the
  generated code is out of date.
- **Permissions in the contract:** every operation declares
  `x-permission: <permission>` in `api/openapi.yaml`. `public` means no
  sign-in and is reserved for infrastructure endpoints such as health probes.
- **Enforcement:** `api.Permissions()` reads the embedded spec at startup and
  fails if any operation lacks a permission. `identity.Authorize` is strict
  server middleware that denies by default: an operation with no entry gets
  403, and until OpenID Connect sign-in arrives every non-public operation
  gets 401. Each refusal is logged as an `access_denied` security event.
- **Tests:** `api/permissions_test.go` fails if an operation lacks
  `x-permission`, or if the permission table does not match the generated
  server's operations.
- **Composition:** `cmd/sms` builds one type that implements the generated
  `StrictServerInterface` by embedding each module's handler.

## Alternatives considered

- **ogen.** Strong typing and its own router, but its OpenAPI 3.2 support was
  less clear, and it generates far more code.
- **A permission table in Go next to the routes.** That splits the contract
  from the rules about who may call it. In the spec, reviewers see both
  together.

## Consequences

- OpenAPI 3.2 support in oapi-codegen and kin-openapi is partial. The features
  used so far work. Anything newer must be checked before it is used.
- `operationId`s must be lowerCamelCase so the strict server's operation
  names match the permission table. The test above catches a mismatch.
