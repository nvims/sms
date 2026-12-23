package students

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/platform/outbox"
	"github.com/nvims/sms/internal/platform/web"
	"github.com/nvims/sms/internal/students/internal/studentsdb"
)

// source names this module in audit events.
const source = "students"

// recordType names students in audit events.
const recordType = "student"

// reasonList marks the audit event of a list or search of students, which
// names no one student.
const reasonList = "student_list"

// uniqueViolation is PostgreSQL's SQLSTATE for a duplicate key.
const uniqueViolation = "23505"

// The unique indexes, to tell which value is taken.
const (
	identifierIndex = "students_student_identifier_key"
	usiIndex        = "students_usi_key"
)

// identifierAttempts is how many sequence values Create tries before giving
// up, when staff have entered numbers the sequence would also produce.
const identifierAttempts = 100

// Auditor records security events straight away. *audit.Recorder satisfies
// it. Changes are audited through the outbox instead, in their own
// transaction.
type Auditor interface {
	Record(ctx context.Context, e audit.Event) error
}

// Options configure the students service. The functions come from the
// identity module, wired in cmd/sms, so this module does not depend on it.
type Options struct {
	// Pages renders the module's pages in the shared layout.
	Pages *web.Renderer
	// Viewer describes the signed-in user for the page layout.
	Viewer func(ctx context.Context) *web.Viewer
	// Actor is the signed-in user's ID for audit events; uuid.Nil if none.
	Actor func(ctx context.Context) uuid.UUID
	// Now is the current time; time.Now if nil.
	Now func() time.Time
}

// Service is the students module's public interface. It also implements
// the student operations of the generated API server.
type Service struct {
	pool    *pgxpool.Pool
	q       *studentsdb.Queries
	auditor Auditor
	log     *slog.Logger
	opts    Options
	pages   pages
}

// New returns the students service.
func New(pool *pgxpool.Pool, auditor Auditor, log *slog.Logger, opts Options) *Service {
	if opts.Pages == nil {
		opts.Pages = web.MustNew(web.Options{SignOutURL: "/auth/logout"})
	}

	if opts.Viewer == nil {
		opts.Viewer = func(context.Context) *web.Viewer { return nil }
	}

	if opts.Actor == nil {
		opts.Actor = func(context.Context) uuid.UUID { return uuid.Nil }
	}

	if opts.Now == nil {
		opts.Now = time.Now
	}

	s := &Service{auditor: auditor, log: log, opts: opts, pages: newPages(opts.Pages)}
	if pool != nil {
		s.pool, s.q = pool, studentsdb.New(pool)
	}

	return s
}

// List returns the students matching f, ordered by family name then first
// given name, and whether more than MaxListed matched. It does not audit
// the list: handlers that show it to someone call recordListed.
func (s *Service) List(ctx context.Context, f Filter) ([]Student, bool, error) {
	query := normaliseText(f.Query)
	if len([]rune(query)) > maxQuery {
		return nil, false, &ValidationError{Fields: map[string]string{"q": fmt.Sprintf("Search for at most %d characters.", maxQuery)}}
	}

	params := studentsdb.ListStudentsParams{MaxRows: MaxListed + 1}
	if query != "" {
		params.Pattern = text(likePattern(query))
		params.Usi = text(NormaliseUSI(query))
	}

	rows, err := s.q.ListStudents(ctx, params)
	if err != nil {
		return nil, false, fmt.Errorf("list students: %w", err)
	}

	truncated := len(rows) > MaxListed
	if truncated {
		rows = rows[:MaxListed]
	}

	out := make([]Student, len(rows))
	for i, r := range rows {
		out[i] = student(r)
	}

	return out, truncated, nil
}

// Get returns a student with the checks on their data, including other
// students who may be the same person. It does not audit the view:
// handlers that show the record to someone call recordViewed.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Detail, error) {
	row, err := s.q.GetStudent(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Detail{}, ErrNotFound
	}

	if err != nil {
		return Detail{}, fmt.Errorf("get student: %w", err)
	}

	d := Detail{Student: student(row)}
	d.Checks = Checks(d.Student)

	if d.DateOfBirth != nil {
		dups, err := s.q.ListPossibleDuplicates(ctx, studentsdb.ListPossibleDuplicatesParams{
			ID: id, FirstGivenName: d.FirstGivenName, OtherGivenName: d.OtherGivenName, FamilyName: d.FamilyName,
			Gender: text(d.Gender), DateOfBirth: date(d.DateOfBirth),
		})
		if err != nil {
			return Detail{}, fmt.Errorf("list possible duplicates: %w", err)
		}

		if len(dups) > 0 {
			c := Check{
				Rule: "BRDG00199", Severity: SeverityWarning, Field: fieldFamilyName,
				Message: "Another student has the same name, gender and date of birth. If they are the same person, " +
					"keep one record: STARS expects one USI per person.",
			}

			for _, r := range dups {
				c.Students = append(c.Students, Ref{ID: r.ID, StudentIdentifier: r.StudentIdentifier})
			}

			d.Checks = append(d.Checks, c)
		}
	}

	return d, nil
}

