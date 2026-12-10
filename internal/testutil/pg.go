// Package testutil holds shared test helpers.
package testutil

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"sync"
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
	return createDB(t, RequirePG(t), "")
}

// NewDBFrom returns the URL of a database for this test alone that starts as
// a copy of a template. The template is made once per test server by running
// setup on an empty database, and is found again by key, so key must change
// whenever what setup does changes: build it from the content setup applies.
// Copying is much cheaper than running setup, which is the point.
func NewDBFrom(t *testing.T, key string, setup func(context.Context, *pgxpool.Pool) error) string {
	t.Helper()
	admin := RequirePG(t)
	sum := sha256.Sum256([]byte(key))
	template := templatePrefix + hex.EncodeToString(sum[:8])

	once, _ := templates.LoadOrStore(template, new(sync.Once))
	var err error
	once.(*sync.Once).Do(func() { err = ensureTemplate(t.Context(), admin, template, setup) })
	if err != nil {
		// A later test in this process must try again, not copy nothing.
		templates.Delete(template)
		t.Fatalf("prepare template database: %v", err)
	}
	return createDB(t, admin, template)
}

const templatePrefix = "toolrack_tmpl_"

// templates holds one sync.Once per template this process has made sure of.
var templates sync.Map

// ensureTemplate makes the template unless it exists. Packages are tested in
// separate processes at the same time, so an advisory lock on the server
// decides which one builds it. It is built under another name and renamed
// when complete, so a build that died halfway is never copied.
func ensureTemplate(ctx context.Context, admin, template string, setup func(context.Context, *pgxpool.Pool) error) error {
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		return err
	}
	// Closing the connection releases the lock.
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock(hashtext($1))", templatePrefix); err != nil {
		return err
	}

	var exists bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", template).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}

	// Templates left by other content, such as an earlier set of migrations.
	// One still being copied is in use and stays; the error is not ours.
	rows, err := conn.Query(ctx, "SELECT datname FROM pg_database WHERE datname LIKE $1", templatePrefix+"%")
	if err != nil {
		return err
	}
	stale, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, name := range stale {
		_, _ = conn.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize())
	}

	building := pgx.Identifier{template + "_building"}.Sanitize()
	if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+building+" WITH (FORCE)"); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+building); err != nil {
		return err
	}
	dsn, err := withDatabase(admin, template+"_building")
	if err != nil {
		return err
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return err
	}
	err = setup(ctx, pool)
	// A database with a session open cannot be renamed or copied.
	pool.Close()
	if err != nil {
		return err
	}
	_, err = conn.Exec(ctx, "ALTER DATABASE "+building+" RENAME TO "+pgx.Identifier{template}.Sanitize())
	return err
}

// createDB creates a database for one test, empty or copied from template,
// and drops it when the test ends.
func createDB(t *testing.T, admin, template string) string {
	t.Helper()
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatalf("generate database name: %v", err)
	}
	name := "toolrack_test_" + hex.EncodeToString(suffix)
	quoted := pgx.Identifier{name}.Sanitize()

	// CREATE DATABASE cannot take a placeholder; the names are generated here.
	exec := func(ctx context.Context, sql string) error {
		conn, err := pgx.Connect(ctx, admin)
		if err != nil {
			return err
		}
		defer func() { _ = conn.Close(ctx) }()
		_, err = conn.Exec(ctx, sql)
		return err
	}
	create := "CREATE DATABASE " + quoted
	if template != "" {
		create += " TEMPLATE " + pgx.Identifier{template}.Sanitize()
	}
	if err := exec(t.Context(), create); err != nil {
		t.Fatalf("create test database: %v", err)
	}
	t.Cleanup(func() {
		// t.Context is cancelled by now.
		if err := exec(context.Background(), "DROP DATABASE IF EXISTS "+quoted+" WITH (FORCE)"); err != nil {
			t.Errorf("drop test database: %v", err)
		}
	})

	dsn, err := withDatabase(admin, name)
	if err != nil {
		t.Fatalf("%s is not a URL", TestDSNEnv)
	}
	return dsn
}

// withDatabase returns the server's URL pointed at another database.
func withDatabase(admin, name string) (string, error) {
	u, err := url.Parse(admin)
	if err != nil {
		return "", err
	}
	u.Path = "/" + name
	return u.String(), nil
}

// NewPool returns a pool on a database created by NewDB. The pool is closed
// when the test ends.
func NewPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return open(t, NewDB(t))
}

// NewPoolFrom returns a pool on a database created by NewDBFrom. The pool is
// closed when the test ends.
func NewPoolFrom(t *testing.T, key string, setup func(context.Context, *pgxpool.Pool) error) *pgxpool.Pool {
	t.Helper()
	return open(t, NewDBFrom(t, key, setup))
}

func open(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("open test pool: %v", err)
	}
	cfg.ConnConfig.Tracer = &Trace{}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatalf("open test pool: %v", err)
	}
	// Registered after the database's cleanup, so it runs first.
	t.Cleanup(pool.Close)
	return pool
}
