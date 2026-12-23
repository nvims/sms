# 9. The catalogue of training products: programs and subjects, as the VET Information Standard defines them

- Status: Accepted (2026-12-23)
- Date proposed: 2026-12-23
- Decided by the maintainer: manual entry first, with training.gov.au
  later; qualifications, skill sets and units of competency; a new
  `catalogue_manager` role; pages and a JSON API in one change; model it on
  the VET Information Standard and apply its business rules. The rest is
  proposed here.

## Context

**Why now.** Enrolments, and later STARS reporting, need to refer to the
training products an RTO offers. The `catalogue` module and its schema
existed only as placeholders.

**The standard.** The VET Information Standard, Release 1.0.0, defines
what is reported to NCVER through STARS, including its data elements and
business rules. Element IDs (`DEPR....`) and rule IDs (`BRD.....`) below
refer to that release.
- **Programs and subjects.** It has no qualification, skill set or unit
  "kind". A **program** is a qualification, accredited course, skill set or
  other program, told apart by *Program type*. A **subject** is a unit of
  competency, accredited unit or module.
- **Programs and subjects are reported separately.** The standard links them
  only through offerings: a subject offering names its parent program
  offerings. Whether a subject is core or elective is not reported.
- **training.gov.au supplies the rest.** Many elements and rules apply only
  when the reference number is not on training.gov.au. In that case STARS
  takes the values from the national register.

**Where the data could come from.** An RTO offers only some of what
training.gov.au publishes. CLAUDE.md requires integrations such as
training.gov.au to sit behind interfaces in their own packages, and core
modules must not depend on a specific product.

## Decision

### What is stored

- **One table of programs and subjects.** `catalogue.training_products`
  has one row for each.

| Column | Element | Rules |
|---|---|---|
| `id` | Program UID (DEPR0023) or Subject UID (DEPR0027) | A UUIDv7, created with the record and never changed, as CLAUDE.md requires |
| `kind` | — | `program` or `subject`. Never changes |
| `reference_number` | Program or subject reference number (DEPR0011) | 1–25 letters and digits, kept as entered. Unique across programs and subjects, case ignored. Required (BRDG00044, BRDE00016). Never changes |
| `name` | Program or subject name (DEPR0009) | 1–100 characters, white space collapsed |
| `program_type` | Program type (DEPR0015) | Programs only. 6 values |
| `level_of_education` | Program level of education (DEPR0003) | Programs only. The 19 ASCED values |
| `nominal_hours` | Nominal hours (DEPR0005) | Whole hours, 0 allowed. Required for a program (BRDG00026). At most 6000 for a program (BRDG00089) and 1500 for a subject (BRDG00025) |
| `field_of_education` | Program (DEPR0004) or subject (DEPR0002) field of education code | 4 digits for a program (BRDE00036), 6 for a subject (BRDE00035) |
| `occupation_identifier` | Occupation identifier (DEPR0001) | Programs only. An OSCA code of up to 6 digits, `GEN19`, `GEN20` or `NONVET` (BRDE00014) |
| `vocational` | Vocational education indicator (DEPR0022) | Yes, no, or not recorded |
| `active` | — | Whether the RTO still offers it |

- **Not recorded is allowed** for every field except the reference number,
  the name and a program's nominal hours. When the reference number is on
  training.gov.au, STARS takes the other values from there.
- **The database holds the same limits** as CHECK constraints: allowed
  values, formats, ranges, and which columns apply to programs only. That
  way a bad row cannot get in by another path.
- **Code values are our own short names** (for example `nat_accredited_qual`
  and `cert_iv`), each mapped one to one to the standard's values. The STARS
  connector will translate them into the STARS API's codes. They are kept
  separate so that the database does not change when the API's
  representation does.
- **Never deleted.** Products are only deactivated. Enrolments and reports
  will refer to them, and the standard blocks voiding a record that other
  records refer to. A different reference number is a different product,
  which is why the reference number and kind cannot be edited.
- **Subjects of a program.** `catalogue.program_subjects` records which
  subjects make up a program, with `core` (false means elective). This is
  for the RTO's own use, such as enrolling a student in a program's
  subjects. It is not reported. Program and subject offerings, which are
  what STARS links, are a later change with their own decision record.

### Business rules

