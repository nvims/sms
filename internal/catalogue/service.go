package catalogue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/catalogue/internal/cataloguedb"
	"github.com/nvims/sms/internal/platform/outbox"
	"github.com/nvims/sms/internal/platform/web"
)

// source names this module in audit events.
const source = "catalogue"

// recordType names training products in audit events.
const recordType = "training_product"

// Audit reasons for changes to a program's subjects.
const (
	reasonSubjectAdded   = "subject_added"
	reasonSubjectChanged = "subject_changed"
	reasonSubjectRemoved = "subject_removed"
)

// uniqueViolation is PostgreSQL's SQLSTATE for a duplicate key.
const uniqueViolation = "23505"

// Auditor records security events straight away. *audit.Recorder satisfies
// it. Changes are audited through the outbox instead, in their own
// transaction.
type Auditor interface {
	Record(ctx context.Context, e audit.Event) error
}

// Options configure the catalogue service. The functions come from the
// identity module, wired in cmd/sms, so the catalogue does not depend on it.
type Options struct {
	// Pages renders the module's pages in the shared layout.
	Pages *web.Renderer
	// Viewer describes the signed-in user for the page layout.
	Viewer func(ctx context.Context) *web.Viewer
	// Actor is the signed-in user's ID for audit events; uuid.Nil if none.
	Actor func(ctx context.Context) uuid.UUID
}

// Service is the catalogue's public interface. It also implements the
// catalogue operations of the generated API server.
type Service struct {
	pool    *pgxpool.Pool
	q       *cataloguedb.Queries
	auditor Auditor
	log     *slog.Logger
	opts    Options
	pages   pages
}

// New returns the catalogue service.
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

	s := &Service{auditor: auditor, log: log, opts: opts, pages: newPages(opts.Pages)}
	if pool != nil {
		s.pool, s.q = pool, cataloguedb.New(pool)
	}

	return s
}

// ProductSource looks programs and subjects up in an external register,
// such as training.gov.au, by reference number. The catalogue is entered by
// hand for now (ADR 0009); an implementation belongs in its own integration
// package, and will let the rules that depend on training.gov.au be checked.
type ProductSource interface {
	LookupProduct(ctx context.Context, referenceNumber string) (NewProduct, error)
}

// List returns the products matching f, ordered by reference number, and
// whether more than MaxListed matched.
func (s *Service) List(ctx context.Context, f Filter) ([]Product, bool, error) {
	p := problems{}

	if f.Kind != "" && !f.Kind.Valid() {
		p.add(fieldKind, "Choose program or subject.")
	}

	query := normaliseText(f.Query)
	if len([]rune(query)) > maxQuery {
		p.add("q", fmt.Sprintf("Search for at most %d characters.", maxQuery))
	}

	if err := p.err(); err != nil {
		return nil, false, err
	}

	params := cataloguedb.ListProductsParams{IncludeInactive: f.IncludeInactive, MaxRows: MaxListed + 1}
	if f.Kind != "" {
		params.Kind = text(string(f.Kind))
	}

	if query != "" {
		params.Pattern = text(likePattern(query))
	}

	rows, err := s.q.ListProducts(ctx, params)
	if err != nil {
		return nil, false, fmt.Errorf("list training products: %w", err)
	}

	truncated := len(rows) > MaxListed
	if truncated {
		rows = rows[:MaxListed]
	}

	out := make([]Product, len(rows))
	for i, r := range rows {
		out[i] = product(r)
	}

	return out, truncated, nil
}

