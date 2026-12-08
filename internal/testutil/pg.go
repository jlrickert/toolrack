// Package testutil holds shared test helpers.
package testutil

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jlrickert/cli-toolkit/toolkit"
)

// TestDSNEnv names the PostgreSQL server database tests run against.
// `mise run test` leaves it unset, so those tests skip; `mise run test:pg`
// sets it.
const TestDSNEnv = "TEST_DATABASE_URL"

// RequirePG returns the test server's URL, or skips the test when
// TEST_DATABASE_URL is unset. Tests that need it are named *_pg_test.go.
func RequirePG(t *testing.T) string {
	t.Helper()
	rt, err := toolkit.NewRuntime()
	if err != nil {
		t.Fatalf("create runtime: %v", err)
	}
	dsn := rt.Get(TestDSNEnv)
	if dsn == "" {
		t.Skipf("%s not set; run via mise run test:pg", TestDSNEnv)
	}
	return dsn
}

// NewDB creates an empty database for this test alone on the test server and
// returns its URL. The database is dropped when the test ends. It skips the
// test when TEST_DATABASE_URL is unset.
func NewDB(t *testing.T) string {
	t.Helper()
	admin := RequirePG(t)

	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatalf("generate database name: %v", err)
	}
	name := "toolrack_test_" + hex.EncodeToString(suffix)
	quoted := pgx.Identifier{name}.Sanitize()

	// CREATE DATABASE cannot take a placeholder; the name is generated above.
	exec := func(ctx context.Context, sql string) error {
		conn, err := pgx.Connect(ctx, admin)
		if err != nil {
			return err
		}
		defer func() { _ = conn.Close(ctx) }()
		_, err = conn.Exec(ctx, sql)
		return err
	}
	if err := exec(t.Context(), "CREATE DATABASE "+quoted); err != nil {
		t.Fatalf("create test database: %v", err)
	}
	t.Cleanup(func() {
		// t.Context is cancelled by now.
		if err := exec(context.Background(), "DROP DATABASE IF EXISTS "+quoted+" WITH (FORCE)"); err != nil {
			t.Errorf("drop test database: %v", err)
		}
	})

	u, err := url.Parse(admin)
	if err != nil {
		t.Fatalf("%s is not a URL", TestDSNEnv)
	}
	u.Path = "/" + name
	return u.String()
}

// NewPool returns a pool on a database created by NewDB. The pool is closed
// when the test ends.
func NewPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), NewDB(t))
	if err != nil {
		t.Fatalf("open test pool: %v", err)
	}
	// Registered after NewDB's cleanup, so it runs first.
	t.Cleanup(pool.Close)
	return pool
}
