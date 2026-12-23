package students_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/platform/dbtest"
	"github.com/nvims/sms/internal/students"
)

// All names and numbers here are synthetic.

// fakeAuditor keeps the events recorded straight away (views and lists).
type fakeAuditor struct {
	mu     sync.Mutex
	events []audit.Event
}

func (f *fakeAuditor) Record(_ context.Context, e audit.Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.events = append(f.events, e)

	return nil
}

var testActor = uuid.MustParse("01900000-0000-7000-8000-000000000002")

func newService(t *testing.T) (*students.Service, *pgxpool.Pool) {
	t.Helper()

	pool := dbtest.Migrated(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := students.New(pool, &fakeAuditor{}, log, students.Options{
		Actor: func(context.Context) uuid.UUID { return testActor },
		Now:   func() time.Time { return time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC) },
	})

	return s, pool
}

func dob(y int, m time.Month, d int) *time.Time {
	t := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)

	return &t
}

func person(first, family string) students.Details {
	return students.Details{FirstGivenName: first, FamilyName: family}
}

func mustCreate(t *testing.T, s *students.Service, d students.Details) students.Student {
	t.Helper()

	st, err := s.Create(t.Context(), d)
	if err != nil {
		t.Fatalf("Create(%s) error = %v", d.FamilyName, err)
	}

	return st
}

// auditOutbox returns the type and fields of each audit event about id
// waiting in the outbox, oldest first.
func auditOutbox(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) []string {
	t.Helper()

	rows, err := pool.Query(t.Context(), `
		SELECT payload->>'type', coalesce(payload->'fields', '[]')::text,
		       payload->>'actor_id', payload->>'source', payload->>'record_type'
		FROM platform.outbox
		WHERE event_type = $1 AND payload->>'record_id' = $2
		ORDER BY occurred_at, id`, audit.OutboxType, id.String())
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	var out []string

	for rows.Next() {
		var typ, fields, actor, source, recordType string
		if err := rows.Scan(&typ, &fields, &actor, &source, &recordType); err != nil {
			t.Fatal(err)
		}

		if actor != testActor.String() || source != "students" || recordType != "student" {
			t.Errorf("event %s: actor %s, source %s, record type %s", typ, actor, source, recordType)
		}

		out = append(out, typ+" "+fields)
	}

	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	return out
}

func TestIntegrationCreateAssignsIdentifiers(t *testing.T) {
	t.Parallel()

	s, _ := newService(t)

	first := mustCreate(t, s, person("Testa", "Alpha"))
	if first.StudentIdentifier != "100001" {
		t.Errorf("first assigned identifier = %q, want 100001", first.StudentIdentifier)
	}

	// Staff enter the number the sequence would give next: it is skipped.
	entered := person("Testa", "Bravo")
	entered.StudentIdentifier = "100002"
	mustCreate(t, s, entered)

	if third := mustCreate(t, s, person("Testa", "Charlie")); third.StudentIdentifier != "100003" {
		t.Errorf("third assigned identifier = %q, want 100003", third.StudentIdentifier)
	}

	if first.ID.Version() != 7 {
		t.Errorf("Student UID %s is not a UUIDv7", first.ID)
	}
}

func TestIntegrationCreateAndGet(t *testing.T) {
	t.Parallel()

	s, pool := newService(t)

	d := students.Details{
		StudentIdentifier: "S-0001", PersonTitle: "Mx", FirstGivenName: "Testa", OtherGivenName: "Mae", FamilyName: "Synthetic",
		DateOfBirth: dob(2001, time.March, 5), DateOfBirthAccuracy: "year_month_day", Gender: "non_binary",
		USI: "abcde12345", EmailPrimary: "testa@example.com", MobilePhone: "0412 345 678",
	}

	created := mustCreate(t, s, d)

	got, err := s.Get(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}

	if got.USI != "ABCDE12345" || got.Name() != "Testa Mae Synthetic" || !got.DateOfBirth.Equal(*d.DateOfBirth) ||
		got.Gender != "non_binary" || got.MobilePhone != "0412 345 678" {
		t.Errorf("Get() = %+v", got.Student)
	}

	if len(got.Checks) != 0 {
		t.Errorf("checks = %+v, want none", got.Checks)
	}

	events := auditOutbox(t, pool, created.ID)
	want := `record.created ["student_identifier", "person_title", "first_given_name", "other_given_name", "family_name", ` +
		`"date_of_birth", "date_of_birth_accuracy", "gender", "usi", "email_primary", "mobile_phone"]`

	if len(events) != 1 || events[0] != want {
		t.Errorf("audit events = %q, want %q", events, want)
	}

	if _, err := s.Get(t.Context(), uuid.Must(uuid.NewV7())); !errors.Is(err, students.ErrNotFound) {
		t.Errorf("Get(unknown) error = %v, want ErrNotFound", err)
	}

	if ok, err := s.Exists(t.Context(), created.ID); !ok || err != nil {
		t.Errorf("Exists() = %v, %v", ok, err)
	}
}