// Get returns a product with its subjects, or the programs that include it,
// and the checks on its data. It does not audit the view: handlers that
// show the record to someone call recordViewed.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Detail, error) {
	row, err := s.q.GetProduct(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Detail{}, ErrNotFound
	}

	if err != nil {
		return Detail{}, fmt.Errorf("get training product: %w", err)
	}

	d := Detail{Product: product(row)}
	d.Checks = Checks(d.Product)

	off, err := s.offering(ctx, s.q.GetOfferingByProduct, id)
	if err != nil {
		return Detail{}, err
	}

	d.OfferingID, d.ParentOfferingIDs = off.ID, off.ParentOfferingIDs

	if d.Kind == KindProgram {
		rows, err := s.q.ListProgramSubjects(ctx, id)
		if err != nil {
			return Detail{}, fmt.Errorf("list subjects: %w", err)
		}

		for _, r := range rows {
			d.Subjects = append(d.Subjects, Member{Product: product(r.CatalogueTrainingProduct), Core: r.Core})
		}

		return d, nil
	}

	rows, err := s.q.ListProgramsContaining(ctx, id)
	if err != nil {
		return Detail{}, fmt.Errorf("list programs containing subject: %w", err)
	}

	for _, r := range rows {
		d.PartOf = append(d.PartOf, Member{Product: product(r.CatalogueTrainingProduct), Core: r.Core})
	}

	return d, nil
}

// ByReferenceNumber returns the product with the given reference number,
// case ignored. Other modules use it to find a product's ID.
func (s *Service) ByReferenceNumber(ctx context.Context, ref string) (Product, error) {
	row, err := s.q.GetProductByReferenceNumber(ctx, NormaliseReferenceNumber(ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return Product{}, ErrNotFound
	}

	if err != nil {
		return Product{}, fmt.Errorf("get training product by reference number: %w", err)
	}

	return product(row), nil
}

// Create adds a product. It returns a *ValidationError for bad input and
// ErrReferenceNumTaken if the reference number is in use. New products are
// offered (active). The record.created audit event is written in the same
// transaction.
func (s *Service) Create(ctx context.Context, n NewProduct) (Product, error) {
	n.ReferenceNumber = NormaliseReferenceNumber(n.ReferenceNumber)
	n.Details = n.normalise()
	n.Active = true

	if err := validate(n.Kind, n.ReferenceNumber, n.Details); err != nil {
		return Product{}, err
	}

	var created Product

	err := s.inTx(ctx, func(q *cataloguedb.Queries, tx pgx.Tx) error {
		row, err := q.InsertProduct(ctx, cataloguedb.InsertProductParams{
			ID: uuid.Must(uuid.NewV7()), Kind: string(n.Kind), ReferenceNumber: n.ReferenceNumber, Name: n.Name,
			ProgramType: text(n.ProgramType), LevelOfEducation: text(n.LevelOfEducation),
			NominalHours: int4(n.NominalHours), FieldOfEducation: text(n.FieldOfEducation),
			OccupationIdentifier: text(n.OccupationIdentifier), Vocational: boolean(n.Vocational),
		})
		if err != nil {
			return err //nolint:wrapcheck // checked for a unique violation below
		}

		created = product(row)

		// The default offering is created with the product (ADR 0010).
		if err := q.InsertOffering(ctx, cataloguedb.InsertOfferingParams{
			ID: uuid.Must(uuid.NewV7()), ProductID: created.ID,
		}); err != nil {
			return fmt.Errorf("create offering: %w", err)
		}

		return s.audit(ctx, tx, audit.Event{Type: audit.RecordCreated, RecordID: created.ID, Fields: changedFields(Details{}, created.Details, true)})
	})

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return Product{}, ErrReferenceNumTaken
	}

	if err != nil {
		return Product{}, fmt.Errorf("create training product: %w", err)
	}

	return created, nil
}

// Update replaces a product's details. The reference number and kind never
// change. The whole product is validated again, so rules between fields
// hold. A record.changed audit event naming the changed fields is written
// in the same transaction; nothing is written if nothing changed.
func (s *Service) Update(ctx context.Context, id uuid.UUID, d Details) (Product, error) {
	d = d.normalise()

	var updated Product

	err := s.inTx(ctx, func(q *cataloguedb.Queries, tx pgx.Tx) error {
		row, err := q.GetProductForUpdate(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}

		if err != nil {
			return fmt.Errorf("get training product: %w", err)
		}

		cur := product(row)
		if err := validate(cur.Kind, cur.ReferenceNumber, d); err != nil {
			return err
		}

		changed := changedFields(cur.Details, d, false)
		if len(changed) == 0 {
			updated = cur

			return nil
		}

		row, err = q.UpdateProduct(ctx, cataloguedb.UpdateProductParams{
			ID: id, Name: d.Name, ProgramType: text(d.ProgramType), LevelOfEducation: text(d.LevelOfEducation),
			NominalHours: int4(d.NominalHours), FieldOfEducation: text(d.FieldOfEducation),
			OccupationIdentifier: text(d.OccupationIdentifier), Vocational: boolean(d.Vocational), Active: d.Active,
		})
		if err != nil {
			return fmt.Errorf("update training product: %w", err)
		}

		updated = product(row)

		return s.audit(ctx, tx, audit.Event{Type: audit.RecordChanged, RecordID: id, Fields: changed})
	})

	return updated, err //nolint:wrapcheck // errors describe themselves and are checked with errors.Is/As
}

