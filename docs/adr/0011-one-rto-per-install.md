# 11. One RTO per install: hosted services run one isolated install per RTO; the RTO's identity comes from configuration

- Status: Accepted (2026-12-23)
- Date proposed: 2026-12-23
- Decided by the maintainer: one RTO per install. A national or hosted
  service runs one isolated install and database per RTO (multi-instance),
  not multi-tenancy. The RTO's identity is never hard-coded: RTO details
  and STARS credentials come from configuration. Multi-tenancy, and
  organisations with several RTO codes, are deferred. The rest is proposed
  here.

## Context

**Who runs the SMS.** CLAUDE.md says the SMS is self-hosted by RTOs. That
leaves open whether one install could serve several RTOs, for example a
national or hosted service. Several designs depend on the answer:

- **Offerings.** The standard allows one offering per program or subject
  per training organisation (BRDG00030, BRDG00031, ADR 0010).
- **Reporting.** STARS enrolments carry a Training organisation identifier
  (DESH0030_01: up to 25 letters and digits, usually the code on
  training.gov.au). Each STARS connection uses credentials issued for one
  identity.
- **Sign-in.** Each RTO connects its own identity provider (ADR 0004).
- **Data separation.** Student records of one RTO must never be visible to
  another.

## Decision

### One RTO per install

- **Each install serves exactly one RTO.** It has its own database, its own
  identity provider, its own STARS credentials and its own break-glass
  administrator.
- **No table carries an RTO column,** and no query filters by RTO. Every
  record in an install belongs to that install's RTO.
- **Hosted or national services are multi-instance.** They run one isolated
  install per RTO: a separate container (or set of containers) and a
  separate database, not a shared database with a tenant column. Separation
  then comes from the deployment, not from every query getting a filter
  right. Backups, upgrades and restores can be done per RTO, and one RTO's
  data can be handed over or deleted without touching another's. Running
  many installs is an operations matter, outside the SMS itself.

### The RTO's identity comes from configuration

- **Never hard-coded.** No RTO code, name, address or STARS credential
  appears in code, migrations, seeds, tests or committed files. Tests use
  synthetic values.
- **RTO details are settings,** read from environment variables like the
  rest of the configuration (`internal/platform/config`). They are added
  with the STARS connector:
  - `SMS_RTO_CODE`: the Training organisation identifier (DESH0030_01),
    1 to 25 letters and digits, checked at startup.
  - Further details, such as the name, only if STARS needs them. The
    standard takes them from training.gov.au when the code is listed there
    (BRDG00193).
- **STARS credentials are settings too,** for example a client ID and
  secret for STARS's machine-to-machine sign-in.
  - Their exact names come with the connector's decision record.
  - They are secrets: they are never logged, `Config.String` and `LogValue`
    hide them, as they do the OIDC client secret, and they are never stored
    in the database.
  - The operations guide will say to keep them in the platform's secret
    store, as it does for the database password.
  - Development and test credentials are never read from files by Claude
    or committed (CLAUDE.md).
- **Settings are checked at startup.** A missing or malformed RTO code
  stops the connector with a message naming the setting, as other settings
  do today.

### Guarding against the wrong RTO

A database restored into the wrong install, or a configuration copied from
another RTO, could report one RTO's students under another's code.

- **The database records the RTO code it belongs to.** On first use the SMS
  writes the configured code to `platform.installation`, a one-row table.
  At startup it refuses to run if the configured code differs.
- **Changing an RTO's code** (rare: re-registration) is an explicit command
  that is audited. It is never a silent change of setting.
- This guard is built with the connector, when `SMS_RTO_CODE` is added.

### Deferred

- **Multi-tenancy,** meaning several RTOs in one database or one install.
  It would need a tenant on every table and query, per-RTO sign-in and
  roles, and isolation tests, and the benefit over multi-instance is small.
- **Organisations with several RTO codes,** for example after a merger, or
  a group that holds more than one registration. For now each code is its
  own install. Sharing staff, students or the catalogue across codes would
  need its own decision record.
- **Third-party training organisations.** The standard lets an enrolment
  name a third party that delivers training for the RTO (BRDG00179). Those
  are records within the RTO's install, and will be designed with
  enrolments.

## Alternatives considered

- **Multi-tenancy: a shared database with an RTO column on every table.**
  It is cheaper to host many small RTOs, but a single missing filter leaks
  student records between RTOs, and every table, query, test and backup
  must allow for it. Multi-instance gets isolation from the deployment.
- **The RTO code in the database, entered through a page.** That makes
  sense once there are admin pages. Even then, configuration is easier to
  set per instance in a hosted service, and it keeps the identity next to
  the STARS credentials it must match.
- **No guard against a mismatched RTO code.** It is simpler, but the cost
  of reporting students under the wrong RTO is high, and the guard is a
  single row.

## Consequences

- **Designs can assume one RTO.** Offerings are unique per program or
  subject (ADR 0010), and reports use the configured code.
- **A hosted service needs automation** to create, upgrade and back up one
  install per RTO. That sits outside this repository.
- **The STARS connector must add `SMS_RTO_CODE`, its credentials, and the
  installation guard,** and document them in the operations guide.
- **Moving to multi-tenancy later** would be a large change, with its own
  decision record and a migration of every table.
