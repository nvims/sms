# 10. Program and subject offerings: one per product, created with it, linked through the program's subjects

- Status: Proposed
- Date proposed: 2026-12-23

## Context

**What the standard asks for.** The VET Information Standard 1.0.0 reports
training activity against *offerings*: "training programs and/or subjects
made available by an RTO for student enrolment". A program enrolment names
a program offering, and a subject enrolment names a subject offering. They
never name the program or subject directly. Enrolments cannot be built
until offerings exist.

**What an offering holds.** Very little. The elements in its groupings
are:

| Record | Elements |
|---|---|
| Program offering | Program offering UID (DEPR0024), Program UID (DEPR0023) |
| Subject offering | Subject offering UID (DEPR0026), Subject UID (DEPR0027), Parent program of subject offering UID (DEOF0003, any number) |

Delivery locations, dates, funding and outcomes belong to enrolments.

**The rules that shape the design.**

- **Uniqueness.** A program and training organisation cannot be used for
  different program offering UIDs (BRDG00031), and the same holds for
  subjects (BRDG00030).
- **References.** An offering must name an existing program or subject
  (BRDE00021, BRDG00342, BRDG00365, BRDG00368). Each parent must be an
  existing program offering (BRDE00023), with no duplicates (BRDG00357).
- **Matching enrolments.** A program enrolment's offering must be one of the
  parents of the subject offering that its subject enrolments use
  (BRDG00359).
- **Sent only with an enrolment.** STARS accepts a program, subject or
  offering only in the same transaction batch as an enrolment that uses it
  (STARS rules BRTS03360, BRTS04230, BRTS05080).
- **Locked once reported.** STARS refuses to void a program or subject that
  an offering refers to (BRTS03350, BRTS04220). It also refuses to void or
  reassign an offering if that would leave a reported enrolment, program,
  subject or parent program offering without one (BRTS05050–05070,
  BRTS06070–06100).

**How the SMS is installed.** CLAUDE.md says the SMS is self-hosted by
RTOs. Each install serves one RTO, connects that RTO's identity provider,
and reports as that RTO. No decision record covers hosting several RTOs in
one install.

## Decision

### One RTO per install

- **One RTO per install.** An install serves exactly one RTO. Every
  offering belongs to it, so "per program and training organisation"
  becomes "per program", and "per subject and training organisation"
  becomes "per subject".
- **The RTO's own details** (training organisation identifier, name and
  address) come with the STARS connector, as settings or a small table, in
  their own change. Offerings do not need them.
- **Hosting several RTOs in one install** would need its own decision
  record. It would add the training organisation to offerings and to much
  else.

### What is stored

- **One table, `catalogue.offerings`,** holds one row per program or
  subject the RTO offers.

| Column | Element | Rules |
|---|---|---|
| `id` | Program offering UID (DEPR0024) or Subject offering UID (DEPR0026) | A UUIDv7, created with the record and never changed |
| `product_id` | Program UID (DEPR0023) or Subject UID (DEPR0027) | References `catalogue.training_products`. **Unique** (BRDG00030, BRDG00031). Never changes |
| `created_at` | — | |

- **Created with the product.** Creating a program or subject creates its
  offering in the same transaction. Products never get deleted, so neither
  do offerings, and the link never changes. That one rule already satisfies
  most of the STARS voiding and reassignment rules for offerings.
- **Existing products** get an offering from the migration, with
  PostgreSQL's `uuidv7()`.
- **Why a separate table** and not an `offering_id` column on
  `training_products`: the offering is a separate STARS record with its own
  UID. A table also leaves room for a future change, such as one offering
  per period, or several RTOs, without renaming product columns.
- **Parent program offerings come from the program's subjects.**
  `catalogue.program_subjects` already records which subjects make up which
  programs. Because offerings are one to one with products, a subject
  offering's parents are simply the offerings of the programs that contain
  the subject. There is no second table of parents to keep in step.
  - This meets BRDE00023 and BRDG00357 by construction: each parent exists,
    and appears once.
  - It meets BRDG00359 as long as enrolments allow only subjects that belong
    to the program. The enrolments module will check that when it is built.
  - A subject in no program has an offering with no parents. That is a
    subject-only enrolment, such as a single unit leading to a statement of
    attainment.

### Locking what has been reported

The catalogue cannot know what STARS has seen until the connector exists.
It can, however, refuse the changes STARS would refuse once enrolments
refer to an offering:

- **Removing a subject from a program** removes a parent from the subject
  offering. If an enrolment uses that combination, STARS would refuse it
  (BRTS06070), and BRDG00359 would fail for the enrolment.
  - `RemoveSubject` will fail with a clear message while any enrolment uses
    the program offering and subject offering together.
  - Until enrolments exist, nothing refers to an offering, so the check
    always passes. It will be built with enrolments, through an interface
    the catalogue defines and the enrolments module implements, so that the
    catalogue does not depend on enrolments.
- **Deactivating a product** stays allowed. It stops new enrolments but
  changes nothing STARS has seen.
- **Reference numbers and kinds already never change** (ADR 0009).

### Interface, pages and JSON

- **The module's public interface.**
  - `Product` gains `OfferingID`.
  - `Service.Offering(ctx, offeringID)` returns the offering's product and
    parent program offering IDs.
  - `Service.OfferingForProduct(ctx, productID)` does the reverse.
  - Enrolments and the STARS connector use these, and store offering IDs,
    never product IDs, wherever the standard names an offering.
- **Pages.** The product page shows the offering UID, under a "For STARS"
  heading together with the product UID. Staff need these to match records
  in STARS. There is no separate offering page or form, because there is
  nothing to edit.
- **JSON.** The product gains `offering_id`. The detail lists the
  subject's parent program offerings as `parent_offering_ids`. No new
  routes are needed.
- **Audit.** Creating an offering is part of creating its product: the
  existing `record.created` event gains `offering_id` in its fields. Nothing
  else about offerings changes, so nothing else is audited.

## Alternatives considered

- **Offerings created only when the first student enrols.** That saves
  rows, but the first enrolment would then write to another module's tables
  in its transaction. Or it would need a call into the catalogue that
  creates records as a side effect of a read. Creating the offering with the
  product is simpler, and costs one row per product.
- **A table of parent program offerings, separate from `program_subjects`.**
  It would describe the same links twice, and the two could drift apart.
  With one offering per product, they are the same thing.
- **Offerings with dates, locations or intakes** (a "March intake of
  BSB50120"). The standard allows only one offering per program per RTO, so
  intakes cannot be separate offerings. Intakes, classes and timetables
  belong to enrolments or a future scheduling module.
- **Offering UID as a column on `training_products`.** It is simpler today,
  but it ties the product row to one way of offering it. See "Why a separate
  table" above.
- **Several RTOs in one install now.** Nothing asks for it yet, and it
  would affect sign-in, roles, every table and reporting. It is left to a
  future decision record.

## Consequences

- **Enrolments can be built next.** They refer to offering IDs, and the
  enrolments module checks that a subject enrolment's subject belongs to
  its program.
- **The STARS connector** can send each enrolment with the offerings,
  program and subject it uses, from the catalogue's interface, as BRTS03360,
  BRTS04230 and BRTS05080 require.
- **Removing a subject from a program** will be blocked once enrolments
  use it. Staff will need to fix the enrolments first.
- **One RTO per install** becomes an explicit assumption. Changing it later
  needs its own decision record and a migration.