The rules are applied in Go when a product is saved. Each message names the
rule, for example "(rule BRDG00089)". They are applied to the whole
product, not just the fields that changed, so rules between fields always
hold.

- **Enforced: a product that breaks one is not saved.**
  - Formats, ranges and required fields, as in the table above.
  - BRDG00028: a vocational program cannot have the occupation `NONVET`.
  - BRDG00099: a program that is not vocational must have the occupation
    `NONVET`, when one is recorded.
  - BRDG00086: an *other program* must have one of these levels: Year 10, 11
    or 12, other non-award, statement of attainment, bridging and enabling,
    or education not elsewhere classified. The rule's text says "other
    course", but the Program type code set calls it "Other program". We
    read them as the same value.
  - BRDG00087: a *higher-level qualification (self-accrediting authority)*
    must have one of these levels: diploma, advanced diploma, associate
    degree, vocational degree, bachelor degree (pass or honours), graduate
    certificate or graduate diploma.
  - BRDG00088: a program at a certificate, diploma, degree, graduate or
    Year 10–12 level must be vocational, when the indicator is recorded.
  - The program-only fields cannot be set on a subject.
  - Uniqueness rules for reference numbers, including those that stop a
    program and a subject sharing one, hold because the reference number is
    unique across both.
- **Warnings: shown on the product, but not blocking.**
  - BRDG00090: a program has 3000 nominal hours or more.
  - BRDG00098: a higher-level qualification is not vocational.
  - BRDQ00012 (data quality): a subject has more than 400 nominal hours.
- **Needed unless the reference number is on training.gov.au: listed on the
  product page as things to check.**
  - For programs: BRDG00045 (program type), BRDG00085 (level of
    education), BRDG00084 (field of education), BRDG00029 (occupation) and
    BRDG00091 (vocational indicator).
  - For subjects: BRDG00167 (field of education) and BRDG00168 (vocational
    indicator).
  - For a subject's nominal hours, BRDG00027, the exemption is NCVER's list
    of agreed hours instead.
  - Without a training.gov.au lookup, the catalogue cannot tell which of
    these apply, so it lists them and lets staff judge.
- **Stricter than the standard: a name is always required.** BRDG00038
  allows a blank name when training.gov.au has one, but staff need the name
  to recognise the product.
- **Not checked yet: these need reference data or training.gov.au.**
  - Whether a code is on the published ASCED field of education list, the
    OSCA occupation list or NCVER's agreed-hours list. The rules check the
    format only (BRDE00014, BRDE00035, BRDE00036, BRDG00366, BRDG00367).
  - Whether the RTO has the product on its scope of registration
    (BRDG00093, BRDG00169).
  - Rules about the RTO's own listing and about offerings (for example
    BRDG00030, BRDG00031, BRDG00097). These belong to the offerings change.
- **Checks are not stored.** `catalogue.Checks(product)` works them out
  each time, so they change if a rule changes.

### The module's public interface

- **The interface.** `catalogue.Service` offers `List`, `Get`,
  `ByReferenceNumber`, `Create`, `Update`, `SetSubject` and
  `RemoveSubject`.
  - `Get` returns the product with its subjects, or the programs it belongs
    to, and its checks.
  - `Update` replaces every detail.
- **For other modules.** They use `ByReferenceNumber` and `Get`, and store a
  product's `ID`, never its reference number.
- **Errors.** Input errors come back as `*ValidationError`, with messages
  for each field written for the person entering the data. `ErrNotFound`
  and `ErrReferenceNumTaken` are the other expected errors.
- **No dependency on identity.** The catalogue does not import the
  identity module. `cmd/sms` passes in two functions from identity's public
  interface: who is viewing a page (`identity.Viewer`), and the actor for
  audit events.

### training.gov.au later, behind an interface

- **The interface.** `catalogue.ProductSource`
  (`LookupProduct(ctx, referenceNumber)`) names what a register lookup must
  provide.
- **The implementation** will live in its own integration package, with its
  own decision record (API, authentication, caching, failure handling).
  With it, the "needed unless listed" checks can be resolved, and the form
  can be filled in from the register.

### Permissions and roles

- **Two permissions.** `catalogue:read` for the list, search and product
  pages and their JSON. `catalogue:manage` for adding and changing products
  and a program's subjects.
- **Which roles grant them.** The new `catalogue_manager` role grants both,
  and `administrator` gains both.
