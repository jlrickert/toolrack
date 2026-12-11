package migrations

import (
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/testutil"
)

// Migration 14 adds the mode custom and a tool's rule. This starts from a
// database at migration 13 with a rack that offers tools.
//
// Rule: a rule is stored for a custom tool and for no other. Undone, what
// was custom is draft, never direct, and everything else is what it was.
func TestRulesMigrationNeverMakesACustomToolDirect(t *testing.T) {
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
	mode := func(tool string) (mode string) {
		t.Helper()
		require.NoError(t, pool.QueryRow(ctx, `SELECT rt.mode FROM toolrack.rack_tools rt JOIN toolrack.tools t ON t.id = rt.tool_id WHERE t.name = $1`, tool).Scan(&mode))
		return mode
	}
	put := `INSERT INTO toolrack.rack_tools (rack_id, tool_id, mode) SELECT r.id, t.id, $2 FROM toolrack.racks r, toolrack.tools t WHERE t.name = $1`
	rule := `UPDATE toolrack.rack_tools rt SET mode = $2, rule = $3 FROM toolrack.tools t WHERE t.id = rt.tool_id AND t.name = $1`

	exec("CREATE SCHEMA IF NOT EXISTS " + Schema)
	to(13)
	exec(`INSERT INTO toolrack.users (username) VALUES ('pat')`)
	exec(`INSERT INTO toolrack.namespaces (kind, name, user_id) SELECT 'personal', username, id FROM toolrack.users`)
	exec(`INSERT INTO toolrack.racks (namespace_id, name) SELECT id, 'default' FROM toolrack.namespaces ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO toolrack.connections (namespace_id, name, kind, address) SELECT id, 'notes', 'remote', 'https://mcp.example.com' FROM toolrack.namespaces`)
	exec(`INSERT INTO toolrack.tools (connection_id, name, input_schema, accepted_schema, hash, accepted_hash)
		SELECT c.id, v.name, '{}', '{}', 'h', 'h' FROM toolrack.connections c, (VALUES ('read'), ('search'), ('write'), ('send')) AS v (name)`)
	exec(`INSERT INTO toolrack.rack_connections (rack_id, connection_id, mode, set_at) SELECT r.id, c.id, 'off', now() FROM toolrack.racks r, toolrack.connections c`)
	exec(put, "read", "direct")
	exec(put, "search", "off")
	exec(put, "write", "draft")
	exec(put, "send", "draft")

	to(14)
	for tool, want := range map[string]string{"read": "direct", "search": "off", "write": "draft", "send": "draft"} {
		require.Equal(t, want, mode(tool))
	}
	exec(rule, "send", "custom", `args.to == "me@example.com"`)
	// A rule goes with custom, and with nothing else.
	_, err := pool.Exec(ctx, rule, "write", "custom", nil)
	require.ErrorContains(t, err, "rack_tools_rule")
	_, err = pool.Exec(ctx, rule, "write", "direct", "true")
	require.ErrorContains(t, err, "rack_tools_rule")
	_, err = pool.Exec(ctx, rule, "write", "custom", "")
	require.ErrorContains(t, err, "rack_tools_rule_length")
	_, err = pool.Exec(ctx, `UPDATE toolrack.rack_connections SET mode = 'custom'`)
	require.ErrorContains(t, err, "rack_connections_mode", "a connection does not start at custom")

	to(13)
	for tool, want := range map[string]string{"read": "direct", "search": "off", "write": "draft", "send": "draft"} {
		require.Equal(t, want, mode(tool))
	}
	to(14)
	require.Equal(t, "draft", mode("send"))
}
