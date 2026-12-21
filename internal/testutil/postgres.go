// Package testutil holds shared test helpers.
//
// NewPostgres gives each test its own freshly migrated database. One
// postgres:16-alpine container is started per test binary (package) and
// reaped by testcontainers when the process exits; each call clones a
// migrated template database, which takes milliseconds. Tests are skipped
// when Docker is unavailable. Set TEST_DATABASE_URL to use an existing
// server instead of a container (the role needs CREATEDB). -short skips.
package testutil

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/Divanshu0212/acciojob/internal/db"
)

const templateDB = "ndr_template"

var (
	setupOnce sync.Once
	setupErr  error
	adminDSN  string     // DSN of the maintenance database on the test server
	createMu  sync.Mutex // CREATE DATABASE ... TEMPLATE needs exclusive access to the template
)

// NewPostgres returns a pool and DSN for a new, fully migrated, empty
// database that is dropped when the test ends.
func NewPostgres(t testing.TB) (*pgxpool.Pool, string) {
	t.Helper()
	if testing.Short() {
		t.Skip("testutil: skipping database test in -short mode")
	}
	if os.Getenv("TEST_DATABASE_URL") == "" {
		if tt, ok := t.(*testing.T); ok {
			testcontainers.SkipIfProviderIsNotHealthy(tt)
		}
	}
	setupOnce.Do(func() { setupErr = setup() })
	if setupErr != nil {
		t.Fatalf("testutil: postgres setup: %v", setupErr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	name := "t_" + randHex(8)
	createMu.Lock()
	err := execAdmin(ctx, fmt.Sprintf("CREATE DATABASE %s TEMPLATE %s", name, templateDB))
	createMu.Unlock()
	if err != nil {
		t.Fatalf("testutil: create database: %v", err)
	}
	dsn, err := withDatabase(adminDSN, name)
	if err != nil {
		t.Fatalf("testutil: %v", err)
	}
	pool, err := db.NewPool(ctx, dsn)
	if err != nil {
		t.Fatalf("testutil: open pool: %v", err)
	}
	t.Cleanup(func() {
		pool.Close()
		dropCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = execAdmin(dropCtx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", name))
	})
	return pool, dsn
}

func setup() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	if dsn := os.Getenv("TEST_DATABASE_URL"); dsn != "" {
		adminDSN = dsn
	} else {
		ctr, err := tcpostgres.Run(ctx, "postgres:16-alpine",
			tcpostgres.WithDatabase("postgres"),
			tcpostgres.WithUsername("test"),
			tcpostgres.WithPassword("test"),
			tcpostgres.BasicWaitStrategies(),
		)
		if err != nil {
			return fmt.Errorf("start container: %w", err)
		}
		// No explicit Terminate: the container is shared by every test in
		// this binary and the testcontainers reaper removes it on exit.
		adminDSN, err = ctr.ConnectionString(ctx, "sslmode=disable")
		if err != nil {
			return fmt.Errorf("connection string: %w", err)
		}
	}

	if err := execAdmin(ctx, "DROP DATABASE IF EXISTS "+templateDB+" WITH (FORCE)"); err != nil {
		return err
	}
	if err := execAdmin(ctx, "CREATE DATABASE "+templateDB); err != nil {
		return err
	}
	tmplDSN, err := withDatabase(adminDSN, templateDB)
	if err != nil {
		return err
	}
	pool, err := db.NewPool(ctx, tmplDSN)
	if err != nil {
		return err
	}
	defer pool.Close() // the template must have no open connections when cloned
	return db.Migrate(ctx, pool, nil)
}

func execAdmin(ctx context.Context, sql string) error {
	conn, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		return fmt.Errorf("connect admin: %w", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if _, err := conn.Exec(ctx, sql); err != nil {
		return fmt.Errorf("%s: %w", sql, err)
	}
	return nil
}

func withDatabase(dsn, name string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("parse dsn: %w", err)
	}
	u.Path = "/" + name
	return u.String(), nil
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
