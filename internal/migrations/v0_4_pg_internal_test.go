package migrations

import (
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/testutil"
)

// Migration 16 is everything since v0.3.0. This starts from a database at
// migration 15, v0.3.0's, with a connection at an address, two servers of a
// machine's relay, a custom tool with its rule, and a shared namespace.
//
// Rule: a connection keeps its relay, its server and its place; a custom
// tool's rule becomes its first version; a shared namespace's default rack
// is given to all of its members. Undone, everything is what it was.
func TestTheV04MigrationKeepsRelaysAndRules(t *testing.T) {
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
	text := func(sql string, args ...any) (out string) {
		t.Helper()
		require.NoError(t, pool.QueryRow(ctx, sql, args...).Scan(&out))
		return out
	}

	exec("CREATE SCHEMA IF NOT EXISTS " + Schema)
	to(15)
	exec(`INSERT INTO toolrack.users (username) VALUES ('pat')`)
	exec(`INSERT INTO toolrack.namespaces (kind, name, user_id) SELECT 'personal', username, id FROM toolrack.users`)
	exec(`INSERT INTO toolrack.namespaces (kind, name) VALUES ('shared', 'team')`)
	exec(`INSERT INTO toolrack.racks (namespace_id, name) SELECT id, 'default' FROM toolrack.namespaces`)
	exec(`INSERT INTO toolrack.connections (namespace_id, name, kind, address)
		SELECT id, 'notes', 'remote', 'https://mcp.example.com' FROM toolrack.namespaces WHERE kind = 'personal'`)
	exec(`INSERT INTO toolrack.connections (namespace_id, name, kind, address, relay_name, relay_server)
		SELECT id, v.name, 'relay', '', 'laptop', v.server FROM toolrack.namespaces, (VALUES ('my-files', 'files'), ('git', 'git')) AS v (name, server)
		WHERE kind = 'personal'`)
	exec(`INSERT INTO toolrack.tools (connection_id, name, input_schema, accepted_schema, hash, accepted_hash)
		SELECT id, 'add', '{}', '{}', 'h', 'h' FROM toolrack.connections WHERE name = 'notes'`)
	exec(`INSERT INTO toolrack.rack_tools (rack_id, tool_id, mode, rule)
		SELECT r.id, t.id, 'custom', 'args.text == "x"' FROM toolrack.racks r, toolrack.tools t
		JOIN toolrack.namespaces n ON n.kind = 'personal' WHERE r.namespace_id = n.id`)

	before := `SELECT string_agg(c.name || ':' || c.relay_name || '/' || c.relay_server, ' ' ORDER BY c.name) FROM toolrack.connections c`
	was := text(before)
	require.Equal(t, "git:laptop/git my-files:laptop/files notes:/", was)

	to(16)
	require.Equal(t, "laptop:false:", text(
		`SELECT string_agg(name || ':' || directory || ':' || label, ' ' ORDER BY name) FROM toolrack.relays`))
	require.Equal(t, "git:laptop/git:false my-files:laptop/files:false notes:-/:false", text(
		`SELECT string_agg(c.name || ':' || COALESCE(r.name, '-') || '/' || c.relay_server || ':' || c.directory, ' ' ORDER BY c.name)
			FROM toolrack.connections c LEFT JOIN toolrack.relays r ON r.id = c.relay_id`))
	require.Equal(t, `1:args.text == "x"`, text(
		`SELECT rt.rule_n || ':' || v.rule FROM toolrack.rack_tools rt
			JOIN toolrack.rule_versions v ON v.rack_id = rt.rack_id AND v.tool_id = rt.tool_id AND v.n = rt.rule_n`))
	require.Equal(t, "team:default", text(
		`SELECT n.name || ':' || r.name FROM toolrack.rack_grants g
			JOIN toolrack.namespaces n ON n.id = g.namespace_id JOIN toolrack.racks r ON r.id = g.rack_id WHERE g.everyone`))
	require.Equal(t, "1 1", text(
		`SELECT (SELECT count(*) FROM toolrack.sharing) || ' ' || (SELECT count(*) FROM toolrack.publishing)`))

	// A connection cannot disagree with its relay on which kind it is, and
	// a relay's server is one connection.
	_, err := pool.Exec(ctx, `UPDATE toolrack.connections SET directory = true WHERE name = 'git'`)
	require.ErrorContains(t, err, "connections_relay_id")
	_, err = pool.Exec(ctx, `INSERT INTO toolrack.connections (namespace_id, name, kind, address, relay_id, relay_server)
		SELECT c.namespace_id, 'again', 'relay', '', c.relay_id, 'git' FROM toolrack.connections c WHERE c.name = 'git'`)
	require.ErrorContains(t, err, "connections_relay_server")
	// A project's server may have the name of one of the person's own.
	exec(`INSERT INTO toolrack.relays (namespace_id, name, directory, label)
		SELECT id, 'site-1a2b3c4d5e', true, 'site' FROM toolrack.namespaces WHERE kind = 'personal'`)
	exec(`INSERT INTO toolrack.connections (namespace_id, name, kind, address, relay_id, relay_server, directory)
		SELECT r.namespace_id, 'notes', 'relay', '', r.id, 'notes', true FROM toolrack.relays r WHERE r.directory`)
	// Forgetting a relay removes what uses it.
	exec(`INSERT INTO toolrack.relays (namespace_id, name) SELECT id, 'desk' FROM toolrack.namespaces WHERE kind = 'personal'`)
	exec(`INSERT INTO toolrack.connections (namespace_id, name, kind, address, relay_id, relay_server)
		SELECT r.namespace_id, 'desk-files', 'relay', '', r.id, 'files' FROM toolrack.relays r WHERE r.name = 'desk'`)
	exec(`DELETE FROM toolrack.relays WHERE name = 'desk'`)
	require.Equal(t, "0", text(`SELECT count(*)::text FROM toolrack.connections WHERE name = 'desk-files'`))

	// Undone, a project's servers go, since v0.3.0 has no place for them.
	to(15)
	require.Equal(t, was, text(before))
	require.Equal(t, `custom:args.text == "x"`, text(`SELECT mode || ':' || rule FROM toolrack.rack_tools`))
}
