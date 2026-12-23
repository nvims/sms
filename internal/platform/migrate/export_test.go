package migrate

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

// UpTo applies migrations up to and including version, for tests of a
// migration's effect on existing data.
func UpTo(ctx context.Context, pool *pgxpool.Pool, version int64) error {
	db := stdlib.OpenDBFromPool(pool)
	defer func() { _ = db.Close() }()

	p, err := newProvider(db, slog.New(slog.DiscardHandler))
	if err != nil {
		return err
	}

	_, err = p.UpTo(ctx, version)

	return err //nolint:wrapcheck // test helper
}
