package migrations

import (
	"context"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/testutil"
)

// Migration 13 adds drafts and the mode draft. This starts from a database
// at migration 12 with a rack that offers a tool.
//
// Rule: the migration changes nothing a rack offers. Undone, what was draft
// is off and never direct, and what was direct or off is what it was.
func TestDraftsMigrationNeverMakesADraftToolDirect(t *testing.T) {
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
	modes := func(table string) (out []string) {
		t.Helper()
		rows, err := pool.Query(context.WithoutCancel(ctx), `SELECT mode FROM toolrack.`+table+` ORDER BY 1`)
		require.NoError(t, err)
		defer rows.Close()
		for rows.Next() {
			var mode string
			require.NoError(t, rows.Scan(&mode))
			out = append(out, mode)
		}
		require.NoError(t, rows.Err())
		return out
	}
	put := `INSERT INTO toolrack.rack_tools (rack_id, tool_id, mode)
		SELECT r.id, t.id, $2 FROM toolrack.racks r, toolrack.tools t WHERE t.name = $1`

	exec("CREATE SCHEMA IF NOT EXISTS " + Schema)
	to(12)
	exec(`INSERT INTO toolrack.users (username) VALUES ('pat')`)
	exec(`INSERT INTO toolrack.namespaces (kind, name, user_id) SELECT 'personal', username, id FROM toolrack.users`)
	exec(`INSERT INTO toolrack.racks (namespace_id, name) SELECT id, 'default' FROM toolrack.namespaces ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO toolrack.connections (namespace_id, name, kind, address)
		SELECT id, v.name, 'remote', 'https://mcp.example.com' FROM toolrack.namespaces, (VALUES ('notes'), ('mail')) AS v (name)`)
	exec(`INSERT INTO toolrack.tools (connection_id, name, input_schema, accepted_schema, hash, accepted_hash)
		SELECT c.id, v.name, '{}', '{}', 'h', 'h' FROM toolrack.connections c, (VALUES ('read'), ('search'), ('write')) AS v (name)
		WHERE c.name = 'notes'`)
	exec(`INSERT INTO toolrack.rack_connections (rack_id, connection_id, mode, set_at)
		SELECT r.id, c.id, 'direct', now() FROM toolrack.racks r, toolrack.connections c`)
	exec(put, "read", "direct")
	exec(put, "search", "off")

	to(13)
	require.Equal(t, []string{"direct", "off"}, modes("rack_tools"))
	require.Equal(t, []string{"direct", "direct"}, modes("rack_connections"))

	// Draft is now a mode of a tool and of a connection's start, a draft
	// holds steps, and a call says it was not run or which draft ran it.
	exec(put, "write", "draft")
	exec(`UPDATE toolrack.rack_connections rc SET mode = 'draft' FROM toolrack.connections c WHERE c.id = rc.connection_id AND c.name = 'mail'`)
	_, err := pool.Exec(ctx, `UPDATE toolrack.rack_tools SET mode = 'custom'`)
	require.ErrorContains(t, err, "rack_tools_mode")
	exec(`INSERT INTO toolrack.drafts (namespace_id, rack_id, title) SELECT r.namespace_id, r.id, 'One' FROM toolrack.racks r`)
	exec(`INSERT INTO toolrack.draft_steps (draft_id, position, connection, tool, tool_hash, arguments)
		SELECT d.id, v.position, 'notes', 'write', 'h', '{}' FROM toolrack.drafts d, (VALUES (1), (2)) AS v (position)`)
	_, err = pool.Exec(ctx, `INSERT INTO toolrack.draft_steps (draft_id, position, connection, tool, tool_hash, arguments)
		SELECT d.id, 1, 'notes', 'write', 'h', '{}' FROM toolrack.drafts d`)
	require.ErrorContains(t, err, "draft_steps_position", "two steps do not share a place")
	exec(`INSERT INTO toolrack.calls (namespace_id, user_id, tool, args_hash, outcome, duration_ms, draft_id)
		SELECT d.namespace_id, u.id, 'write', 'h', v.outcome, 1, v.draft FROM toolrack.drafts d, toolrack.users u,
		LATERAL (VALUES ('drafted', NULL), ('ok', d.id)) AS v (outcome, draft)`)

	// Removing a rack removes its drafts and their steps, and a call that
	// was a step of one is kept.
	exec(`INSERT INTO toolrack.racks (namespace_id, name) SELECT id, 'gone' FROM toolrack.namespaces`)
	exec(`INSERT INTO toolrack.drafts (namespace_id, rack_id, title) SELECT r.namespace_id, r.id, 'Two' FROM toolrack.racks r WHERE r.name = 'gone'`)
	exec(`DELETE FROM toolrack.racks WHERE name = 'gone'`)
	var drafts int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM toolrack.drafts`).Scan(&drafts))
	require.Equal(t, 1, drafts)

	to(12)
	require.Equal(t, []string{"direct", "off", "off"}, modes("rack_tools"))
	require.Equal(t, []string{"direct", "off"}, modes("rack_connections"))
	var calls int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM toolrack.calls WHERE outcome = 'ok'`).Scan(&calls))
	require.Equal(t, 1, calls, "a call that ran is kept")
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM toolrack.calls`).Scan(&calls))
	require.Equal(t, 1, calls, "and one that did not run is not, having no outcome to keep it under")

	to(13)
	require.Equal(t, []string{"direct", "off", "off"}, modes("rack_tools"))
}
