# 9. The catalogue of training products: entered by staff, with units, behind its own role

- Status: Proposed
- Date proposed: 2026-12-23
- Decided by the maintainer: manual entry first, with training.gov.au
  later; qualifications, units of competency and skill sets (not accredited
  courses yet); a new `catalogue_manager` role; pages and a JSON API in one
  change. The rest is proposed here.

## Context

**Why now.** Enrolments, and later STARS reporting, need to refer to the
training products an RTO offers. The `catalogue` module and its schema
existed only as placeholders.

**Where the data could come from.** Products are published nationally on
training.gov.au, but an RTO offers only some of them. CLAUDE.md requires
integrations such as training.gov.au to sit behind interfaces in their own
packages, and core modules must not depend on a specific product.

**What hasn't been checked.** The VET Information Standard 1.0.0 defines the
elements reported to NCVER. Its website could not be reached while this
record was written, so this design does not claim to match its element
names, formats or code sets.

## Decision

### What is stored

- **One table of products.** `catalogue.training_products` has one row per
  product.
  - **`id`.** A UUIDv7, created with the record and never changed, as
    CLAUDE.md requires for STARS.
  - **`code`.** The national code: 3 to 12 upper-case letters and digits,
    unique, and it never changes. Input is trimmed and upper-cased first.
  - **`title`.** 1 to 200 characters, with runs of white space collapsed.
  - **`kind`.** `qualification`, `unit` or `skill_set`, and it never
    changes.
  - **`active`.** Whether the RTO still offers the product.
- **Never deleted.** Products are only deactivated. Enrolments and reports
  will refer to them, and a deleted product would break those links. A
  different code is a different product, which is why code and kind cannot
  be edited.
- **Units of a product.** `catalogue.product_units` records which units
  make up a qualification or skill set, with `core` (false means elective).
  - **Skill sets.** Every unit of a skill set is core.
  - **Kinds are checked in Go,** inside the transaction: the product must be
    a qualification or skill set, and the unit must be a unit. A database
    trigger was not used, to keep the rules in one place.
- **Deliberately left out until they can be checked against the
  standard:** nominal hours, field of education, occupation codes and the
  national status of a product (current, superseded and so on). Mapping the
  catalogue to the standard's reportable elements is part of the STARS work.
  It will add columns through migrations, with a decision record if the
  mapping is not obvious.

### The module's public interface

- **The interface.** `catalogue.Service` offers `List`, `Get`, `ByCode`,
  `Create`, `Update`, `SetUnit` and `RemoveUnit`.
- **For other modules.** They use `ByCode` and `Get`, and store a product's
  `ID`, never its code.
- **Errors.** Input errors come back as `*ValidationError`, with messages
  for each field written for the person entering the data. `ErrNotFound`
  and `ErrCodeTaken` are the other expected errors.
- **No dependency on identity.** The catalogue does not import the
  identity module. `cmd/sms` passes in two functions from identity's public
  interface: who is viewing a page (`identity.Viewer`), and the actor for
  audit events.

### training.gov.au later, behind an interface

- **The interface.** `catalogue.ProductSource`
  (`LookupProduct(ctx, code)`) names what a register lookup must provide.
- **The implementation** will live in its own integration package, with its
  own decision record (API, authentication, caching, failure handling).
  Until then, staff type the code and title.

### Permissions and roles

- **Two permissions.** `catalogue:read` for the list, search and product
  pages and their JSON. `catalogue:manage` for adding and changing products
  and their units.
- **Which roles grant them.** The new `catalogue_manager` role grants both,
  and `administrator` gains both.
- **Where they are defined.** The permission strings are spelt out in
  `identity/roles.go`, so identity does not import the catalogue.
- **A guard test.** A test fails if any route or navigation link needs a
  permission that no role grants.
- **Other staff roles** (trainers, student services) will get
  `catalogue:read` when those roles are created.

### Pages and JSON

- **Pages** under `/catalogue`:
  - a list with search by code or title, a kind filter and an "include ones
    no longer offered" option;
  - a product page showing its units, or for a unit, what it is part of;
  - forms to add a product, change one, and add or remove units.
- **How the pages behave.**
  - They use the shared layout and work without JavaScript.
  - A saved form answers `303 See Other`. A form with problems is shown
    again with `422`, an error summary, and `aria-invalid` on each field
    that has a problem.
  - Buttons and links to change things are shown only to viewers with
    `catalogue:manage`. The routes enforce the permission regardless.
- **JSON** under `/api/catalogue/products`, with the same rules. Problems
  come back as `422` with a `ValidationError` body
  (`{error, fields: {name: message}}`), a schema other modules can reuse.
- **Search.** The query is matched case-insensitively anywhere in the code
  or title, with `%`, `_` and `\` taken literally. At most 500 results come
  back, with `truncated` set when more matched.
- **Shared layout additions.** The layout gains table, form, error-summary
  and `.visually-hidden` styles, and `web.Viewer` gains an exported `Can`
  method. Pages use it to decide what to show.

### Audit

- **Changes.** `record.created`, and `record.changed` with the changed
  field names, are written to the outbox in the same transaction as the
  change. Unit changes carry `unit_added`, `unit_changed` or
  `unit_removed`. A save that changes nothing records nothing.
- **Views.** Showing a product's page or JSON detail records
  `record.viewed`, as CLAUDE.md requires for record views. Lists and
  searches are not recorded, and neither are they for other modules yet.
  Catalogue entries hold no personal details.

## Alternatives considered

- **Import from training.gov.au now.** This was the maintainer's call: it
  is a larger change, and needs its own decision on the external API.
- **One generic table of products and children, with any kind containing
  any other.** It is more flexible (accredited courses and their modules
  could fit), but the rules are what matter, and they differ by kind. When
  accredited courses come, they will probably need their own kind and rules.
- **A delete operation.** It would break references from enrolments and
  reports. Deactivating covers "we no longer offer this".
- **Editable codes.** A changed code is, nationally, a different product.
  Allowing edits would silently re-point every enrolment to it.
- **Catalogue permissions declared in the catalogue package and imported by
  identity.** That makes identity depend on every module that has
  permissions. Spelling them out in `roles.go`, with the guard test, keeps
  the dependency running one way.
- **Recording list and search views.** Catalogue data is not personal, and
  recording every search would bury the views that matter.

## Consequences

- **Enrolments can refer to a product by its UUID** through the catalogue's
  public interface.
- **The mapping to the VET Information Standard is still open.** When the
  standard can be checked, more columns may be needed, and they may need
  values for products that already exist.
- **Accredited courses and their modules are not supported yet.**
- **New staff roles must decide whether they get `catalogue:read`.**
- **The `ValidationError` schema and the form styles** are available for
  other modules' pages.