- **Where they are defined.** The permission strings are spelt out in
  `identity/roles.go`, so identity does not import the catalogue.
- **A guard test.** A test fails if any route or navigation link needs a
  permission that no role grants.
- **Other staff roles** (trainers, student services) will get
  `catalogue:read` when those roles are created.

### Pages and JSON

- **Pages under `/catalogue`.**
  - A list, with search by reference number or name, a filter for programs
    or subjects, and an option to include products no longer offered.
  - Adding is two steps: choose program or subject, then fill in a form
    that shows only that kind's fields. Code sets are drop-down lists with
    the standard's labels.
  - A product page shows the details, the checks before reporting, and
    either a program's subjects (with a form to add or remove them) or the
    programs a subject belongs to.
- **How the pages behave.**
  - They use the shared layout and work without JavaScript.
  - A saved form answers `303 See Other`. A form with problems is shown
    again with `422`, an error summary, `aria-invalid` on each field that
    has a problem, and the values as typed.
  - Buttons and links to change things are shown only to viewers with
    `catalogue:manage`. The routes enforce the permission regardless.
- **JSON under `/api/catalogue/products`, with the same rules.**
  - Field names follow the standard's element names.
  - `PUT` replaces a product's details: leaving out a field clears it.
  - The detail includes `checks` (`rule`, `severity`, `field`, `message`).
  - Problems come back as `422` with a `ValidationError` body
    (`{error, fields: {name: message}}`), a schema other modules can reuse.
- **Search.** The query is matched case-insensitively anywhere in the
  reference number or name, with `%`, `_` and `\` taken literally. At most
  500 results come back, with `truncated` set when more matched.
- **Shared layout additions.** The layout gains table, form, error-summary
  and `.visually-hidden` styles, and `web.Viewer` gains an exported `Can`
  method. Pages use it to decide what to show.

### Audit

- **Changes.** `record.created`, and `record.changed` with the changed
  field names, are written to the outbox in the same transaction as the
  change.
  - Changes to a program's subjects carry `subject_added`,
    `subject_changed` or `subject_removed`.
  - A save that changes nothing records nothing.
- **Views.** Showing a product's page or JSON detail records
  `record.viewed`, as CLAUDE.md requires for record views. Lists and
  searches are not recorded. Catalogue entries hold no personal details.

## Alternatives considered

- **Qualification, unit and skill set as kinds.** The first draft of this
  change did this. It does not match the standard: a skill set is a program
  type, and accredited courses and their modules would need more kinds.
  Programs and subjects map straight onto STARS.
- **Make the "needed unless listed" rules required.** Staff would have to
  re-type data that training.gov.au already has, and get it exactly right.
  Listing them as checks keeps that work optional until the lookup exists.
- **Rules only in the database.** CHECK constraints hold formats and
  ranges, but messages that name the rule and the field come from Go. The
  database repeats the limits as a backstop.
- **Store the STARS API codes directly.** The API's representation could
  change without the standard changing. Mapping in the connector keeps that
  in one place.
- **Model offerings now.** An offering belongs to the RTO's delivery of a
  product, and its rules (one per product per RTO, voiding while
  referenced) involve STARS identifiers. That is enough for its own record.
- **Import from training.gov.au now.** This was the maintainer's call: it
  is a larger change, and needs its own decision on the external API.
- **A delete operation.** It would break references from enrolments and
  reports. Deactivating covers "we no longer offer this".
- **Editable reference numbers.** A changed reference number is, nationally,
  a different product. Allowing edits would silently re-point every
  enrolment to it.
- **Catalogue permissions declared in the catalogue package and imported by
  identity.** That makes identity depend on every module that has
  permissions. Spelling them out in `roles.go`, with the guard test, keeps
  the dependency running one way.

## Consequences

- **Enrolments can refer to a program or subject by its UUID,** which is
  the UID STARS needs, through the catalogue's public interface.
- **The STARS connector needs a mapping** from our code values to the STARS
  API's codes.
- **Some rules wait for reference data or training.gov.au.** Until then,
  staff are told what to check.
- **A new release of the standard may change rules or code sets.** Rule IDs
  in messages and tests make each one easy to find.
- **Offerings, and the rules that go with them, are the next step** before
  enrolments can be reported.
- **New staff roles must decide whether they get `catalogue:read`.**
