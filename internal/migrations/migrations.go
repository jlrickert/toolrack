// Package migrations owns toolrack's versioned database schema. The SQL is
// embedded, so the binary has no runtime filesystem dependency.
//
// Migrations come in sets. The core set lives in sql/ and owns the PostgreSQL
// schema `toolrack`. A downstream build's extension can add a set of its own;
// every set has its own goose version table inside `toolrack`, so their
// version numbers are independent.
//
// A migration that is in a release is never edited. Add a new one.
// Migrations no release has yet may be folded into one before the next.
package migrations

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"regexp"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

//go:embed sql/*.sql
var embedded embed.FS

// Schema is the PostgreSQL schema the core owns. It also holds every set's
// version table.
const Schema = "toolrack"

// CoreName is the name of the core set.
const CoreName = "core"

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Set is one independently versioned group of migrations.
type Set struct {
	// Name identifies the set in output and errors.
	Name string
	// FS holds goose SQL migration files at its root.
	FS fs.FS
	// VersionTable is the schema-qualified goose version table.
	VersionTable string
}

// Core returns the core migration set.
func Core() Set {
	sub, err := fs.Sub(embedded, "sql")
	if err != nil {
		// The directory is embedded at build time; this cannot fail.
		panic(err)
	}
	return Set{Name: CoreName, FS: sub, VersionTable: Schema + ".goose_db_version"}
}

// ValidName reports whether name may name an extension set. The name becomes
// part of a table identifier, so it is restricted to lower-case letters,
// digits, and underscores, and "core" is reserved.
func ValidName(name string) bool {
	return name != CoreName && namePattern.MatchString(name)
}

// Extension returns the set for an extension's migrations. It fails when name
// is not a ValidName.
func Extension(name string, fsys fs.FS) (Set, error) {
	if !ValidName(name) {
		return Set{}, fmt.Errorf("migrations: invalid extension name %q: want lower-case letters, digits, and underscores, starting with a letter", name)
	}
	return Set{Name: name, FS: fsys, VersionTable: Schema + ".goose_db_version_" + name}, nil
}

// SetStatus is the state of one set in a database.
type SetStatus struct {
	Name string
	// Version is the newest applied migration, 0 when none is applied.
	Version int64
	// Pending counts migrations that have not been applied.
	Pending int
}

// Up creates the toolrack schema if needed and applies every pending
// migration, set by set in the order given.
func Up(ctx context.Context, pool *pgxpool.Pool, sets ...Set) error {
	// Schema is a constant, not input.
	if _, err := pool.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+Schema); err != nil {
		return fmt.Errorf("migrations: create schema: %w", err)
	}
	return each(pool, sets, func(set Set, p *goose.Provider) error {
		if _, err := p.Up(ctx); err != nil {
			return fmt.Errorf("migrations: %s: up: %w", set.Name, err)
		}
		return nil
	})
}

// Status reports each set's applied version and pending count without
// changing the database. A database that was never migrated reports version 0
// with every migration pending.
func Status(ctx context.Context, pool *pgxpool.Pool, sets ...Set) ([]SetStatus, error) {
	out := make([]SetStatus, 0, len(sets))
	for _, set := range sets {
		st, err := status(ctx, pool, set)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

// Pending returns the names of the sets that have unapplied migrations.
func Pending(ctx context.Context, pool *pgxpool.Pool, sets ...Set) ([]string, error) {
	statuses, err := Status(ctx, pool, sets...)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, st := range statuses {
		if st.Pending > 0 {
			names = append(names, st.Name)
		}
	}
	return names, nil
}

// status reads the version table directly. goose's own status calls create
// the version table when it is missing, and reading must not write: the
// runtime role may not be allowed to.
func status(ctx context.Context, pool *pgxpool.Pool, set Set) (SetStatus, error) {
	st := SetStatus{Name: set.Name}
	var sources []*goose.Source
	err := each(pool, []Set{set}, func(_ Set, p *goose.Provider) error {
		sources = p.ListSources()
		return nil
	})
	if err != nil {
		return st, err
	}

	var exists bool
	if err := pool.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", set.VersionTable).Scan(&exists); err != nil {
		return st, fmt.Errorf("migrations: %s: look up version table: %w", set.Name, err)
	}
	applied := map[int64]bool{}
	if exists {
		// VersionTable is built from a constant and a validated name.
		rows, err := pool.Query(ctx, "SELECT version_id FROM "+set.VersionTable+" WHERE is_applied")
		if err != nil {
			return st, fmt.Errorf("migrations: %s: read version table: %w", set.Name, err)
		}
		defer rows.Close()
		for rows.Next() {
			var v int64
			if err := rows.Scan(&v); err != nil {
				return st, fmt.Errorf("migrations: %s: read version table: %w", set.Name, err)
			}
			applied[v] = true
		}
		if err := rows.Err(); err != nil {
			return st, fmt.Errorf("migrations: %s: read version table: %w", set.Name, err)
		}
	}
	for _, src := range sources {
		if !applied[src.Version] {
			st.Pending++
		} else if src.Version > st.Version {
			st.Version = src.Version
		}
	}
	return st, nil
}

// each runs fn with a goose provider for every set.
func each(pool *pgxpool.Pool, sets []Set, fn func(Set, *goose.Provider) error) error {
	db := stdlib.OpenDBFromPool(pool)
	defer func() { _ = db.Close() }()
	for _, set := range sets {
		p, err := goose.NewProvider(goose.DialectPostgres, db, set.FS,
			goose.WithTableName(set.VersionTable),
			// Only the SQL files in set.FS count; Go migrations registered
			// globally by some other package must not leak into a set.
			goose.WithDisableGlobalRegistry(true),
		)
		if err != nil {
			return fmt.Errorf("migrations: %s: %w", set.Name, err)
		}
		if err := fn(set, p); err != nil {
			return err
		}
	}
	return nil
}