// SetSubject adds a subject to a program, or changes whether it is core. It
// returns ErrNotFound if the program does not exist, and a *ValidationError
// if the kinds do not fit or the subject does not exist.
func (s *Service) SetSubject(ctx context.Context, programID, subjectID uuid.UUID, core bool) error {
	return s.inTx(ctx, func(q *cataloguedb.Queries, tx pgx.Tx) error {
		// Lock the program so concurrent changes to its subjects are audited
		// in order.
		prog, err := q.GetProductForUpdate(ctx, programID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}

		if err != nil {
			return fmt.Errorf("get program: %w", err)
		}

		subj, err := q.GetProduct(ctx, subjectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return &ValidationError{Fields: map[string]string{fieldSubject: "There is no such subject in the catalogue."}}
		}

		if err != nil {
			return fmt.Errorf("get subject: %w", err)
		}

		switch {
		case Kind(prog.Kind) != KindProgram:
			return &ValidationError{Fields: map[string]string{fieldSubject: "Only programs are made up of subjects."}}
		case Kind(subj.Kind) != KindSubject:
			return &ValidationError{Fields: map[string]string{fieldSubject: subj.ReferenceNumber + " is a program, not a subject."}}
		}

		prev, err := q.UpsertProgramSubject(ctx, cataloguedb.UpsertProgramSubjectParams{ProgramID: programID, SubjectID: subjectID, Core: core})
		if err != nil {
			return fmt.Errorf("set subject: %w", err)
		}

		reason := reasonSubjectAdded

		if prev.Existed {
			if prev.PreviousCore == core {
				return nil // no change; nothing to record
			}

			reason = reasonSubjectChanged
		}

		if err := q.TouchProduct(ctx, programID); err != nil {
			return fmt.Errorf("touch program: %w", err)
		}

		return s.audit(ctx, tx, audit.Event{Type: audit.RecordChanged, RecordID: programID, Fields: []string{"subjects"}, Reason: reason})
	})
}

// RemoveSubject takes a subject out of a program. It returns ErrNotFound if
// the subject was not part of it.
func (s *Service) RemoveSubject(ctx context.Context, programID, subjectID uuid.UUID) error {
	return s.inTx(ctx, func(q *cataloguedb.Queries, tx pgx.Tx) error {
		if _, err := q.GetProductForUpdate(ctx, programID); errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return fmt.Errorf("get program: %w", err)
		}

		n, err := q.DeleteProgramSubject(ctx, cataloguedb.DeleteProgramSubjectParams{ProgramID: programID, SubjectID: subjectID})
		if err != nil {
			return fmt.Errorf("remove subject: %w", err)
		}

		if n == 0 {
			return ErrNotFound
		}

		if err := q.TouchProduct(ctx, programID); err != nil {
			return fmt.Errorf("touch program: %w", err)
		}

		return s.audit(ctx, tx, audit.Event{Type: audit.RecordChanged, RecordID: programID, Fields: []string{"subjects"}, Reason: reasonSubjectRemoved})
	})
}

// Offering returns an offering, with its parent program offerings if it is
// a subject offering. Enrolments and the STARS connector use it.
func (s *Service) Offering(ctx context.Context, id uuid.UUID) (Offering, error) {
	return s.offering(ctx, func(ctx context.Context, id uuid.UUID) (cataloguedb.GetOfferingByProductRow, error) {
		r, err := s.q.GetOffering(ctx, id)

		return cataloguedb.GetOfferingByProductRow(r), err
	}, id)
}

