# 10. Program and subject offerings: one per product, created with it, linked through the program's subjects

- Status: Accepted (2026-12-23)
- Date proposed: 2026-12-23
- Decided by the maintainer: one RTO per install (ADR 0011). A default
  offering is created automatically for each program and subject. Room is
  left for more than one per product later, such as intakes, as children
  of the one offering STARS sees (option A below). An offering is sent to
  STARS only in the same batch as the first enrolment that refers to it.
  The rest is proposed here.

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

**Offerings do not vary by intake, location or funding.** Every element
that does is in the enrolment groupings, not the offering groupings:
- delivery location UID, training venue and learning delivery: subject
  enrolment;
- financial category and type, payment contribution type: program and
  subject enrolments;
- scheduled start date: subject enrolment; scheduled completion date:
  program and subject enrolments.

The standard's glossary defines an offering only as training "made
available by an RTO for student enrolment". With BRDG00030 and BRDG00031,
a second offering of the same program or subject would be rejected by
STARS.

**How the SMS is installed.** ADR 0011: each install serves one RTO.

## Decision

### One offering per product, as STARS sees it

- **Because each install serves one RTO** (ADR 0011), "per program and
  training organisation" becomes "per program", and the same for
  subjects.

### What is stored

- **One table, `catalogue.offerings`,** holds one row per program or
  subject the RTO offers.

| Column | Element | Rules |
|---|---|---|
| `id` | Program offering UID (DEPR0024) or Subject offering UID (DEPR0026) | A UUIDv7, created with the record and never changed |
| `product_id` | Program UID (DEPR0023) or Subject UID (DEPR0027) | References `catalogue.training_products`. **Unique** (BRDG00030, BRDG00031). Never changes |
| `created_at` | — | |

- **The default offering.** The one offering per product is what STARS
  sees.
- **More per product later, as children of the offering (option A).** If
  intakes, classes or cohorts are needed (a "March 2027 intake of
  BSB50120"), they become a child table of `catalogue.offerings`: one
  offering to many intakes. Enrolments in any intake are reported to STARS
  under the one offering UID, and STARS never sees intakes. The unique
  `product_id` stays.

- **Created with the product.** Creating a program or subject creates its
  offering in the same transaction. Products never get deleted, so neither
  do offerings, and the link never changes. That one rule already satisfies
  most of the STARS voiding and reassignment rules for offerings.
- **Existing products** get an offering from the migration, with
  PostgreSQL's `uuidv7()`.
- **Why a separate table** and not an `offering_id` column on
  `training_products`: the offering is a separate STARS record with its own
  UID, and intakes will hang off it.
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

### Sending offerings to STARS

- **Only with the first enrolment that refers to it.** An offering is sent
  in the same transaction batch as the first enrolment that refers to it,
  together with the program or subject, if that has not been sent yet
  (BRTS03360, BRTS04230, BRTS05080). Later enrolments refer to it as
  previously submitted (BRDG00349, BRDG00350).
- **Unused offerings are never sent.** STARS would reject an offering
  that no enrolment refers to.
- **The connector keeps track** of what it has sent. That state belongs to
  the connector and its own decision record, not to the catalogue.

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
  - `Detail` (what `Get` returns) gains `OfferingID` and, for a subject,
    `ParentOfferingIDs`.
  - `Service.Offering(ctx, offeringID)` returns the offering's product and
    parent program offering IDs.
  - `Service.OfferingForProduct(ctx, productID)` does the reverse.
  - Enrolments and the STARS connector use these, and store offering IDs,
    never product IDs, wherever the standard names an offering.
- **Pages.** The product page shows the offering UID, under a "For STARS"
  heading together with the product UID. Staff need these to match records
  in STARS. There is no separate offering page or form, because there is
  nothing to edit.
- **JSON.** The detail gains `offering_id`, and, for a subject, its parent
  program offerings as `parent_offering_ids`. No new routes are needed.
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
- **B: several offerings per product, one marked as the one STARS sees.**
  Two meanings of "offering" in one table, and easy to report the wrong
  one.
- **C: several offerings per product, each sent to STARS.** STARS rejects
  the second offering of any program or subject (BRDG00030, BRDG00031).
- **Offering UID as a column on `training_products`.** It is simpler today,
  but it ties the product row to one way of offering it. See "Why a separate
  table" above.

## Consequences

- **Enrolments can be built next.** They refer to offering IDs, and the
  enrolments module checks that a subject enrolment's subject belongs to
  its program.
- **The STARS connector** can send each enrolment with the offerings,
  program and subject it uses, from the catalogue's interface, as BRTS03360,
  BRTS04230 and BRTS05080 require.
- **Removing a subject from a program** will be blocked once enrolments
  use it. Staff will need to fix the enrolments first.
- **Intakes can be added later** as children of the offering, without
  changing what STARS sees.
