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

// Audit reasons for changes to a product's units.
const (
	reasonUnitAdded   = "unit_added"
	reasonUnitChanged = "unit_changed"
	reasonUnitRemoved = "unit_removed"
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

// ProductSource looks training products up in an external register, such
// as training.gov.au, by code. The catalogue is entered by hand for now
// (ADR 0009); an implementation belongs in its own integration package.
type ProductSource interface {
	LookupProduct(ctx context.Context, code string) (NewProduct, error)
}

// List returns the products matching f, ordered by code, and whether more
// than MaxListed matched.
func (s *Service) List(ctx context.Context, f Filter) ([]Product, bool, error) {
	p := problems{}

	if f.Kind != "" && !f.Kind.Valid() {
		p.add("kind", "Choose a kind of training product.")
	}

	query := normaliseTitle(f.Query)
	if len([]rune(query)) > maxQuery {
		p.add("q", fmt.Sprintf("Search for at most %d characters.", maxQuery))
	}

	if err := p.err(); err != nil {
		return nil, false, err
	}

	params := cataloguedb.ListProductsParams{IncludeInactive: f.IncludeInactive, MaxRows: MaxListed + 1}
	if f.Kind != "" {
		params.Kind = pgtype.Text{String: string(f.Kind), Valid: true}
	}

	if query != "" {
		params.Pattern = pgtype.Text{String: likePattern(query), Valid: true}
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

// Get returns a product with its units, or the products that include it.
// It does not audit the view: handlers that show the record to someone call
// recordViewed.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Detail, error) {
	row, err := s.q.GetProduct(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Detail{}, ErrNotFound
	}

	if err != nil {
		return Detail{}, fmt.Errorf("get training product: %w", err)
	}

	d := Detail{Product: product(row)}

	if d.Kind.HasUnits() {
		units, err := s.q.ListProductUnits(ctx, id)
		if err != nil {
			return Detail{}, fmt.Errorf("list units: %w", err)
		}

		for _, u := range units {
			d.Units = append(d.Units, Member{Product: product(cataloguedb.CatalogueTrainingProduct{
				ID: u.ID, Code: u.Code, Title: u.Title, Kind: u.Kind, Active: u.Active, CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt,
			}), Core: u.Core})
		}

		return d, nil
	}

	parents, err := s.q.ListProductsContaining(ctx, id)
	if err != nil {
		return Detail{}, fmt.Errorf("list products containing unit: %w", err)
	}

	for _, u := range parents {
		d.PartOf = append(d.PartOf, Member{Product: product(cataloguedb.CatalogueTrainingProduct{
			ID: u.ID, Code: u.Code, Title: u.Title, Kind: u.Kind, Active: u.Active, CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt,
		}), Core: u.Core})
	}

	return d, nil
}

// ByCode returns the product with the given code. Other modules use it to
// refer to a product by its ID.
func (s *Service) ByCode(ctx context.Context, code string) (Product, error) {
	row, err := s.q.GetProductByCode(ctx, NormaliseCode(code))
	if errors.Is(err, pgx.ErrNoRows) {
		return Product{}, ErrNotFound
	}

	if err != nil {
		return Product{}, fmt.Errorf("get training product by code: %w", err)
	}

	return product(row), nil
}

// Create adds a product. It returns a *ValidationError for bad input and
// ErrCodeTaken if the code is in use. The record.created audit event is
// written in the same transaction.
func (s *Service) Create(ctx context.Context, n NewProduct) (Product, error) {
	n, err := n.validate()
	if err != nil {
		return Product{}, err
	}

	var created Product

	err = s.inTx(ctx, func(q *cataloguedb.Queries, tx pgx.Tx) error {
		row, err := q.InsertProduct(ctx, cataloguedb.InsertProductParams{
			ID: uuid.Must(uuid.NewV7()), Code: n.Code, Title: n.Title, Kind: string(n.Kind),
		})
		if err != nil {
			return err //nolint:wrapcheck // checked for a unique violation below
		}

		created = product(row)

		return s.audit(ctx, tx, audit.Event{
			Type: audit.RecordCreated, RecordID: created.ID, Fields: []string{"code", "title", "kind"},
		})
	})

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return Product{}, ErrCodeTaken
	}

	if err != nil {
		return Product{}, fmt.Errorf("create training product: %w", err)
	}

	return created, nil
}

// Update changes a product's title or whether it is offered. The code and
// kind never change. A record.changed audit event naming the changed fields
// is written in the same transaction; nothing is written if nothing changed.
func (s *Service) Update(ctx context.Context, id uuid.UUID, c Changes) (Product, error) {
	var updated Product

	err := s.inTx(ctx, func(q *cataloguedb.Queries, tx pgx.Tx) error {
		row, err := q.GetProductForUpdate(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}

		if err != nil {
			return fmt.Errorf("get training product: %w", err)
		}

		next, changed, err := c.apply(product(row))
		if err != nil {
			return err
		}

		if len(changed) == 0 {
			updated = product(row)

			return nil
		}

		row, err = q.UpdateProduct(ctx, cataloguedb.UpdateProductParams{ID: id, Title: next.Title, Active: next.Active})
		if err != nil {
			return fmt.Errorf("update training product: %w", err)
		}

		updated = product(row)

		return s.audit(ctx, tx, audit.Event{Type: audit.RecordChanged, RecordID: id, Fields: changed})
	})

	return updated, err
}

// SetUnit adds the unit to a qualification or skill set, or changes whether
// it is core. Every unit of a skill set is core. It returns ErrNotFound if
// either product does not exist, and a *ValidationError if the kinds do not
// fit.
func (s *Service) SetUnit(ctx context.Context, productID, unitID uuid.UUID, core bool) error {
	return s.inTx(ctx, func(q *cataloguedb.Queries, tx pgx.Tx) error {
		// Lock the product so concurrent changes to its units are audited in
		// order.
		prod, err := q.GetProductForUpdate(ctx, productID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}

		if err != nil {
			return fmt.Errorf("get training product: %w", err)
		}

		unit, err := q.GetProduct(ctx, unitID)
		if errors.Is(err, pgx.ErrNoRows) {
			return &ValidationError{Fields: map[string]string{"unit": "There is no such unit in the catalogue."}}
		}

		if err != nil {
			return fmt.Errorf("get unit: %w", err)
		}

		p := problems{}

		switch {
		case !Kind(prod.Kind).HasUnits():
			p.add("unit", "Only qualifications and skill sets are made up of units.")
		case Kind(unit.Kind) != KindUnit:
			p.add("unit", unit.Code+" is not a unit of competency.")
		case Kind(prod.Kind) == KindSkillSet && !core:
			p.add("core", "Every unit of a skill set is core.")
		}

		if err := p.err(); err != nil {
			return err
		}

		prev, err := q.UpsertProductUnit(ctx, cataloguedb.UpsertProductUnitParams{ProductID: productID, UnitID: unitID, Core: core})
		if err != nil {
			return fmt.Errorf("set unit: %w", err)
		}

		reason := reasonUnitAdded

		if prev.Existed {
			if prev.PreviousCore == core {
				return nil // no change; nothing to record
			}

			reason = reasonUnitChanged
		}

		if err := q.TouchProduct(ctx, productID); err != nil {
			return fmt.Errorf("touch training product: %w", err)
		}

		return s.audit(ctx, tx, audit.Event{
			Type: audit.RecordChanged, RecordID: productID, Fields: []string{"units"}, Reason: reason,
		})
	})
}

// RemoveUnit takes a unit out of a qualification or skill set. It returns
// ErrNotFound if the unit was not part of it.
func (s *Service) RemoveUnit(ctx context.Context, productID, unitID uuid.UUID) error {
	return s.inTx(ctx, func(q *cataloguedb.Queries, tx pgx.Tx) error {
		if _, err := q.GetProductForUpdate(ctx, productID); errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return fmt.Errorf("get training product: %w", err)
		}

		n, err := q.DeleteProductUnit(ctx, cataloguedb.DeleteProductUnitParams{ProductID: productID, UnitID: unitID})
		if err != nil {
			return fmt.Errorf("remove unit: %w", err)
		}

		if n == 0 {
			return ErrNotFound
		}

		if err := q.TouchProduct(ctx, productID); err != nil {
			return fmt.Errorf("touch training product: %w", err)
		}

		return s.audit(ctx, tx, audit.Event{
			Type: audit.RecordChanged, RecordID: productID, Fields: []string{"units"}, Reason: reasonUnitRemoved,
		})
	})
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
	return Product{
		ID: r.ID, Code: r.Code, Title: r.Title, Kind: Kind(r.Kind), Active: r.Active,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}