// OfferingForProduct returns the offering of a program or subject.
func (s *Service) OfferingForProduct(ctx context.Context, productID uuid.UUID) (Offering, error) {
	return s.offering(ctx, s.q.GetOfferingByProduct, productID)
}

func (s *Service) offering(
	ctx context.Context, get func(context.Context, uuid.UUID) (cataloguedb.GetOfferingByProductRow, error), id uuid.UUID,
) (Offering, error) {
	row, err := get(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Offering{}, ErrNotFound
	}

	if err != nil {
		return Offering{}, fmt.Errorf("get offering: %w", err)
	}

	o := Offering{ID: row.ID, ProductID: row.ProductID, Kind: Kind(row.Kind)}

	if o.Kind == KindSubject {
		if o.ParentOfferingIDs, err = s.q.ListParentOfferings(ctx, o.ProductID); err != nil {
			return Offering{}, fmt.Errorf("list parent offerings: %w", err)
		}
	}

	return o, nil
}

// changedFields names the fields that differ between a and b. For a new
// product (created), it names the fields that were recorded.
func changedFields(a, b Details, created bool) []string {
	var out []string

	if created {
		out = append(out, fieldKind, fieldReference, fieldOffering)
	}

	diff := func(field string, changed bool) {
		if changed {
			out = append(out, field)
		}
	}

	diff(fieldName, a.Name != b.Name)
	diff(fieldProgramType, a.ProgramType != b.ProgramType)
	diff(fieldLevel, a.LevelOfEducation != b.LevelOfEducation)
	diff(fieldHours, !equalPtr(a.NominalHours, b.NominalHours))
	diff(fieldFoE, a.FieldOfEducation != b.FieldOfEducation)
	diff(fieldOccupation, a.OccupationIdentifier != b.OccupationIdentifier)
	diff(fieldVocational, !equalPtr(a.Vocational, b.Vocational))

	if !created {
		diff(fieldActive, a.Active != b.Active)
	}

	return out
}

func equalPtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}

	return *a == *b
}

// recordViewed audits that the signed-in user was shown a product. A
// failure to store the event is logged by the auditor and does not stop the
// page.
func (s *Service) recordViewed(ctx context.Context, id uuid.UUID, operation string) {
	_ = s.auditor.Record(ctx, audit.Event{
		Type: audit.RecordViewed, Outcome: audit.Success, ActorID: s.opts.Actor(ctx),
		RecordType: recordType, RecordID: id, Operation: operation, Source: source,
	})
}

func (s *Service) inTx(ctx context.Context, fn func(q *cataloguedb.Queries, tx pgx.Tx) error) error {
	//nolint:wrapcheck // fn's errors describe themselves and are checked with errors.Is/As
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(cataloguedb.New(tx), tx) })
}

// audit writes a change event about a training product to the outbox in tx.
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

func product(r cataloguedb.CatalogueTrainingProduct) Product {
	p := Product{
		ID: r.ID, Kind: Kind(r.Kind), ReferenceNumber: r.ReferenceNumber, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		Details: Details{
			Name: r.Name, ProgramType: r.ProgramType.String, LevelOfEducation: r.LevelOfEducation.String,
			FieldOfEducation: r.FieldOfEducation.String, OccupationIdentifier: r.OccupationIdentifier.String, Active: r.Active,
		},
	}

	if r.NominalHours.Valid {
		h := int(r.NominalHours.Int32)
		p.NominalHours = &h
	}

	if r.Vocational.Valid {
		v := r.Vocational.Bool
		p.Vocational = &v
	}

	return p
}

func text(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

func int4(n *int) pgtype.Int4 {
	if n == nil {
		return pgtype.Int4{}
	}

	return pgtype.Int4{Int32: int32(*n), Valid: true} //nolint:gosec // validated to 0..6000
}

func boolean(b *bool) pgtype.Bool {
	if b == nil {
		return pgtype.Bool{}
	}

	return pgtype.Bool{Bool: *b, Valid: true}
}