// Exists reports whether a student exists. Other modules, such as
// enrolments, use it to check a Student UID.
func (s *Service) Exists(ctx context.Context, id uuid.UUID) (bool, error) {
	_, err := s.q.GetStudent(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("get student: %w", err)
	}

	return true, nil
}

// Create adds a student, assigning a student identifier if none is given.
// It returns a *ValidationError for bad input, and ErrIdentifierTaken or
// ErrUSITaken if another student has that value. The record.created audit
// event is written in the same transaction.
func (s *Service) Create(ctx context.Context, d Details) (Student, error) {
	d = d.normalise()

	if err := validate(d, true, s.today()); err != nil {
		return Student{}, err
	}

	var created Student

	err := s.inTx(ctx, func(q *studentsdb.Queries, tx pgx.Tx) error {
		if d.StudentIdentifier == "" {
			id, err := nextIdentifier(ctx, q)
			if err != nil {
				return err
			}

			d.StudentIdentifier = id
		}

		row, err := q.InsertStudent(ctx, studentsdb.InsertStudentParams{
			ID: uuid.Must(uuid.NewV7()), StudentIdentifier: d.StudentIdentifier, PersonTitle: text(d.PersonTitle),
			FirstGivenName: text(d.FirstGivenName), OtherGivenName: text(d.OtherGivenName), FamilyName: text(d.FamilyName),
			DateOfBirth: date(d.DateOfBirth), DateOfBirthAccuracy: text(d.DateOfBirthAccuracy), Gender: text(d.Gender),
			Usi: text(d.USI), UsiExempt: d.USIExempt, EmailPrimary: text(d.EmailPrimary), EmailSecondary: text(d.EmailSecondary),
			HomePhone: text(d.HomePhone), MobilePhone: text(d.MobilePhone), WorkPhone: text(d.WorkPhone),
		})
		if err != nil {
			return err //nolint:wrapcheck // checked for a unique violation below
		}

		created = student(row)

		return s.audit(ctx, tx, audit.Event{Type: audit.RecordCreated, RecordID: created.ID, Fields: changedFields(Details{}, created.Details)})
	})
	if err != nil {
		return Student{}, taken(err, "create student")
	}

	return created, nil
}

// nextIdentifier takes sequence values until one is not in use. Staff may
// have entered numbers the sequence also produces.
func nextIdentifier(ctx context.Context, q *studentsdb.Queries) (string, error) {
	for range identifierAttempts {
		n, err := q.NextStudentIdentifier(ctx)
		if err != nil {
			return "", fmt.Errorf("next student identifier: %w", err)
		}

		id := strconv.FormatInt(n, 10)

		inUse, err := q.StudentIdentifierTaken(ctx, id)
		if err != nil {
			return "", fmt.Errorf("check student identifier: %w", err)
		}

		if !inUse {
			return id, nil
		}
	}

	return "", errNoFreeIdentifiers
}

// Update replaces a student's details. The whole record is validated
// again. A record.changed audit event naming the changed fields is written
// in the same transaction; nothing is written if nothing changed.
func (s *Service) Update(ctx context.Context, id uuid.UUID, d Details) (Student, error) {
	d = d.normalise()

	if err := validate(d, false, s.today()); err != nil {
		return Student{}, err
	}

	var updated Student

	err := s.inTx(ctx, func(q *studentsdb.Queries, tx pgx.Tx) error {
		row, err := q.GetStudentForUpdate(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}

		if err != nil {
			return fmt.Errorf("get student: %w", err)
		}

		cur := student(row)

		changed := changedFields(cur.Details, d)
		if len(changed) == 0 {
			updated = cur

			return nil
		}

		row, err = q.UpdateStudent(ctx, studentsdb.UpdateStudentParams{
			ID: id, StudentIdentifier: d.StudentIdentifier, PersonTitle: text(d.PersonTitle),
			FirstGivenName: text(d.FirstGivenName), OtherGivenName: text(d.OtherGivenName), FamilyName: text(d.FamilyName),
			DateOfBirth: date(d.DateOfBirth), DateOfBirthAccuracy: text(d.DateOfBirthAccuracy), Gender: text(d.Gender),
			Usi: text(d.USI), UsiExempt: d.USIExempt, EmailPrimary: text(d.EmailPrimary), EmailSecondary: text(d.EmailSecondary),
			HomePhone: text(d.HomePhone), MobilePhone: text(d.MobilePhone), WorkPhone: text(d.WorkPhone),
		})
		if err != nil {
			return err //nolint:wrapcheck // checked for a unique violation below
		}

		updated = student(row)

		return s.audit(ctx, tx, audit.Event{Type: audit.RecordChanged, RecordID: id, Fields: changed})
	})
	if errors.Is(err, ErrNotFound) {
		return Student{}, ErrNotFound
	}

	if err != nil {
		return Student{}, taken(err, "update student")
	}

	return updated, nil
}

