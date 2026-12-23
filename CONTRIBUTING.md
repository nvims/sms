# Contributing

Thank you for helping. The SMS is early in development, so expect large
changes, and please open an issue to discuss anything substantial before
writing it.

## Ground rules

- **Synthetic data only.** Never put real student data, or anything derived
  from it, in code, tests, fixtures, issues or screenshots.
- **No secrets in the repository.** Settings live in `.env`, which is
  gitignored. `example.env` holds development-only values.
- **Follow `CLAUDE.md`.** Its stack, architecture and security rules apply to
  every contributor, human or AI. If a change conflicts with it or with a
  [decision record](docs/adr/README.md), raise it first.
- **Write a decision record** for any significant design choice.

## Workflow

1. Branch from `main`: one task per branch. Nobody pushes to `main`.
2. Make the change, with tests.
3. Run `make check` until it passes: format, image pins, lint, tests and
   vulnerability scan. Start the database first so the integration tests
   run (see the [README](README.md#checks-and-tests)).
4. Open a pull request. CI must pass two checks: `make check`, and
   `container image`, which builds the image and smoke-tests it in compose.
5. Pull requests are squash-merged by the maintainer.

## Writing code

- **API changes start in `api/openapi.yaml`.** Run `go generate ./...` and
  commit the output; CI fails if generated code is stale. Every operation
  declares `x-permission`.
- **SQL lives in `queries.sql`**, compiled by sqlc. Schema changes are new
  numbered files in `internal/platform/migrate/sql/`. Never edit a migration
  that has been merged.
- **Modules** talk only through each other's public package or outbox events.
  depguard enforces this.
- **Security events** go through the `audit` package, holding identifiers
  and codes only.
- **New cryptography** (any use, even of the standard library) gets a row in
  [`docs/crypto-inventory.md`](docs/crypto-inventory.md).
- **Dependencies** are reviewed like code. Prefer the standard library.
  Tools are pinned in `go.mod` and run with `go tool`.
- **Container images and GitHub Actions** are pinned by digest or full commit
  SHA. Dependabot proposes updates weekly.

## Tests

- Unit tests sit beside the code. Integration tests need
  `SMS_TEST_DATABASE_URL`; each run makes and drops its own database.
- Tests never use the network or real accounts: OIDC uses the fake provider
  in `internal/platform/oidctest`, and passkeys the software authenticator in
  `internal/platform/passkeytest`.
- For security checks, add a test that fails if the check is removed.

## Writing documentation

Use Australian English ("enrol", "authorise", "organisation"), but keep
external names as they are spelled (OpenID Connect "authorization code").
Update the relevant document in `docs/` along with the change it describes.
A new migration also updates [docs/DATABASE.md](docs/DATABASE.md), including
its diagrams.

## Reporting security problems

Don't open a public issue. See [SECURITY.md](SECURITY.md).

By contributing you agree that your contribution is licensed under the MIT
licence in [LICENSE](LICENSE).
