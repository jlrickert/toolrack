package migrations_test

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/migrations"
	"github.com/jlrickert/toolrack/internal/testutil"
)

// extFS is an extension's migration set: it owns its own schema.
var extFS = fstest.MapFS{
	"00001_init.sql": {Data: []byte(`-- +goose Up
CREATE SCHEMA example_ext;
CREATE TABLE example_ext.thing (id bigint PRIMARY KEY);

-- +goose Down
DROP SCHEMA example_ext CASCADE;
`)},
	"00002_more.sql": {Data: []byte(`-- +goose Up
ALTER TABLE example_ext.thing ADD COLUMN note text;

-- +goose Down
ALTER TABLE example_ext.thing DROP COLUMN note;
`)},
}

func TestStatusOnAnUnmigratedDatabaseWritesNothing(t *testing.T) {
	pool := testutil.NewPool(t)
	ctx := t.Context()

	statuses, err := migrations.Status(ctx, pool, migrations.Core())
	require.NoError(t, err)
	require.Equal(t, "core", statuses[0].Name)
	require.Zero(t, statuses[0].Version)
	require.Positive(t, statuses[0].Pending)

	pending, err := migrations.Pending(ctx, pool, migrations.Core())
	require.NoError(t, err)
	require.Equal(t, []string{"core"}, pending)

	var exists bool
	require.NoError(t, pool.QueryRow(ctx,
		"SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)", migrations.Schema).Scan(&exists))
	require.False(t, exists, "reading status must not create the schema")
}

func TestUpIsIdempotent(t *testing.T) {
	pool := testutil.NewPool(t)
	ctx := t.Context()

	require.NoError(t, migrations.Up(ctx, pool, migrations.Core()))
	require.NoError(t, migrations.Up(ctx, pool, migrations.Core()))

	statuses, err := migrations.Status(ctx, pool, migrations.Core())
	require.NoError(t, err)
	require.GreaterOrEqual(t, statuses[0].Version, int64(1))
	require.Zero(t, statuses[0].Pending)

	pending, err := migrations.Pending(ctx, pool, migrations.Core())
	require.NoError(t, err)
	require.Empty(t, pending)

	var n int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM toolrack.instance").Scan(&n))
	require.Equal(t, 1, n)
}

func TestExtensionSetIsVersionedSeparately(t *testing.T) {
	pool := testutil.NewPool(t)
	ctx := t.Context()
	ext, err := migrations.Extension("example", extFS)
	require.NoError(t, err)

	// The core alone first: the extension's set is then the only one pending.
	require.NoError(t, migrations.Up(ctx, pool, migrations.Core()))
	pending, err := migrations.Pending(ctx, pool, migrations.Core(), ext)
	require.NoError(t, err)
	require.Equal(t, []string{"example"}, pending)

	require.NoError(t, migrations.Up(ctx, pool, migrations.Core(), ext))
	statuses, err := migrations.Status(ctx, pool, migrations.Core(), ext)
	require.NoError(t, err)
	require.Equal(t, migrations.SetStatus{Name: "example", Version: 2, Pending: 0}, statuses[1])
	require.Zero(t, statuses[0].Pending)

	for _, table := range []string{"toolrack.goose_db_version", "toolrack.goose_db_version_example", "example_ext.thing"} {
		var exists bool
		require.NoError(t, pool.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", table).Scan(&exists))
		require.True(t, exists, table)
	}
}