// taken turns a unique violation into ErrIdentifierTaken or ErrUSITaken,
// and wraps any other error.
func taken(err error, what string) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		switch pgErr.ConstraintName {
		case identifierIndex:
			return ErrIdentifierTaken
		case usiIndex:
			return ErrUSITaken
		}
	}

	return fmt.Errorf("%s: %w", what, err)
}

// today is the latest date it is anywhere in Australia: UTC plus 11 hours
// in daylight saving, at most. It needs no time zone database.
func (s *Service) today() time.Time {
	now := s.opts.Now().UTC().Add(australiaMaxOffset)

	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

const australiaMaxOffset = 11 * time.Hour

// changedFields names the fields that differ between a and b. For a new
// student (a is empty), that is the fields recorded. Names only, never
// values.
func changedFields(a, b Details) []string {
	var out []string

	diff := func(field string, changed bool) {
		if changed {
			out = append(out, field)
		}
	}

	diff(fieldIdentifier, a.StudentIdentifier != b.StudentIdentifier)
	diff(fieldTitle, a.PersonTitle != b.PersonTitle)
	diff(fieldFirstName, a.FirstGivenName != b.FirstGivenName)
	diff(fieldOtherName, a.OtherGivenName != b.OtherGivenName)
	diff(fieldFamilyName, a.FamilyName != b.FamilyName)
	diff(fieldDateOfBirth, !equalDate(a.DateOfBirth, b.DateOfBirth))
	diff(fieldDateAccuracy, a.DateOfBirthAccuracy != b.DateOfBirthAccuracy)
	diff(fieldGender, a.Gender != b.Gender)
	diff(fieldUSI, a.USI != b.USI)
	diff(fieldUSIExempt, a.USIExempt != b.USIExempt)
	diff(fieldEmailPrimary, a.EmailPrimary != b.EmailPrimary)
	diff(fieldEmailSecondary, a.EmailSecondary != b.EmailSecondary)
	diff(fieldHomePhone, a.HomePhone != b.HomePhone)
	diff(fieldMobilePhone, a.MobilePhone != b.MobilePhone)
	diff(fieldWorkPhone, a.WorkPhone != b.WorkPhone)

	return out
}

func equalDate(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}

	return a.Equal(*b)
}

// recordViewed audits that the signed-in user was shown a student. A
// failure to store the event is logged by the auditor and does not stop the
// page.
func (s *Service) recordViewed(ctx context.Context, id uuid.UUID, operation string) {
	_ = s.auditor.Record(ctx, audit.Event{
		Type: audit.RecordViewed, Outcome: audit.Success, ActorID: s.opts.Actor(ctx),
		RecordType: recordType, RecordID: id, Operation: operation, Source: source,
	})
}

// recordListed audits that the signed-in user was shown a list of students.
// The search text is not recorded: it may be a name.
func (s *Service) recordListed(ctx context.Context, operation string) {
	_ = s.auditor.Record(ctx, audit.Event{
		Type: audit.RecordViewed, Outcome: audit.Success, ActorID: s.opts.Actor(ctx),
		Operation: operation, Reason: reasonList, Source: source,
	})
}

func (s *Service) inTx(ctx context.Context, fn func(q *studentsdb.Queries, tx pgx.Tx) error) error {
	//nolint:wrapcheck // fn's errors describe themselves and are checked with errors.Is/As
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(studentsdb.New(tx), tx) })
}

// audit writes a change event about a student to the outbox in tx.
func (s *Service) audit(ctx context.Context, tx pgx.Tx, e audit.Event) error {
	e.Outcome = audit.Success
	e.ActorID = s.opts.Actor(ctx)
	e.RecordType = recordType
	e.Source = source

	msg, err := audit.OutboxMessage(ctx, e)
	if err != nil {
		return err //nolint:wrapcheck // describes itself
	}

	_, err = outbox.Write(ctx, tx, msg)

	return err //nolint:wrapcheck // describes itself
}

func student(r studentsdb.StudentsStudent) Student {
	s := Student{
		ID: r.ID, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		Details: Details{
			StudentIdentifier: r.StudentIdentifier, PersonTitle: r.PersonTitle.String,
			FirstGivenName: r.FirstGivenName.String, OtherGivenName: r.OtherGivenName.String, FamilyName: r.FamilyName.String,
			DateOfBirthAccuracy: r.DateOfBirthAccuracy.String, Gender: r.Gender.String,
			USI: r.Usi.String, USIExempt: r.UsiExempt, EmailPrimary: r.EmailPrimary.String, EmailSecondary: r.EmailSecondary.String,
			HomePhone: r.HomePhone.String, MobilePhone: r.MobilePhone.String, WorkPhone: r.WorkPhone.String,
		},
	}

	if r.DateOfBirth.Valid {
		t := r.DateOfBirth.Time.UTC()
		s.DateOfBirth = &t
	}

	return s
}

func text(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

func date(t *time.Time) pgtype.Date {
	if t == nil {
		return pgtype.Date{}
	}

	return pgtype.Date{Time: *t, Valid: true}
}
