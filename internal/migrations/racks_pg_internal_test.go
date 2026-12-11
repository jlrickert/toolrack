package migrations

import (
	"context"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/testutil"
)

// Migration 10 moves a tool's mode into a rack. This starts from a database
// at migration 9 with two people's tools and tokens in it.
func TestRacksMigrationMovesModesIntoTheDefaultRack(t *testing.T) {
	pool := testutil.NewPool(t)
	ctx := t.Context()
	to := func(version int64) {
		t.Helper()
		require.NoError(t, each(pool, []Set{Core()}, func(_ Set, p *goose.Provider) error {
			current, err := p.GetDBVersion(ctx)
			if err != nil {
				return err
			}
			if current > version {
				_, err = p.DownTo(ctx, version)
				return err
			}
			_, err = p.UpTo(ctx, version)
			return err
		}))
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, sql, args...)
		require.NoError(t, err)
	}
	count := func(sql string, args ...any) (n int) {
		t.Helper()
		require.NoError(t, pool.QueryRow(context.WithoutCancel(ctx), sql, args...).Scan(&n))
		return n
	}

	exec("CREATE SCHEMA IF NOT EXISTS " + Schema)
	to(9)
	exec(`INSERT INTO toolrack.users (username) VALUES ('pat'), ('sam')`)
	exec(`INSERT INTO toolrack.namespaces (kind, name, user_id) SELECT 'personal', username, id FROM toolrack.users`)
	exec(`INSERT INTO toolrack.connections (namespace_id, name, kind, address)
		SELECT id, 'notes', 'remote', 'https://mcp.example.com' FROM toolrack.namespaces`)
	exec(`INSERT INTO toolrack.tools (connection_id, name, input_schema, accepted_schema, hash, accepted_hash, mode)
		SELECT c.id, v.name, '{}', '{}', 'h', 'h', v.mode FROM toolrack.connections c,
			(VALUES ('read', 'direct'), ('search', 'direct'), ('write', 'hidden')) AS v (name, mode)`)
	exec(`INSERT INTO toolrack.tokens (user_id, name, token_hash, prefix)
		SELECT id, 'agent', 'hash-' || username, 'trk_' FROM toolrack.users`)
	exec(`INSERT INTO toolrack.calls (namespace_id, user_id, connection_id, tool, args_hash, outcome, duration_ms)
		SELECT c.namespace_id, n.user_id, c.id, 'read', 'h', 'ok', 1
		FROM toolrack.connections c JOIN toolrack.namespaces n ON n.id = c.namespace_id`)

	direct := `SELECT count(*) FROM toolrack.rack_tools rt
		JOIN toolrack.racks r ON r.id = rt.rack_id
		JOIN toolrack.tools t ON t.id = rt.tool_id
		JOIN toolrack.connections c ON c.id = t.connection_id
		WHERE r.name = 'default' AND r.namespace_id = c.namespace_id AND rt.mode = 'direct'`

	to(10)
	require.Equal(t, 2, count(`SELECT count(*) FROM toolrack.racks WHERE name = 'default'`), "one default rack each")
	require.Equal(t, 4, count(direct+` AND t.name IN ('read', 'search')`), "what was direct is in its own namespace's default rack")
	require.Equal(t, 4, count(`SELECT count(*) FROM toolrack.rack_tools`), "and what was hidden is in none")
	require.Equal(t, 2, count(`SELECT count(*) FROM toolrack.tokens k JOIN toolrack.racks r ON r.id = k.rack_id
		JOIN toolrack.namespaces n ON n.id = r.namespace_id WHERE n.user_id = k.user_id AND r.name = 'default'`),
		"a token made before racks is for its person's default")
	require.Equal(t, 2, count(`SELECT count(*) FROM toolrack.calls WHERE rack_id IS NULL`), "an old call names no rack")
	_, err := pool.Exec(ctx, `SELECT mode FROM toolrack.tools`)
	require.ErrorContains(t, err, "mode")

	// A rack's name is unique in its namespace and is a plain word.
	_, err = pool.Exec(ctx, `INSERT INTO toolrack.racks (namespace_id, name) SELECT id, 'default' FROM toolrack.namespaces WHERE name = 'pat'`)
	require.ErrorContains(t, err, "racks_namespace_name")
	_, err = pool.Exec(ctx, `INSERT INTO toolrack.racks (namespace_id, name) SELECT id, 'Not A Name' FROM toolrack.namespaces WHERE name = 'pat'`)
	require.ErrorContains(t, err, "racks_name")

	// A second rack's tools are not the default's.
	exec(`INSERT INTO toolrack.racks (namespace_id, name) SELECT id, 'review' FROM toolrack.namespaces WHERE name = 'pat'`)
	exec(`INSERT INTO toolrack.rack_tools (rack_id, tool_id, mode)
		SELECT r.id, t.id, 'direct' FROM toolrack.racks r, toolrack.tools t
		JOIN toolrack.connections c ON c.id = t.connection_id
		WHERE r.name = 'review' AND c.namespace_id = r.namespace_id AND t.name = 'write'`)

	// Removing a rack removes what it offered and leaves the tools; a token
	// that named it names none, and neither does a call.
	exec(`UPDATE toolrack.tokens SET rack_id = (SELECT id FROM toolrack.racks WHERE name = 'review') WHERE token_hash = 'hash-pat'`)
	exec(`DELETE FROM toolrack.racks WHERE name = 'review'`)
	require.Equal(t, 4, count(`SELECT count(*) FROM toolrack.rack_tools`))
	require.Equal(t, 6, count(`SELECT count(*) FROM toolrack.tools`))
	require.Equal(t, 1, count(`SELECT count(*) FROM toolrack.tokens WHERE rack_id IS NULL`))

	// Removing a person removes their racks.
	exec(`DELETE FROM toolrack.users WHERE username = 'sam'`)
	require.Equal(t, 1, count(`SELECT count(*) FROM toolrack.racks`))

	// And back: a tool's mode is again its own, the one the default rack
	// held.
	to(9)
	require.Equal(t, 2, count(`SELECT count(*) FROM toolrack.tools WHERE mode = 'direct' AND name IN ('read', 'search')`))
	require.Equal(t, 1, count(`SELECT count(*) FROM toolrack.tools WHERE mode = 'hidden' AND name = 'write'`))
	to(10)
	require.Equal(t, 2, count(direct))
}
