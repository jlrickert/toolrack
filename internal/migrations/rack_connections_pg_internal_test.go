package migrations

import (
	"context"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/testutil"
)

// Migration 12 has a rack include connections. This starts from a database
// at migration 11 with a person's racks and what each offers.
//
// Rule: every rack offers after the migration what it offered before, and
// again after it is undone.
func TestRackConnectionsMigrationKeepsWhatRacksOffer(t *testing.T) {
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
	// put gives a rack a row for one tool of a connection.
	put := `INSERT INTO toolrack.rack_tools (rack_id, tool_id, mode)
		SELECT r.id, t.id, $4 FROM toolrack.racks r, toolrack.tools t
		JOIN toolrack.connections c ON c.id = t.connection_id
		WHERE r.name = $1 AND c.name = $2 AND t.name = $3`
	// direct counts the rows that say a tool is direct in a rack.
	direct := `SELECT count(*) FROM toolrack.rack_tools rt
		JOIN toolrack.racks r ON r.id = rt.rack_id
		JOIN toolrack.tools t ON t.id = rt.tool_id
		WHERE rt.mode = 'direct' AND r.name = $1 AND t.name = ANY($2)`

	exec("CREATE SCHEMA IF NOT EXISTS " + Schema)
	to(11)
	exec(`INSERT INTO toolrack.users (username) VALUES ('pat')`)
	exec(`INSERT INTO toolrack.namespaces (kind, name, user_id) SELECT 'personal', username, id FROM toolrack.users`)
	exec(`INSERT INTO toolrack.racks (namespace_id, name) SELECT n.id, v.name FROM toolrack.namespaces n,
		(VALUES ('default'), ('review'), ('empty')) AS v (name) ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO toolrack.connections (namespace_id, name, kind, address)
		SELECT id, v.name, 'remote', 'https://mcp.example.com' FROM toolrack.namespaces, (VALUES ('notes'), ('mail')) AS v (name)`)
	exec(`INSERT INTO toolrack.tools (connection_id, name, input_schema, accepted_schema, hash, accepted_hash)
		SELECT c.id, v.name, '{}', '{}', 'h', 'h' FROM toolrack.connections c, (VALUES ('read'), ('search'), ('write')) AS v (name)`)
	exec(put, "default", "notes", "read", "direct")
	exec(put, "default", "notes", "search", "direct")
	exec(put, "review", "notes", "write", "direct")
	exec(put, "review", "mail", "read", "direct")

	to(12)
	in := func(rack, connection string) int {
		t.Helper()
		return count(`SELECT count(*) FROM toolrack.rack_connections rc
			JOIN toolrack.racks r ON r.id = rc.rack_id JOIN toolrack.connections c ON c.id = rc.connection_id
			WHERE r.name = $1 AND c.name = $2 AND rc.mode = 'off'`, rack, connection)
	}
	require.Equal(t, 1, in("default", "notes"), "a rack includes the connection of a tool it offers, the rest of it off")
	require.Equal(t, 1, in("review", "notes"))
	require.Equal(t, 1, in("review", "mail"))
	require.Equal(t, 3, count(`SELECT count(*) FROM toolrack.rack_connections`), "and no other")
	require.Equal(t, 4, count(`SELECT count(*) FROM toolrack.rack_tools WHERE mode = 'direct'`), "what was direct still is")

	// A tool's own setting may now be off, and nothing but off or direct.
	exec(put, "default", "notes", "write", "off")
	_, err := pool.Exec(ctx, put, "default", "mail", "write", "draft")
	require.ErrorContains(t, err, "rack_tools_mode")
	_, err = pool.Exec(ctx, `UPDATE toolrack.rack_connections SET mode = 'draft'`)
	require.ErrorContains(t, err, "rack_connections_mode")

	// Removing a connection or a rack removes what included it.
	exec(`DELETE FROM toolrack.connections WHERE name = 'mail'`)
	require.Equal(t, 2, count(`SELECT count(*) FROM toolrack.rack_connections`))

	// Undone, a rack keeps what it offered: a tool that was direct by its
	// connection's starting mode has a row saying so, a tool added after
	// that mode was set does not, and a tool that was off has none.
	exec(`INSERT INTO toolrack.rack_connections (rack_id, connection_id, mode, set_at)
		SELECT r.id, c.id, 'direct', now() FROM toolrack.racks r, toolrack.connections c WHERE r.name = 'empty' AND c.name = 'notes'`)
	exec(`UPDATE toolrack.tools SET first_seen_at = now() + interval '1 hour' WHERE name = 'write'`)
	exec(put, "empty", "notes", "search", "off")
	to(11)
	require.Equal(t, 1, count(direct, "empty", []string{"read"}))
	require.Zero(t, count(direct, "empty", []string{"search", "write"}))
	require.Equal(t, 2, count(direct, "default", []string{"read", "search"}))
	require.Equal(t, 1, count(direct, "review", []string{"write"}))
	require.Zero(t, count(`SELECT count(*) FROM toolrack.rack_tools WHERE mode <> 'direct'`))
	_, err = pool.Exec(ctx, `SELECT 1 FROM toolrack.rack_connections`)
	require.Error(t, err)

	to(12)
	require.Equal(t, 3, count(`SELECT count(*) FROM toolrack.rack_connections WHERE mode = 'off'`))
	require.Equal(t, 4, count(`SELECT count(*) FROM toolrack.rack_tools WHERE mode = 'direct'`))
}