func TestIntegrationUniqueness(t *testing.T) {
	t.Parallel()

	s, _ := newService(t)

	a := person("Testa", "Alpha")
	a.StudentIdentifier, a.USI = "abc1", "ABCDE12345"
	mustCreate(t, s, a)

	sameID := person("Testa", "Bravo")
	sameID.StudentIdentifier = "ABC1"

	if _, err := s.Create(t.Context(), sameID); !errors.Is(err, students.ErrIdentifierTaken) {
		t.Errorf("same identifier, other case: error = %v, want ErrIdentifierTaken", err)
	}

	sameUSI := person("Testa", "Charlie")
	sameUSI.USI = "abcde12345"

	if _, err := s.Create(t.Context(), sameUSI); !errors.Is(err, students.ErrUSITaken) {
		t.Errorf("same USI: error = %v, want ErrUSITaken", err)
	}

	// Exemptions are not USIs: any number of students may have one.
	for _, name := range []string{"Delta", "Echo"} {
		ex := person("Testa", name)
		ex.USIExempt = true
		mustCreate(t, s, ex)
	}
}

func TestIntegrationDatabaseEnforcesRules(t *testing.T) {
	t.Parallel()

	_, pool := newService(t)

	for name, sql := range map[string]string{
		"no names":                 `INSERT INTO students.students (id, student_identifier) VALUES (uuidv7(), 'X1')`,
		"other name without first": `INSERT INTO students.students (id, student_identifier, family_name, other_given_name) VALUES (uuidv7(), 'X2', 'A', 'B')`,
		"date without accuracy":    `INSERT INTO students.students (id, student_identifier, family_name, date_of_birth) VALUES (uuidv7(), 'X3', 'A', '2000-01-01')`,
		"USI and exemption":        `INSERT INTO students.students (id, student_identifier, family_name, usi, usi_exempt) VALUES (uuidv7(), 'X4', 'A', 'ABCDE12345', true)`,
		"identifier is the USI":    `INSERT INTO students.students (id, student_identifier, family_name, usi) VALUES (uuidv7(), 'abcde12345', 'A', 'ABCDE12345')`,
		"lower-case USI":           `INSERT INTO students.students (id, student_identifier, family_name, usi) VALUES (uuidv7(), 'X6', 'A', 'abcde12345')`,
		"identifier with spaces":   `INSERT INTO students.students (id, student_identifier, family_name) VALUES (uuidv7(), ' X7', 'A')`,
		"unknown gender":           `INSERT INTO students.students (id, student_identifier, family_name, gender) VALUES (uuidv7(), 'X8', 'A', 'F')`,
	} {
		if _, err := pool.Exec(t.Context(), sql); err == nil {
			t.Errorf("%s: insert succeeded, want a constraint violation", name)
		}
	}
}

