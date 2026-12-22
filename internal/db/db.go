// Package db owns the Postgres connection pool and schema migrations.
//
// Migrations live in internal/db/migrations as goose SQL files, embedded in
// the binary and applied at startup by Migrate. Add a new file per change:
// NNNN_short_name.sql (next free number, zero-padded to 4 digits) with
// "-- +goose Up" / "-- +goose Down" sections. Never edit a migration that
// has been merged; add a new one. Wrap multi-statement PL/pgSQL bodies in
// "-- +goose StatementBegin" / "-- +goose StatementEnd".
package db

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Migrations returns the embedded migration files (rooted at the migrations dir).
func Migrations() fs.FS {
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		panic(err) // impossible: the directory is embedded at compile time
	}
	return sub
}

// neonPooler matches the host of Neon's pooled connection string.
var neonPooler = regexp.MustCompile(`(@|host=)(ep-[a-z0-9-]+?)-pooler(\.[a-z0-9.-]*neon\.tech)`)

// DirectDSN replaces Neon's pooled address with the direct one, and reports
// whether it did. The job queue listens for notifications and migrations take
// a session lock; neither works through a transaction pooler. Neon shows the
// pooled address by default, so this is the string people paste.
func DirectDSN(dsn string) (string, bool) {
	out := neonPooler.ReplaceAllString(dsn, "$1$2$3")
	return out, out != dsn
}

// NewPool parses dsn, opens a pgx pool and pings it.
func NewPool(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("db: parse DATABASE_URL: %w", err)
	}
	if cfg.MaxConns < 10 {
		cfg.MaxConns = 10
	}
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.HealthCheckPeriod = 30 * time.Second
	cfg.ConnConfig.RuntimeParams["timezone"] = "UTC"
	cfg.ConnConfig.RuntimeParams["application_name"] = "ndr-rescue"

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("db: open pool: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("db: ping: %w", err)
	}
	return pool, nil
}

// Migrate applies all pending embedded migrations. A Postgres session
// advisory lock serialises concurrent starters (e.g. two replicas).
func Migrate(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger) error {
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer func() { _ = sqlDB.Close() }() // releases borrowed conns; the pool stays open

	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return fmt.Errorf("db: migration locker: %w", err)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, Migrations(),
		goose.WithSessionLocker(locker))
	if err != nil {
		return fmt.Errorf("db: migration provider: %w", err)
	}
	results, err := provider.Up(ctx)
	if err != nil {
		return fmt.Errorf("db: migrate up: %w", err)
	}
	if log != nil {
		for _, r := range results {
			log.Info("migration applied", "version", r.Source.Version, "file", r.Source.Path,
				"duration_ms", r.Duration.Milliseconds())
		}
		if v, err := provider.GetDBVersion(ctx); err == nil {
			log.Info("schema ready", "version", v)
		}
	}
	return nil
}
