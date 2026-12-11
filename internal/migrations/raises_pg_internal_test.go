package migrations

import (
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/testutil"
)

// Migration 15 adds raises and a call's mark that it ran on one.
//
// Rule: a tool has at most one raise in a rack, and a raise goes with its
// rack and with its tool. Undone, no tool's mode has changed: a raise never
// was one.
func TestRaisesMigrationLeavesModesAsTheyWere(t *testing.T) {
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
	exec := func(sql string, args ...any) error {
		_, err := pool.Exec(ctx, sql, args...)
		return err
	}
	count := func(sql string) (n int) {
		t.Helper()
		require.NoError(t, pool.QueryRow(ctx, sql).Scan(&n))
		return n
	}
	raise := `INSERT INTO toolrack.raises (rack_id, tool_id, until) SELECT r.id, t.id, now() + interval '1 hour' FROM toolrack.racks r, toolrack.tools t WHERE t.name = $1`

	require.NoError(t, exec("CREATE SCHEMA IF NOT EXISTS "+Schema))
	to(14)
	require.NoError(t, exec(`INSERT INTO toolrack.users (username) VALUES ('pat')`))
	require.NoError(t, exec(`INSERT INTO toolrack.namespaces (kind, name, user_id) SELECT 'personal', username, id FROM toolrack.users`))
	require.NoError(t, exec(`INSERT INTO toolrack.racks (namespace_id, name) SELECT id, 'default' FROM toolrack.namespaces ON CONFLICT DO NOTHING`))
	require.NoError(t, exec(`INSERT INTO toolrack.connections (namespace_id, name, kind, address) SELECT id, 'notes', 'remote', 'https://mcp.example.com' FROM toolrack.namespaces`))
	require.NoError(t, exec(`INSERT INTO toolrack.tools (connection_id, name, input_schema, accepted_schema, hash, accepted_hash)
		SELECT c.id, v.name, '{}', '{}', 'h', 'h' FROM toolrack.connections c, (VALUES ('read'), ('write')) AS v (name)`))
	require.NoError(t, exec(`INSERT INTO toolrack.rack_tools (rack_id, tool_id, mode) SELECT r.id, t.id, 'draft' FROM toolrack.racks r, toolrack.tools t`))

	to(15)
	require.NoError(t, exec(raise, "write"))
	require.Error(t, exec(raise, "write"), "one raise for a tool in a rack")
	require.NoError(t, exec(raise, "read"))
	require.Zero(t, count(`SELECT count(*) FROM toolrack.calls WHERE raised`))

	// A raise goes with its tool.
	require.NoError(t, exec(`DELETE FROM toolrack.tools WHERE name = 'read'`))
	require.Equal(t, 1, count(`SELECT count(*) FROM toolrack.raises`))

	to(14)
	require.Equal(t, 1, count(`SELECT count(*) FROM toolrack.rack_tools WHERE mode = 'draft'`))
	to(15)
	require.Zero(t, count(`SELECT count(*) FROM toolrack.raises`))
	// And with its rack.
	require.NoError(t, exec(raise, "write"))
	require.NoError(t, exec(`DELETE FROM toolrack.racks`))
	require.Zero(t, count(`SELECT count(*) FROM toolrack.raises`))
}