func TestIntegrationList(t *testing.T) {
	t.Parallel()

	s, _ := newService(t)

	zed := person("Testa", "Zed")
	zed.USI = "ZZZZZ99999"
	mustCreate(t, s, zed)
	mustCreate(t, s, person("Bravo", "Alpha"))
	mustCreate(t, s, students.Details{FirstGivenName: "Mononym"})

	names := func(q string) []string {
		t.Helper()

		got, truncated, err := s.List(t.Context(), students.Filter{Query: q})
		if err != nil || truncated {
			t.Fatalf("List(%q) = %v, truncated %v", q, err, truncated)
		}

		out := make([]string, len(got))
		for i, st := range got {
			out[i] = st.SortName()
		}

		return out
	}

	for q, want := range map[string][]string{
		"":             {"Alpha, Bravo", "Zed, Testa", "Mononym"}, // no family name sorts last
		"testa zed":    {"Zed, Testa"},
		"ALPH":         {"Alpha, Bravo"},
		"100003":       {"Mononym"},
		"zzzzz 99999":  {"Zed, Testa"},
		"zzzzz":        nil, // part of a USI does not match
		"%":            nil,
		"nobody here!": nil,
	} {
		if got := names(q); !slices.Equal(got, want) {
			t.Errorf("List(%q) = %q, want %q", q, got, want)
		}
	}

	var verr *students.ValidationError
	if _, _, err := s.List(t.Context(), students.Filter{Query: strings.Repeat("a", 101)}); !errors.As(err, &verr) {
		t.Errorf("List(long query) error = %v, want a *ValidationError", err)
	}
}

func TestIntegrationUpdate(t *testing.T) {
	t.Parallel()

	s, pool := newService(t)

	st := mustCreate(t, s, person("Testa", "Synthetic"))

	d := st.Details
	d.FamilyName, d.USIExempt, d.EmailPrimary = "Changed", true, "changed@example.com"

	got, err := s.Update(t.Context(), st.ID, d)
	if err != nil {
		t.Fatal(err)
	}

	if got.FamilyName != "Changed" || !got.USIExempt || !got.UpdatedAt.After(st.UpdatedAt) {
		t.Errorf("Update() = %+v", got)
	}

	// Saving the same details again changes and audits nothing.
	if _, err := s.Update(t.Context(), st.ID, d); err != nil {
		t.Fatal(err)
	}

	events := auditOutbox(t, pool, st.ID)
	if len(events) != 2 || events[1] != `record.changed ["family_name", "usi_exempt", "email_primary"]` {
		t.Errorf("audit events = %q", events)
	}

	d.StudentIdentifier = ""

	var verr *students.ValidationError
	if _, err := s.Update(t.Context(), st.ID, d); !errors.As(err, &verr) {
		t.Errorf("Update(no identifier) error = %v, want a *ValidationError", err)
	}

	if _, err := s.Update(t.Context(), uuid.Must(uuid.NewV7()), st.Details); !errors.Is(err, students.ErrNotFound) {
		t.Errorf("Update(unknown) error = %v, want ErrNotFound", err)
	}

	other := mustCreate(t, s, person("Testa", "Other"))
	d = other.Details
	d.StudentIdentifier = st.StudentIdentifier

	if _, err := s.Update(t.Context(), other.ID, d); !errors.Is(err, students.ErrIdentifierTaken) {
		t.Errorf("Update(taken identifier) error = %v, want ErrIdentifierTaken", err)
	}
}

func TestIntegrationPossibleDuplicates(t *testing.T) {
	t.Parallel()

	s, _ := newService(t)

	base := students.Details{
		FirstGivenName: "Testa", FamilyName: "Synthetic", Gender: "female",
		DateOfBirth: dob(2001, time.March, 5), DateOfBirthAccuracy: "year_month_day",
	}

	a := mustCreate(t, s, base)

	twin := base
	twin.FirstGivenName = "TESTA" // case is ignored
	b := mustCreate(t, s, twin)

	other := base
	other.DateOfBirth = dob(2001, time.March, 6)
	c := mustCreate(t, s, other)

	got, err := s.Get(t.Context(), a.ID)
	if err != nil {
		t.Fatal(err)
	}

	i := slices.IndexFunc(got.Checks, func(c students.Check) bool { return c.Rule == "BRDG00199" })
	if i < 0 || len(got.Checks[i].Students) != 1 || got.Checks[i].Students[0].ID != b.ID {
		t.Errorf("checks = %+v, want BRDG00199 naming %s", got.Checks, b.ID)
	}

	if got, _ := s.Get(t.Context(), c.ID); slices.ContainsFunc(got.Checks, func(c students.Check) bool { return c.Rule == "BRDG00199" }) {
		t.Errorf("a different date of birth is flagged as a duplicate: %+v", got.Checks)
	}
}
