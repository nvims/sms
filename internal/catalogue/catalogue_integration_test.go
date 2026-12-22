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

func mustCreate(t *testing.T, s *catalogue.Service, code, title string, kind catalogue.Kind) catalogue.Product {
	t.Helper()

	p, err := s.Create(t.Context(), catalogue.NewProduct{Code: code, Title: title, Kind: kind})
	if err != nil {
		t.Fatalf("Create(%s) error = %v", code, err)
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

	q := mustCreate(t, s, "bsb50120", "Diploma of Business", catalogue.KindQualification)
	if q.Code != "BSB50120" || !q.Active || q.ID == uuid.Nil || q.ID.Version() != 7 {
		t.Fatalf("created %+v", q)
	}

	if got := auditOutbox(t, pool, q.ID); !slices.Equal(got, []string{`record.created ["code", "title", "kind"]`}) {
		t.Errorf("audit = %q", got)
	}

	_, err := s.Create(t.Context(), catalogue.NewProduct{Code: "BSB50120", Title: "Again", Kind: catalogue.KindUnit})
	if !errors.Is(err, catalogue.ErrCodeTaken) {
		t.Errorf("duplicate code: error = %v, want ErrCodeTaken", err)
	}

	var verr *catalogue.ValidationError
	if _, err := s.Create(t.Context(), catalogue.NewProduct{Code: "x", Kind: "course"}); !errors.As(err, &verr) || len(verr.Fields) != 3 {
		t.Errorf("invalid product: error = %v, want 3 field problems", err)
	}

	d, err := s.Get(t.Context(), q.ID)
	if err != nil || d.Code != "BSB50120" || len(d.Units) != 0 {
		t.Errorf("Get = %+v, %v", d, err)
	}

	if _, err := s.Get(t.Context(), uuid.Must(uuid.NewV7())); !errors.Is(err, catalogue.ErrNotFound) {
		t.Errorf("Get(unknown) error = %v, want ErrNotFound", err)
	}

	if p, err := s.ByCode(t.Context(), " bsb50120"); err != nil || p.ID != q.ID {
		t.Errorf("ByCode = %+v, %v", p, err)
	}
}

func TestIntegrationList(t *testing.T) {
	t.Parallel()

	s, _ := newService(t)

	mustCreate(t, s, "BSB50120", "Diploma of Business", catalogue.KindQualification)
	mustCreate(t, s, "BSBOPS501", "Manage business resources", catalogue.KindUnit)
	old := mustCreate(t, s, "BSBSS00123", "Entrepreneurship 100% Skill Set", catalogue.KindSkillSet)

	inactive := false
	if _, err := s.Update(t.Context(), old.ID, catalogue.Changes{Active: &inactive}); err != nil {
		t.Fatal(err)
	}

	codes := func(f catalogue.Filter) []string {
		t.Helper()

		ps, truncated, err := s.List(t.Context(), f)
		if err != nil || truncated {
			t.Fatalf("List(%+v) = %v, truncated %t", f, err, truncated)
		}

		out := make([]string, len(ps))
		for i, p := range ps {
			out[i] = p.Code
		}

		return out
	}

	for _, tt := range []struct {
		f    catalogue.Filter
		want []string
	}{
		{catalogue.Filter{}, []string{"BSB50120", "BSBOPS501"}},
		{catalogue.Filter{IncludeInactive: true}, []string{"BSB50120", "BSBOPS501", "BSBSS00123"}},
		{catalogue.Filter{Kind: catalogue.KindUnit}, []string{"BSBOPS501"}},
		{catalogue.Filter{Query: "business"}, []string{"BSB50120", "BSBOPS501"}},
		{catalogue.Filter{Query: "ops5"}, []string{"BSBOPS501"}},
		// Wildcards are literal: "%" matches only a real percent sign.
		{catalogue.Filter{Query: "100%", IncludeInactive: true}, []string{"BSBSS00123"}},
		{catalogue.Filter{Query: "%", IncludeInactive: true}, []string{"BSBSS00123"}},
		{catalogue.Filter{Query: "_"}, []string{}},
	} {
		if got := codes(tt.f); !slices.Equal(got, tt.want) {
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
	p := mustCreate(t, s, "BSBOPS501", "Manage business resources", catalogue.KindUnit)

	title := "Manage business resources and budgets"

	got, err := s.Update(t.Context(), p.ID, catalogue.Changes{Title: &title})
	if err != nil || got.Title != title || !got.UpdatedAt.After(p.UpdatedAt) {
		t.Fatalf("Update = %+v, %v", got, err)
	}

	// The same values again change nothing and record nothing.
	if _, err := s.Update(t.Context(), p.ID, catalogue.Changes{Title: &title}); err != nil {
		t.Fatal(err)
	}

	want := []string{`record.created ["code", "title", "kind"]`, `record.changed ["title"]`}
	if got := auditOutbox(t, pool, p.ID); !slices.Equal(got, want) {
		t.Errorf("audit = %q, want %q", got, want)
	}

	empty := ""

	var verr *catalogue.ValidationError
	if _, err := s.Update(t.Context(), p.ID, catalogue.Changes{Title: &empty}); !errors.As(err, &verr) {
		t.Errorf("empty title: error = %v", err)
	}

	if _, err := s.Update(t.Context(), uuid.Must(uuid.NewV7()), catalogue.Changes{Title: &title}); !errors.Is(err, catalogue.ErrNotFound) {
		t.Errorf("unknown product: error = %v", err)
	}
}

func TestIntegrationUnits(t *testing.T) {
	t.Parallel()

	s, pool := newService(t)
	ctx := t.Context()

	qual := mustCreate(t, s, "BSB50120", "Diploma of Business", catalogue.KindQualification)
	set := mustCreate(t, s, "BSBSS00123", "Entrepreneurship Skill Set", catalogue.KindSkillSet)
	u1 := mustCreate(t, s, "BSBOPS501", "Manage business resources", catalogue.KindUnit)
	u2 := mustCreate(t, s, "BSBCRT511", "Develop critical thinking", catalogue.KindUnit)

	for _, step := range []struct {
		product, unit uuid.UUID
		core          bool
	}{
		{qual.ID, u1.ID, true},
		{qual.ID, u2.ID, false},
		{qual.ID, u2.ID, false}, // unchanged: no event
		{qual.ID, u2.ID, true},  // elective to core
		{set.ID, u1.ID, true},
	} {
		if err := s.SetUnit(ctx, step.product, step.unit, step.core); err != nil {
			t.Fatalf("SetUnit error = %v", err)
		}
	}

	d, err := s.Get(ctx, qual.ID)
	if err != nil || len(d.Units) != 2 || !d.Units[0].Core || !d.Units[1].Core {
		t.Fatalf("qualification units = %+v, %v", d.Units, err)
	}

	unit, err := s.Get(ctx, u1.ID)
	if err != nil || len(unit.PartOf) != 2 || unit.PartOf[0].Product.Code != "BSB50120" || len(unit.Units) != 0 {
		t.Fatalf("unit part of = %+v, %v", unit.PartOf, err)
	}

	var verr *catalogue.ValidationError

	for name, err := range map[string]error{
		"unit into a unit":         s.SetUnit(ctx, u1.ID, u2.ID, true),
		"qualification as a unit":  s.SetUnit(ctx, set.ID, qual.ID, true),
		"elective in a skill set":  s.SetUnit(ctx, set.ID, u2.ID, false),
		"unit that does not exist": s.SetUnit(ctx, qual.ID, uuid.Must(uuid.NewV7()), true),
	} {
		if !errors.As(err, &verr) {
			t.Errorf("%s: error = %v, want a validation error", name, err)
		}
	}

	if err := s.SetUnit(ctx, uuid.Must(uuid.NewV7()), u1.ID, true); !errors.Is(err, catalogue.ErrNotFound) {
		t.Errorf("unknown product: error = %v", err)
	}

	if err := s.RemoveUnit(ctx, qual.ID, u1.ID); err != nil {
		t.Fatal(err)
	}

	if err := s.RemoveUnit(ctx, qual.ID, u1.ID); !errors.Is(err, catalogue.ErrNotFound) {
		t.Errorf("removing twice: error = %v, want ErrNotFound", err)
	}

	want := []string{
		`record.created ["code", "title", "kind"]`,
		`record.changed unit_added ["units"]`,
		`record.changed unit_added ["units"]`,
		`record.changed unit_changed ["units"]`,
		`record.changed unit_removed ["units"]`,
	}
	if got := auditOutbox(t, pool, qual.ID); !slices.Equal(got, want) {
		t.Errorf("audit = %q, want %q", got, want)
	}
}
