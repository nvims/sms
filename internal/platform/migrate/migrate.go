// Package migrate applies the database migrations embedded in the binary.
//
// Migrations are plain SQL files in sql/, named NNNNN_description.sql and
// applied in order. They run only through the explicit `sms migrate`
// command, never automatically at startup. A PostgreSQL advisory lock stops
// two migration runs from overlapping.
//
// sqlc reads the schema from these migrations, so the go:generate line that
// regenerates every module's query code (see sqlc.yaml) lives here.
package migrate

//go:generate go tool sqlc generate -f ../../../sqlc.yaml

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// VersionTable records which migrations have been applied. It sits in the
// public schema because it must exist before the first migration runs.
const VersionTable = "schema_migrations"

//go:embed sql/*.sql
var embedded embed.FS

// Up applies every pending migration using a connection from pool.
func Up(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger) error {
	db := stdlib.OpenDBFromPool(pool)
	defer func() { _ = db.Close() }() // releases the pool's connection; the pool stays open

	p, err := newProvider(db, log)
	if err != nil {
		return err
	}

	results, err := p.Up(ctx)
	if err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}

	for _, r := range results {
		log.InfoContext(ctx, "migration applied",
			slog.Int64("version", r.Source.Version),
			slog.String("file", r.Source.Path),
			slog.Duration("duration", r.Duration))
	}

	version, err := p.GetDBVersion(ctx)
	if err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}

	log.InfoContext(ctx, "database schema up to date",
		slog.Int64("version", version), slog.Int("applied", len(results)))

	return nil
}

func newProvider(db *sql.DB, log *slog.Logger) (*goose.Provider, error) {
	files, err := fs.Sub(embedded, "sql")
	if err != nil {
		return nil, fmt.Errorf("open embedded migrations: %w", err)
	}

	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return nil, fmt.Errorf("create migration lock: %w", err)
	}

	p, err := goose.NewProvider(goose.DialectPostgres, db, files,
		goose.WithTableName(VersionTable),
		goose.WithSessionLocker(locker),
		goose.WithDisableGlobalRegistry(true),
		goose.WithSlog(log),
	)
	if err != nil {
		return nil, fmt.Errorf("create migration provider: %w", err)
	}

	return p, nil
}
