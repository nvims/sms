package migrate_test

import (
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nvims/sms/internal/platform/dbtest"
	"github.com/nvims/sms/internal/platform/migrate"
)

// TestIntegrationOfferingsBackfill checks that migration 00006 gives every
// product that already exists its default offering (ADR 0010).
func TestIntegrationOfferingsBackfill(t *testing.T) {
	t.Parallel()

	pool, err := pgxpool.New(t.Context(), dbtest.EmptyURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	if err := migrate.UpTo(t.Context(), pool, 5); err != nil {
		t.Fatal(err)
	}

	program, subject := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO catalogue.training_products (id, kind, reference_number, name, nominal_hours)
		VALUES ($1, 'program', 'BSB50120', 'Diploma of Business', 1200),
		       ($2, 'subject', 'BSBOPS501', 'Manage business resources', NULL)`, program, subject); err != nil {
		t.Fatal(err)
	}

	if err := migrate.Up(t.Context(), pool, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}

	rows, err := pool.Query(t.Context(), `SELECT id, product_id FROM catalogue.offerings`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	got := map[uuid.UUID]uuid.UUID{}

	for rows.Next() {
		var id, product uuid.UUID
		if err := rows.Scan(&id, &product); err != nil {
			t.Fatal(err)
		}

		if id.Version() != 7 {
			t.Errorf("offering %s for %s is not a UUIDv7", id, product)
		}

		got[product] = id
	}

	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	if len(got) != 2 || got[program] == uuid.Nil || got[subject] == uuid.Nil {
		t.Errorf("offerings by product = %v, want one each for %s and %s", got, program, subject)
	}
}
