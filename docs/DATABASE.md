# Database

The SMS keeps everything in one PostgreSQL 19 database: student records,
the catalogue, users, roles, sessions, passkeys, the outbox and the audit
trail. This page
describes its layout as the migrations in
[`internal/platform/migrate/sql/`](../internal/platform/migrate/sql/) leave
it. Those files are the source of truth: if this page and a migration
disagree, the migration is right and this page needs fixing.

- [Rules that shape the database](#rules-that-shape-the-database)
- [Schemas and who owns them](#schemas-and-who-owns-them)
- [platform: the outbox](#platform-the-outbox)
- [audit: the audit trail](#audit-the-audit-trail)
- [identity: users, roles, sessions and passkeys](#identity-users-roles-sessions-and-passkeys)
- [catalogue: programs and subjects](#catalogue-programs-and-subjects)
- [students: student records](#students-student-records)
- [enrolments](#enrolments)
- [Migrations](#migrations)
- [Working with the database](#working-with-the-database)

## Rules that shape the database

- **One schema per module.** A module reads and writes only its own schema.
  It never queries, joins or references another module's tables, and never
  shares a transaction with another module (CLAUDE.md).
- **No foreign keys between schemas.** One module refers to another's
  record by its UUID only, as a plain column. The diagrams show these links
  as dotted lines.
- **Cross-module side effects go through the outbox,** written in the same
  transaction as the change (ADR 0003).
- **UUIDs for records.** New rows get a UUIDv7, created in Go with the
  record and never changed. STARS records rely on this.
- **Parameterised SQL only.** Each module's queries live in its
  `queries.sql`, and sqlc turns them into typed Go in the module's
  `internal/<module>db` package. Nothing builds SQL from strings.
- **The database checks too.** CHECK constraints repeat the formats and
  limits the Go code checks, so a bad row cannot get in by another path.
- **Secrets are stored as hashes.** Session tokens, login state and
  enrolment links are stored only as SHA-256 hashes
  ([crypto inventory](crypto-inventory.md)).
- **No personal details in the audit trail or outbox payloads.** They
  hold IDs and codes only.
- **Synthetic data only** in development and test databases.

## Schemas and who owns them

```mermaid
flowchart TB
    subgraph app["sms: one binary, one module per business area"]
        direction LR
        identitymod["internal/identity"]
        cataloguemod["internal/catalogue"]
        platformmod["internal/platform<br/>outbox writer and relay"]
        auditmod["internal/audit"]
        studentsmod["internal/students"]
        enrolmentsmod["internal/enrolments"]
    end

    subgraph db["PostgreSQL 19: one schema per module"]
        direction LR
        identity[("identity<br/>users, roles,<br/>sessions, passkeys")]
        catalogue[("catalogue<br/>programs, subjects,<br/>offerings")]
        platform[("platform<br/>outbox")]
        audit[("audit<br/>events")]
        students[("students<br/>students")]
        enrolments[("enrolments<br/>(empty)")]
        public[("public<br/>schema_migrations")]
    end

    identitymod --> identity
    cataloguemod --> catalogue
    platformmod --> platform
    auditmod --> audit
    studentsmod --> students
    enrolmentsmod -.-> enrolments
    identitymod -- "events" --> platform
    cataloguemod -- "events" --> platform
    studentsmod -- "events" --> platform
```

| Schema | Owner | Holds | Migration |
|---|---|---|---|
| `platform` | `internal/platform` | The transactional outbox | 00002 |
| `audit` | `internal/audit` | The append-only audit trail | 00002 |
| `identity` | `internal/identity` | Users, role assignments, sessions, OIDC logins in progress, break-glass passkeys | 00003, 00004 |
| `catalogue` | `internal/catalogue` | Programs and subjects, which subjects make up each program, and their offerings | 00005, 00006 |
| `students` | `internal/students` | Students: identity and contact details | 00007 |
| `enrolments` | `internal/enrolments` | Nothing yet | 00001 |
| `public` | goose | `schema_migrations`: the migrations that have been applied | — |

Every module can write to `platform.outbox`: that is how events leave a
module. The outbox is infrastructure, not another module's data.

## platform: the outbox

A module writes an event to `platform.outbox` in the same transaction as
the change that caused it. Then the event exists only if the change was
committed. The relay in `sms serve` delivers each event at least once,
retrying with backoff, and marks it failed when attempts run out (ADR 0003).

```mermaid
erDiagram
    OUTBOX["platform.outbox"] {
        uuid id PK
        text source "module that wrote it"
        text event_type "e.g. audit.event"
        jsonb payload "IDs and codes only"
        text correlation_id "request that caused it"
        timestamptz occurred_at
        integer attempts
        timestamptz next_attempt_at "relay picks rows that are due"
        text last_error
        timestamptz failed_at "set when attempts run out"
    }
```

- **Index:** `outbox_due_idx` on `(next_attempt_at, id)` for rows not yet
  failed. The relay uses it to find work.
- **Delivered rows are deleted.** A row that fails 10 times keeps
  `failed_at` set and stays until someone deals with it
  ([operations](operations.md#outbox-messages-that-failed)).

```mermaid
sequenceDiagram
    autonumber
    participant M as Module (e.g. catalogue)
    participant DB as PostgreSQL
    participant R as Outbox relay
    participant A as audit module

    M->>DB: BEGIN
    M->>DB: change the module's own tables
    M->>DB: INSERT INTO platform.outbox (event)
    M->>DB: COMMIT (both or neither)
    loop while rows are due (polls each second when idle)
        R->>DB: SELECT due rows FOR UPDATE SKIP LOCKED
        R->>A: deliver event
        A->>DB: INSERT INTO audit.events
        alt delivered
            R->>DB: DELETE the outbox row
        else failed
            R->>DB: attempts + 1, next_attempt_at later, last_error
        end
    end
```

## audit: the audit trail

`audit.events` records security events: sign-in, sign-out, access denied,
permission changes, and record views and changes (see
[security](security.md#audit-events) for each type and reason). It is
append-only: triggers reject `UPDATE`, `DELETE` and `TRUNCATE`.

```mermaid
erDiagram
    EVENTS["audit.events"] {
        uuid id PK
        timestamptz occurred_at "when it happened (UTC)"
        timestamptz recorded_at "when it was stored"
        text event_type "e.g. record.changed"
        text outcome "success, failure or denied"
        uuid actor_id "user who acted, if any"
        text record_type "e.g. training_product"
        uuid record_id "record acted on, if any"
        text operation "API operation"
        text permission "permission checked or changed"
        text reason "a code, never free text"
        text_array fields "names of changed fields, never values"
        text source "module that recorded it"
        text correlation_id
    }

    USERS["identity.users"] {
        uuid id PK
    }
    TRAINING_PRODUCTS["catalogue.training_products"] {
        uuid id PK
    }

    EVENTS }o..o| USERS : "actor_id (no FK)"
    EVENTS }o..o| TRAINING_PRODUCTS : "record_id when record_type = training_product (no FK)"
```

- **No foreign keys.** `actor_id` and `record_id` hold UUIDs from other
  modules. The trail must outlive the rows it describes, and a module may
  not reference another's tables.
- **Indexes:** by `occurred_at`; by `(record_type, record_id, occurred_at)`
  for a record's history; by `(actor_id, occurred_at)` for a user's actions.
- **Two ways in.** Changes arrive through the outbox, so they are recorded
  only if the change committed. Events with no transaction of their own,
  such as views, sign-ins and access denied, are written directly.

## identity: users, roles, sessions and passkeys

**Signing in** (ADR 0004, ADR 0005):

```mermaid
erDiagram
    USERS["identity.users"] {
        uuid id PK
        text issuer UK "OIDC issuer"
        text subject UK "OIDC sub claim"
        text email "to recognise people; never for authorisation"
        text display_name
        timestamptz created_at
        timestamptz last_sign_in_at
    }
    ROLE_ASSIGNMENTS["identity.role_assignments"] {
        uuid user_id PK, FK
        text role PK "permissions are defined in roles.go"
        timestamptz granted_at
    }
    SESSIONS["identity.sessions"] {
        bytea token_hash PK "SHA-256 of the cookie token"
        uuid user_id FK
        timestamptz created_at
        timestamptz expires_at
        timestamptz last_seen_at
    }
    LOGIN_ATTEMPTS["identity.login_attempts"] {
        bytea state_hash PK "SHA-256 of the OIDC state"
        text nonce
        text pkce_verifier
        timestamptz expires_at
    }

    USERS ||--o{ ROLE_ASSIGNMENTS : "has"
    USERS ||--o{ SESSIONS : "is signed in by"
```

`login_attempts` stands alone: nobody is known until the identity provider
answers.

**The break-glass administrator** (ADR 0006):

```mermaid
erDiagram
    USERS["identity.users"] {
        uuid id PK
        text issuer "urn:nvims:sms:break-glass"
    }
    PASSKEYS["identity.passkeys"] {
        uuid id PK
        uuid user_id FK
        text rp_id UK
        bytea credential_id UK
        bytea public_key "the private key never leaves the authenticator"
        text attestation_type
        text attestation_format
        text_array transports
        bytea aaguid
        bigint sign_count
        boolean clone_warning
        text attachment
        smallint flags
        timestamptz created_at
        timestamptz last_used_at
    }
    PASSKEY_ENROLMENTS["identity.passkey_enrolments"] {
        bytea token_hash PK "SHA-256 of the link token"
        uuid id UK
        uuid user_id FK
        timestamptz created_at
        timestamptz expires_at
    }
    PASSKEY_CEREMONIES["identity.passkey_ceremonies"] {
        bytea state_hash PK "SHA-256 of the cookie value"
        text kind "register or login"
        uuid user_id FK
        bytea enrolment_hash "set only for register"
        jsonb session_data "WebAuthn challenge"
        timestamptz expires_at
    }

    USERS ||--o{ PASSKEYS : "signs in with"
    USERS ||--o{ PASSKEY_ENROLMENTS : "enrols through"
    USERS ||--o{ PASSKEY_CEREMONIES : "has in progress"
```

- **Who a user is.** A user is identified by `(issuer, subject)` from the
  identity provider, never by email address (ADR 0004). The break-glass
  administrator is a user with the issuer `urn:nvims:sms:break-glass`, and
  is the only user with passkeys (ADR 0006).
- **Roles.** Roles are rows in `role_assignments`. What each role may do
  is defined in code, in `internal/identity/roles.go` (ADR 0005).
- **Short-lived rows.** Sessions, login attempts, enrolment links and
  ceremonies expire. Login attempts, enrolment links and
  ceremonies are single use: they are deleted when used, and expired ones
  are swept away. Sessions are deleted on sign-out or when they expire.
- **Deleting a user** cascades to their roles, sessions and passkeys. Audit
  events about them stay, because the audit trail does not reference
  identity.

## catalogue: programs and subjects

The programs and subjects the RTO offers, modelled on the VET Information
Standard 1.0.0 (ADR 0009). Element IDs (`DEPR....`) and rule IDs
(`BRD.....`) refer to that standard.

```mermaid
erDiagram
    TRAINING_PRODUCTS["catalogue.training_products"] {
        uuid id PK "Program UID DEPR0023 or Subject UID DEPR0027"
        text kind "program or subject"
        text reference_number UK "DEPR0011, unique ignoring case"
        text name "DEPR0009, 1 to 100 characters"
        text program_type "DEPR0015, programs only"
        text level_of_education "DEPR0003, programs only"
        integer nominal_hours "DEPR0005"
        text field_of_education "DEPR0004 or DEPR0002"
        text occupation_identifier "DEPR0001, programs only"
        boolean vocational "DEPR0022, null if not recorded"
        boolean active "false once no longer offered"
        timestamptz created_at
        timestamptz updated_at
    }
    PROGRAM_SUBJECTS["catalogue.program_subjects"] {
        uuid program_id PK, FK "kind = program"
        uuid subject_id PK, FK "kind = subject"
        boolean core "false for an elective"
        timestamptz added_at
    }
    OFFERINGS["catalogue.offerings"] {
        uuid id PK "Program offering UID DEPR0024 or Subject offering UID DEPR0026"
        uuid product_id FK, UK "one per product"
        timestamptz created_at
    }

    TRAINING_PRODUCTS ||--o{ PROGRAM_SUBJECTS : "program is made up of"
    TRAINING_PRODUCTS ||--o{ PROGRAM_SUBJECTS : "subject is part of"
    TRAINING_PRODUCTS ||--|| OFFERINGS : "is offered as"
```

**What the database enforces on `training_products`:**

| Rule | Constraint |
|---|---|
| Reference number: 1–25 letters and digits | `CHECK (reference_number ~ '^[A-Za-z0-9]{1,25}$')` |
| Unique across programs and subjects, case ignored | Unique index on `upper(reference_number)` |
| Name: 1–100 characters, no leading or trailing spaces | `CHECK` on length and `btrim` |
| Program type and level of education: the standard's code sets | `CHECK (… IN (…))` with 6 and 19 values |
| Program-only fields are empty for a subject | `CHECK (kind = 'program' OR (program_type, level_of_education, occupation_identifier all NULL))` |
| Nominal hours: required for a program (BRDG00026), at most 6000 (BRDG00089), or 1500 for a subject (BRDG00025) | Three `CHECK`s |
| Field of education: 4 digits for a program, 6 for a subject | `CHECK` on format and length by kind |
| Occupation: an OSCA code, `GEN19`, `GEN20` or `NONVET` | `CHECK` on format |

- **Enforced in Go only.** Rules that relate two fields, such as
  BRDG00028 and 00086–00088, and the warnings, are checked in Go, where each
  message can name its rule. The checks are worked out each time and never
  stored. ADR 0009 lists every rule and where it is enforced.
- **Program subjects.** A program's subjects must be subjects, and only a
  program can have them. The service checks this, holding a lock on the
  program row. The database prevents a product from containing itself.
  `program_subjects` is for the RTO's own use: STARS links subjects to
  programs through offerings, which are not built yet.
- **Offerings** (ADR 0010). Each product has exactly one offering, created
  in the same transaction. That is what STARS calls a program offering or
  subject offering, and what enrolments will be reported against.
  - `product_id` is unique, because the standard allows one offering per
    program or subject per RTO (BRDG00030, BRDG00031), and an install
    serves one RTO (ADR 0011).
  - A subject offering's parent program offerings are not stored. They are
    the offerings of the programs that contain the subject, found through
    `program_subjects`.
  - Intakes, if added later, will be a child table of `offerings`, and
    STARS will still see one offering.
  - Migration 00006 gave every product that already existed an offering,
    with `uuidv7()`.
- **Never deleted.** Products are deactivated (`active = false`), because
  enrolments and STARS reports will refer to them. The foreign keys on
  `program_subjects` have no `ON DELETE` action, so a product that belongs
  to a program cannot be deleted by accident.
- **Indexes:** `(kind, upper(reference_number))` for the filtered,
  ordered list. `program_subjects_subject_idx` lists the programs a subject
  belongs to.

## students: student records

One row per student, with the identity and contact details of the VET
Information Standard's Student grouping (ADR 0012). Addresses and the other
student details (Indigenous status, disability, language and so on) come in
later migrations. Everything in this table is personal information: see
[operations.md](operations.md#protecting-personal-details-at-rest) for how an
install must protect it.

```mermaid
erDiagram
    STUDENTS["students.students"] {
        uuid id PK "Student UID (DESH0045), never changes"
        text student_identifier UK "DESH0030_02, unique ignoring case"
        text person_title "DESH0021"
        text first_given_name "DESH0010"
        text other_given_name "DESH0019"
        text family_name "DESH0009"
        date date_of_birth "DESH0002"
        text date_of_birth_accuracy "DESH0044"
        text gender "DESH0011"
        text usi UK "DESH0030_06, unique when present"
        boolean usi_exempt "reported as INDIV"
        text email_primary "DELN0009"
        text email_secondary "DELN0033"
        text home_phone "DELN0031_01"
        text mobile_phone "DELN0031_02"
        text work_phone "DELN0031_03"
        timestamptz created_at
        timestamptz updated_at
    }
    SEQUENCE["students.student_identifier_seq"] {
        bigint next "starts at 100001"
    }

    SEQUENCE ||..o{ STUDENTS : "assigns student_identifier when none is entered"
```

**What the database enforces on `students`:**

| Rule | Constraint |
|---|---|
| Student identifier: up to 10 printable characters, no leading or trailing space | `CHECK` on format |
| One student per student identifier, case ignored (BRDE00026) | Unique index on `upper(student_identifier)` |
| One student per USI (BRDG00198) | Partial unique index on `usi` |
| USI: 10 letters and digits, upper case | `CHECK (usi ~ '^[A-Z0-9]{10}$')` |
| A first given name or family name (BRDE00010) | `CHECK` |
| A first given name when there is an other given name (BRDG00226) | `CHECK` |
| Title up to 4 characters, names up to 40, emails up to 80 (BRDG00332, BRDG00333), phones up to 20 | `CHECK`s on length |
| A date of birth and its accuracy code go together (BRDG00006) | `CHECK` |
| Gender and date of birth accuracy: the standard's code sets | `CHECK (… IN (…))` with 5 and 3 values |
| Not both a USI and an exemption | `CHECK` |
| The student identifier is not the USI (BRDG00114) | `CHECK` |

- **Enforced in Go only.** The words and characters a name may not contain
  (BRDE00009, BRDE00011, BRDE00015), the email format, and a date of birth
  that is not in the future. The phone formats, a missing USI and possible
  duplicates (BRDG00199) are checks shown on the student's page, not
  refusals, because STARS only warns about them.
- **Student identifiers.** When staff leave it blank, the service takes the
  next value of `student_identifier_seq` that no student has. A failed
  insert still uses up its value, so assigned numbers can have gaps.
- **The USI's check character** is not verified here; STARS checks it
  (BRDG00197).
- **Never deleted.** Students are corrected, not removed: RTOs keep records
  of qualifications issued for 30 years.
- **Indexes:** the two unique indexes above, and
  `(lower(family_name), lower(first_given_name), id)` for the ordered list.
  Searches by part of a name scan the table, which is fine for an RTO's
  numbers of students.

## enrolments

This schema exists but is empty. When it is built, the plan is:

```mermaid
erDiagram
    ENROLMENTS["enrolments.* (planned)"] {
        uuid id PK
        uuid student_id "students record, no FK"
        uuid offering_id "catalogue offering, no FK"
    }
    STUDENTS["students.students"] {
        uuid id PK
    }
    OFFERINGS["catalogue.offerings"] {
        uuid id PK
    }

    ENROLMENTS }o..|| STUDENTS : "by UUID, through students.Service"
    ENROLMENTS }o..|| OFFERINGS : "by UUID, through catalogue.Service"
```

Enrolments will refer to students and offerings by UUID, looked up through
those modules' Go interfaces, never by joining their tables. As the
standard requires, an enrolment names an offering, not a product.

## Migrations

Migrations are SQL files embedded in the `sms` binary and applied by goose
only when someone runs `sms migrate`, never at startup (ADR 0001). The
versions applied are recorded in `public.schema_migrations`, and a session
lock stops two runs at once.

| Migration | Adds |
|---|---|
| `00001_create_module_schemas.sql` | The module schemas |
| `00002_outbox_and_audit_events.sql` | `platform.outbox` and the append-only `audit.events` |
| `00003_identity_users_sessions.sql` | Users, role assignments, sessions and OIDC login attempts |
| `00004_identity_break_glass_passkeys.sql` | Passkeys, enrolment links and passkey ceremonies |
| `00005_catalogue_training_products.sql` | Programs and subjects, and the subjects of each program |
| `00006_catalogue_offerings.sql` | One offering per program and subject, backfilled for existing products |
| `00007_students.sql` | Students, with the sequence that assigns student identifiers |

**Adding a migration:**

1. Add the next numbered file, `0000N_<what>.sql`, with `-- +goose Up` and
   `-- +goose Down` sections. Never edit a migration that has been released.
   Until then, it may change on its branch.
2. Create tables only in your module's schema. Add CHECK constraints for
   the rules the data must always meet, and comment each table and any
   non-obvious column.
3. Add or change queries in the module's `queries.sql`, then run
   `go generate ./...` and commit the generated code.
4. Update this page, including its diagrams, in the same change.
5. Run `make check`. The integration tests migrate a fresh database for each
   test. Nothing runs the down sections, and `sms` has no command for them,
   so if a down section is not trivial, run it by hand in `psql` against a
   scratch database.

## Working with the database

**Locally:**

```sh
docker compose up -d --wait db    # PostgreSQL 19 on 127.0.0.1:5432
set -a; . ./.env; set +a          # SMS_DATABASE_URL and the rest
go run ./cmd/sms migrate          # apply migrations
docker compose exec db psql -U sms -d sms
```

- **Two databases.** The development database is `sms`. Integration tests
  use `SMS_TEST_DATABASE_URL`, pointing at the `postgres` database on the
  same server. Each test creates its own throwaway database there, so tests
  never touch your development data.
- **Starting again.** `docker compose down -v` deletes all local data,
  including users and break-glass passkeys.
- **Inspecting the schema in psql:** `\dn` lists the schemas, `\dt
  catalogue.*` lists a module's tables, and `\d+ catalogue.training_products`
  shows the columns and constraints.

**In production,** see [operations](operations.md): TLS to the database
(`sslmode=verify-full`), upgrades (back up, then `sms migrate`, then start
the new version), and backups with `pg_dump --format=custom`.
