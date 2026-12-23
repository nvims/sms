package catalogue_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/catalogue"
	"github.com/nvims/sms/internal/platform/dbtest"
)

// fakeAuditor keeps the events recorded straight away (record views).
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

var testActor = uuid.MustParse("01900000-0000-7000-8000-000000000001")

func newService(t *testing.T) (*catalogue.Service, *pgxpool.Pool) {
	t.Helper()

	pool := dbtest.Migrated(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := catalogue.New(pool, &fakeAuditor{}, log, catalogue.Options{
		Actor: func(context.Context) uuid.UUID { return testActor },
	})

	return s, pool
}

func ptr[T any](v T) *T { return &v }

func program(ref, name string) catalogue.NewProduct {
	return catalogue.NewProduct{Kind: catalogue.KindProgram, ReferenceNumber: ref, Details: catalogue.Details{Name: name, NominalHours: ptr(1200)}}
}

func subject(ref, name string) catalogue.NewProduct {
	return catalogue.NewProduct{Kind: catalogue.KindSubject, ReferenceNumber: ref, Details: catalogue.Details{Name: name}}
}

func mustCreate(t *testing.T, s *catalogue.Service, n catalogue.NewProduct) catalogue.Product {
	t.Helper()

	p, err := s.Create(t.Context(), n)
	if err != nil {
		t.Fatalf("Create(%s) error = %v", n.ReferenceNumber, err)
	}

	return p
}

// auditOutbox returns the reason and fields of each audit event about id
// that is waiting in the outbox, oldest first.
func auditOutbox(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) []string {
	t.Helper()

	rows, err := pool.Query(t.Context(), `
		SELECT payload->>'type', coalesce(payload->>'reason', ''), coalesce(payload->'fields', '[]')::text,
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
		var typ, reason, fields, actor, source, recordType string
		if err := rows.Scan(&typ, &reason, &fields, &actor, &source, &recordType); err != nil {
			t.Fatal(err)
		}

		if actor != testActor.String() || source != "catalogue" || recordType != "training_product" {
			t.Errorf("event %s: actor %s, source %s, record type %s", typ, actor, source, recordType)
		}

		out = append(out, strings.Join(strings.Fields(typ+" "+reason+" "+fields), " "))
	}

	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	return out
}

func TestIntegrationCreateAndGet(t *testing.T) {
	t.Parallel()

	s, pool := newService(t)

	n := program(" bsb50120 ", "Diploma  of Business")
	n.ProgramType, n.LevelOfEducation, n.FieldOfEducation, n.OccupationIdentifier, n.Vocational = "nat_accredited_qual", "dip", "0803", "511111", ptr(true)

	q := mustCreate(t, s, n)
	if q.ReferenceNumber != "bsb50120" || q.Name != "Diploma of Business" || !q.Active || q.ID.Version() != 7 ||
		*q.NominalHours != 1200 || !*q.Vocational || q.LevelOfEducation != "dip" {
		t.Fatalf("created %+v", q)
	}

	want := `record.created ["kind", "reference_number", "offering_id", "name", "program_type", "level_of_education", "nominal_hours", "field_of_education", "occupation_identifier", "vocational"]`
	if got := auditOutbox(t, pool, q.ID); !slices.Equal(got, []string{want}) {
		t.Errorf("audit = %q", got)
	}

	// Reference numbers are unique across programs and subjects, case ignored.
	if _, err := s.Create(t.Context(), subject("BSB50120", "Again")); !errors.Is(err, catalogue.ErrReferenceNumTaken) {
		t.Errorf("duplicate reference number: error = %v, want ErrReferenceNumTaken", err)
	}

	var verr *catalogue.ValidationError
	if _, err := s.Create(t.Context(), catalogue.NewProduct{Kind: catalogue.KindProgram, ReferenceNumber: "x-1"}); !errors.As(err, &verr) || len(verr.Fields) != 3 {
		t.Errorf("invalid product: error = %v, want 3 field problems", err)
	}

	d, err := s.Get(t.Context(), q.ID)
	if err != nil || d.ReferenceNumber != "bsb50120" || len(d.Subjects) != 0 || len(d.Checks) != 0 {
		t.Errorf("Get = %+v, %v", d, err)
	}

	if _, err := s.Get(t.Context(), uuid.Must(uuid.NewV7())); !errors.Is(err, catalogue.ErrNotFound) {
		t.Errorf("Get(unknown) error = %v, want ErrNotFound", err)
	}

	if p, err := s.ByReferenceNumber(t.Context(), " BSB50120"); err != nil || p.ID != q.ID {
		t.Errorf("ByReferenceNumber = %+v, %v", p, err)
	}

	// A bare subject saves, and its checks say what training.gov.au must supply.
	subj := mustCreate(t, s, subject("C100MOD007", "Basic numeracy"))

	d, err = s.Get(t.Context(), subj.ID)
	if err != nil || len(d.Checks) != 3 || d.NominalHours != nil || d.Vocational != nil {
		t.Errorf("subject = %+v, %v", d, err)
	}
}

// TestIntegrationDatabaseEnforcesRules checks the database's own constraints
// hold the rules if a row ever bypasses the service.
func TestIntegrationDatabaseEnforcesRules(t *testing.T) {
	t.Parallel()

	s, pool := newService(t)
	p := mustCreate(t, s, program("BSB50120", "Diploma of Business"))
	u := mustCreate(t, s, subject("BSBOPS501", "Manage business resources"))

	for name, stmt := range map[string]string{
		"program hours over 6000":    `UPDATE catalogue.training_products SET nominal_hours = 6001 WHERE id = $1`,
		"program without hours":      `UPDATE catalogue.training_products SET nominal_hours = NULL WHERE id = $1`,
		"6-digit program FoE":        `UPDATE catalogue.training_products SET field_of_education = '080301' WHERE id = $1`,
		"unknown level":              `UPDATE catalogue.training_products SET level_of_education = 'cert_v' WHERE id = $1`,
		"bad occupation":             `UPDATE catalogue.training_products SET occupation_identifier = 'GEN21' WHERE id = $1`,
		"name with trailing space":   `UPDATE catalogue.training_products SET name = 'Diploma ' WHERE id = $1`,
		"reference number with dash": `UPDATE catalogue.training_products SET reference_number = 'BSB-1' WHERE id = $1`,
	} {
		if _, err := pool.Exec(t.Context(), stmt, p.ID); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	for name, stmt := range map[string]string{
		"subject hours over 1500": `UPDATE catalogue.training_products SET nominal_hours = 1501 WHERE id = $1`,
		"4-digit subject FoE":     `UPDATE catalogue.training_products SET field_of_education = '0803' WHERE id = $1`,
		"subject with a type":     `UPDATE catalogue.training_products SET program_type = 'other_program' WHERE id = $1`,
	} {
		if _, err := pool.Exec(t.Context(), stmt, u.ID); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestIntegrationList(t *testing.T) {
	t.Parallel()

	s, _ := newService(t)

	mustCreate(t, s, program("BSB50120", "Diploma of Business"))
	mustCreate(t, s, subject("BSBOPS501", "Manage business resources"))
	old := mustCreate(t, s, program("BSBSS00123", "Entrepreneurship 100% Skill Set"))

	inactive := old.Details
	inactive.Active = false

	if _, err := s.Update(t.Context(), old.ID, inactive); err != nil {
		t.Fatal(err)
	}

	refs := func(f catalogue.Filter) []string {
		t.Helper()

		ps, truncated, err := s.List(t.Context(), f)
		if err != nil || truncated {
			t.Fatalf("List(%+v) = %v, truncated %t", f, err, truncated)
		}

		out := make([]string, len(ps))
		for i, p := range ps {
			out[i] = p.ReferenceNumber
		}

		return out
	}

	for _, tt := range []struct {
		f    catalogue.Filter
		want []string
	}{
		{catalogue.Filter{}, []string{"BSB50120", "BSBOPS501"}},
		{catalogue.Filter{IncludeInactive: true}, []string{"BSB50120", "BSBOPS501", "BSBSS00123"}},
		{catalogue.Filter{Kind: catalogue.KindSubject}, []string{"BSBOPS501"}},
		{catalogue.Filter{Kind: catalogue.KindProgram, IncludeInactive: true}, []string{"BSB50120", "BSBSS00123"}},
		{catalogue.Filter{Query: "business"}, []string{"BSB50120", "BSBOPS501"}},
		{catalogue.Filter{Query: "ops5"}, []string{"BSBOPS501"}},
		// Wildcards are literal: "%" matches only a real percent sign.
		{catalogue.Filter{Query: "100%", IncludeInactive: true}, []string{"BSBSS00123"}},
		{catalogue.Filter{Query: "%", IncludeInactive: true}, []string{"BSBSS00123"}},
		{catalogue.Filter{Query: "_"}, []string{}},
	} {
		if got := refs(tt.f); !slices.Equal(got, tt.want) {
			t.Errorf("List(%+v) = %v, want %v", tt.f, got, tt.want)
		}
	}

	var verr *catalogue.ValidationError
	if _, _, err := s.List(t.Context(), catalogue.Filter{Kind: "course"}); !errors.As(err, &verr) {
		t.Errorf("unknown kind: error = %v", err)
	}

	if _, _, err := s.List(t.Context(), catalogue.Filter{Query: strings.Repeat("a", 101)}); !errors.As(err, &verr) {
		t.Errorf("long query: error = %v", err)
	}
}

func TestIntegrationUpdate(t *testing.T) {
	t.Parallel()

	s, pool := newService(t)
	p := mustCreate(t, s, subject("BSBOPS501", "Manage business resources"))

	d := p.Details
	d.Name, d.NominalHours, d.FieldOfEducation = "Manage business resources and budgets", ptr(60), "080301"

	got, err := s.Update(t.Context(), p.ID, d)
	if err != nil || got.Name != d.Name || *got.NominalHours != 60 || !got.UpdatedAt.After(p.UpdatedAt) {
		t.Fatalf("Update = %+v, %v", got, err)
	}

	// The same values again change nothing and record nothing.
	if _, err := s.Update(t.Context(), p.ID, d); err != nil {
		t.Fatal(err)
	}

	// Clearing a field is a change.
	d.FieldOfEducation = ""
	if got, err := s.Update(t.Context(), p.ID, d); err != nil || got.FieldOfEducation != "" {
		t.Fatalf("clear = %+v, %v", got, err)
	}

	want := []string{
		`record.created ["kind", "reference_number", "offering_id", "name"]`,
		`record.changed ["name", "nominal_hours", "field_of_education"]`,
		`record.changed ["field_of_education"]`,
	}
	if got := auditOutbox(t, pool, p.ID); !slices.Equal(got, want) {
		t.Errorf("audit = %q, want %q", got, want)
	}

	var verr *catalogue.ValidationError

	bad := d
	bad.NominalHours = ptr(1501)

	if _, err := s.Update(t.Context(), p.ID, bad); !errors.As(err, &verr) || !strings.Contains(verr.Fields["nominal_hours"], "BRDG00025") {
		t.Errorf("subject over 1500 hours: error = %v", err)
	}

	bad = d
	bad.ProgramType = "other_program"

	if _, err := s.Update(t.Context(), p.ID, bad); !errors.As(err, &verr) {
		t.Errorf("program type on a subject: error = %v", err)
	}

	if _, err := s.Update(t.Context(), uuid.Must(uuid.NewV7()), d); !errors.Is(err, catalogue.ErrNotFound) {
		t.Errorf("unknown product: error = %v", err)
	}
}

func TestIntegrationSubjects(t *testing.T) {
	t.Parallel()

	s, pool := newService(t)
	ctx := t.Context()

	dip := mustCreate(t, s, program("BSB50120", "Diploma of Business"))
	set := mustCreate(t, s, program("BSBSS00123", "Entrepreneurship Skill Set"))
	u1 := mustCreate(t, s, subject("BSBOPS501", "Manage business resources"))
	u2 := mustCreate(t, s, subject("BSBCRT511", "Develop critical thinking"))

	for _, step := range []struct {
		program, subject uuid.UUID
		core             bool
	}{
		{dip.ID, u1.ID, true},
		{dip.ID, u2.ID, false},
		{dip.ID, u2.ID, false}, // unchanged: no event
		{dip.ID, u2.ID, true},  // elective to core
		{set.ID, u1.ID, true},
	} {
		if err := s.SetSubject(ctx, step.program, step.subject, step.core); err != nil {
			t.Fatalf("SetSubject error = %v", err)
		}
	}

	d, err := s.Get(ctx, dip.ID)
	if err != nil || len(d.Subjects) != 2 || !d.Subjects[0].Core || !d.Subjects[1].Core {
		t.Fatalf("program subjects = %+v, %v", d.Subjects, err)
	}

	unit, err := s.Get(ctx, u1.ID)
	if err != nil || len(unit.PartOf) != 2 || unit.PartOf[0].Product.ReferenceNumber != "BSB50120" || len(unit.Subjects) != 0 {
		t.Fatalf("subject part of = %+v, %v", unit.PartOf, err)
	}

	var verr *catalogue.ValidationError

	for name, err := range map[string]error{
		"subject into a subject":      s.SetSubject(ctx, u1.ID, u2.ID, true),
		"program as a subject":        s.SetSubject(ctx, set.ID, dip.ID, true),
		"subject that does not exist": s.SetSubject(ctx, dip.ID, uuid.Must(uuid.NewV7()), true),
	} {
		if !errors.As(err, &verr) {
			t.Errorf("%s: error = %v, want a validation error", name, err)
		}
	}

	if err := s.SetSubject(ctx, uuid.Must(uuid.NewV7()), u1.ID, true); !errors.Is(err, catalogue.ErrNotFound) {
		t.Errorf("unknown program: error = %v", err)
	}

	if err := s.RemoveSubject(ctx, dip.ID, u1.ID); err != nil {
		t.Fatal(err)
	}

	if err := s.RemoveSubject(ctx, dip.ID, u1.ID); !errors.Is(err, catalogue.ErrNotFound) {
		t.Errorf("removing twice: error = %v, want ErrNotFound", err)
	}

	want := []string{
		`record.created ["kind", "reference_number", "offering_id", "name", "nominal_hours"]`,
		`record.changed subject_added ["subjects"]`,
		`record.changed subject_added ["subjects"]`,
		`record.changed subject_changed ["subjects"]`,
		`record.changed subject_removed ["subjects"]`,
	}
	if got := auditOutbox(t, pool, dip.ID); !slices.Equal(got, want) {
		t.Errorf("audit = %q, want %q", got, want)
	}
}

func TestIntegrationOfferings(t *testing.T) {
	t.Parallel()

	s, pool := newService(t)
	ctx := t.Context()

	dip := mustCreate(t, s, program("BSB50120", "Diploma of Business"))
	cert := mustCreate(t, s, program("BSB40120", "Certificate IV in Business"))
	unit := mustCreate(t, s, subject("BSBOPS501", "Manage business resources"))

	// Every product gets its default offering when it is created.
	dipOff, err := s.OfferingForProduct(ctx, dip.ID)
	if err != nil || dipOff.ID.Version() != 7 || dipOff.ProductID != dip.ID || dipOff.Kind != catalogue.KindProgram ||
		len(dipOff.ParentOfferingIDs) != 0 {
		t.Fatalf("program offering = %+v, %v", dipOff, err)
	}

	certOff, err := s.OfferingForProduct(ctx, cert.ID)
	if err != nil {
		t.Fatal(err)
	}

	// A subject offering's parents follow the programs that contain it.
	parents := func() []uuid.UUID {
		t.Helper()

		o, err := s.OfferingForProduct(ctx, unit.ID)
		if err != nil || o.Kind != catalogue.KindSubject {
			t.Fatalf("subject offering = %+v, %v", o, err)
		}

		byID, err := s.Offering(ctx, o.ID)
		if err != nil || byID.ProductID != unit.ID || !slices.Equal(byID.ParentOfferingIDs, o.ParentOfferingIDs) {
			t.Fatalf("Offering(%s) = %+v, %v", o.ID, byID, err)
		}

		return o.ParentOfferingIDs
	}

	if got := parents(); len(got) != 0 {
		t.Errorf("parents before joining a program = %v", got)
	}

	for _, p := range []uuid.UUID{dip.ID, cert.ID} {
		if err := s.SetSubject(ctx, p, unit.ID, true); err != nil {
			t.Fatal(err)
		}
	}

	want := []uuid.UUID{dipOff.ID, certOff.ID}
	slices.SortFunc(want, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })

	if got := parents(); !slices.Equal(got, want) {
		t.Errorf("parents = %v, want %v", got, want)
	}

	if err := s.RemoveSubject(ctx, cert.ID, unit.ID); err != nil {
		t.Fatal(err)
	}

	if got := parents(); !slices.Equal(got, []uuid.UUID{dipOff.ID}) {
		t.Errorf("parents after removal = %v, want [%s]", got, dipOff.ID)
	}

	// Get carries the same IDs.
	d, err := s.Get(ctx, unit.ID)
	if err != nil || d.OfferingID == uuid.Nil || !slices.Equal(d.ParentOfferingIDs, []uuid.UUID{dipOff.ID}) {
		t.Errorf("Get = offering %s, parents %v, %v", d.OfferingID, d.ParentOfferingIDs, err)
	}

	for name, err := range map[string]error{
		"unknown offering": func() error { _, err := s.Offering(ctx, uuid.Must(uuid.NewV7())); return err }(),
		"unknown product":  func() error { _, err := s.OfferingForProduct(ctx, uuid.Must(uuid.NewV7())); return err }(),
	} {
		if !errors.Is(err, catalogue.ErrNotFound) {
			t.Errorf("%s: error = %v, want ErrNotFound", name, err)
		}
	}

	// The database allows one offering per product (BRDG00030, BRDG00031).
	if _, err := pool.Exec(ctx, `INSERT INTO catalogue.offerings (id, product_id) VALUES ($1, $2)`,
		uuid.Must(uuid.NewV7()), dip.ID); err == nil {
		t.Error("a second offering for the same product was accepted")
	}
}
