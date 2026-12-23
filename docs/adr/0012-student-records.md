# 12. Student records: identity and contact details first, separate read and edit roles, every view audited

- Status: Accepted (2026-12-23)
- Date proposed: 2026-12-23
- Decided by the maintainer:
  - The first slice holds identity and contact details. Addresses come
    next, then the other student details (Indigenous status, disability,
    language and so on).
  - Separate read and edit roles.
  - Sensitive details (Indigenous status, disability) will need their own
    permission when they are added.
  - Personal details are protected at rest by the install's disk or volume
    encryption, not by encryption in the application.

  The rest is proposed here.

## Context

The VET Information Standard 1.0.0 (the standard) defines a **Student**
grouping of about 20 elements and a **student location** grouping that holds
three addresses (permanent, term and postal), with phone numbers and email
addresses. STARS takes a student only in the same transaction batch as an
enrolment, and checks it against dozens of rules (STARS Rule Catalogue R9).

Student records are personal information under the Privacy Act 1988, and
some elements are sensitive information: Indigenous status and disability.
CLAUDE.md requires every record view and change to be logged as a security
event, without personal details in logs, and synthetic data only in tests
and seeds.

The elements of this slice, with their rules:

| Element | ID | Rules applied |
| --- | --- | --- |
| Student UID | DESH0045 | Created with the record, never changed (BRDG00369) |
| Student identifier | DESH0030_02 | Mandatory (BRDG00113); up to 10 characters; one per student, never reused for another (BRDE00026); not the same as the USI (BRDG00114) |
| Person title | DESH0021 | Up to 4 characters |
| First given name | DESH0010 | Up to 40; no 'deceased', 'N/A', 'NULL', 'do not mail', 'do not use', %, @, #, $, * (BRDE00011); required when other given name is given (BRDG00226) |
| Other given name | DESH0019 | Up to 40; same words and characters (BRDE00015) |
| Family name | DESH0009 | Up to 40; same words and characters (BRDE00009); a first given name or family name is required (BRDE00010) |
| Date of birth | DESH0002 | A date, not in the future |
| Date of birth accuracy code | DESH0044 | Year month day, year month only, or year only; required with a date of birth (BRDG00006) |
| Gender | DESH0011 | I use a different term, female/woman, male/man, non-binary, prefer not to answer |
| Unique student identifier | DESH0030_06 | 10 characters, or INDIV for an individual exemption (BRDG00197); one student per USI in the RTO (BRDG00198) |
| USI exemption indicator | DESH0043 | Yes when INDIV is reported |
| Email address primary and secondary | DELN0009, DELN0033 | Up to 80 characters (BRDG00332, BRDG00333) |
| Home, mobile and work telephone number | DELN0031_01, _02, _03 | Up to 20 characters; Australian formats; STARS warns, it does not refuse (BRDE00012, BRDE00013, BRDE00032) |

## Decision

### The record

- **One table, `students.students`,** owned by the students module. Its
  `id` is the Student UID: a UUIDv7 created with the record and never
  changed.
- **The student identifier** is assigned from a sequence (100001, 100002
  and so on) when none is entered, so a new RTO need not invent numbers.
  An RTO moving from another system can enter its existing numbers.
  Uniqueness ignores case. It can be corrected for now; once the STARS
  connector exists, it is locked after the student is first reported,
  because the standard says it must stay the same.
- **The USI is stored with an exemption flag,** not as the literal `INDIV`.
  A student either has a USI, has an individual exemption, or has neither
  yet. The connector reports an exemption as `INDIV` with the USI
  exemption indicator set to yes. Ticking the exemption confirms that staff
  have sighted the Registrar's exemption letter, as the standard requires.
- **The USI's check character is not verified.** The USI Registry gives
  its check-character algorithm only on request, so the SMS checks the
  format (10 letters or digits) and STARS checks the check character
  (BRDG00197). The check can be added once the algorithm is obtained, and
  verification with the USI Registry's own service is a later integration.
- **Rules that would make STARS refuse the record are enforced on save.**
  STARS warnings and data quality rules are shown as checks on the
  student's page instead, so a record can still be saved:
  - phone numbers in a format STARS will warn about;
  - no USI recorded yet, which is needed before a certificate is issued
    (BRDG00196);
  - another student with the same names, gender and date of birth, a
    likely duplicate (BRDG00199).
- **Students are never deleted.** RTOs must keep records of
  qualifications issued for 30 years. Corrections are changes, and are
  audited.

### Access

| Role | Permissions |
| --- | --- |
| `student_viewer` | `students:read` |
| `student_officer` | `students:read`, `students:manage` |
| `administrator` | both, as well as its other permissions |

- `students:read` lets a role see the list and every student's details in
  this slice. `students:manage` lets it add and change students.
- **Sensitive details will need `students:sensitive:read`,** granted to
  student officers and administrators but never to the viewer role, when
  Indigenous status and disability are added. Showing them will be audited
  as a separate event. Nothing in this slice is sensitive information, so
  the permission is not created yet.

### Auditing and privacy

- **Every view of one student is audited** (`record.viewed`, record type
  `student`): the student's page, its edit form and the JSON record.
- **Every list or search is audited** as one `record.viewed` event per
  request, with no record ID. The search text is not stored, because it
  may be a name. A list shows names and student identifiers only, never a
  date of birth, USI or contact details.
- **Creates and changes are audited through the outbox** in the same
  transaction (ADR 0003), naming the fields changed and never their values.
- **Nothing personal is logged.** Logs carry the student's UUID at most.
- **No caching.** Pages are already sent with `Cache-Control: no-store`;
  every other response now gets it by default too, so JSON with personal
  details is not kept by browsers or proxies.

### Protection at rest

The SMS relies on the install's disk or volume encryption, and on
PostgreSQL being reachable only from the SMS. `docs/operations.md` makes
this a requirement of every install. The application does not encrypt
columns itself: there are no application keys to lose or rotate, and the
USI stays searchable and unique in SQL. Backups must be encrypted as well.

## Alternatives considered

- **All student elements at once.** One very large change, hard to review,
  with sensitive details and three addresses arriving before the
  permissions and audit pattern are settled. Rejected for slices.
- **One student role.** Simpler, but trainers and support staff who only
  need to look students up would be able to change their records. The
  maintainer chose separate roles.
- **Encrypting the USI in the application** (AES-GCM, key from
  configuration). It protects against someone who can read the database
  but not the configuration, which is rare in a single-host install. It
  needs a key-rotation plan and a keyed hash for uniqueness and search.
  Rejected for now; disk encryption is required instead.
- **Storing `INDIV` in the USI column.** Mixes a code with an identifier,
  and makes the uniqueness rule need an exception. Rejected for a flag.
- **Auditing one event per student shown in a list.** Up to 200 events per
  search, for names that do not include the more private details. Rejected
  for one event per list.

## Consequences

- Staff can add and find students, and the enrolments module can refer to
  a student by its UUID through the students module's public interface.
- The STARS connector will map the stored codes to STARS's values (for
  example gender and date of birth accuracy), and report the exemption as
  `INDIV`.
- Install guides must cover disk and backup encryption.
- Later slices: addresses (permanent, term and postal), then the other
  student details with `students:sensitive:read`, the deceased indicator and
  survey availability. Then locking the student identifier once reported,
  USI verification, and the USI check character.
