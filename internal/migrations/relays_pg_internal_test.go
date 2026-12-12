package migrations

import (
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/testutil"
)

// Migration 19 remembers relays, and makes a project one of them. This
// starts from a database at migration 18 with a connection at an address,
// two servers of a machine's relay, and a project with a server.
//
// Rule: a connection keeps its relay, its server and its place: a
// machine's stays among its person's own, and a project's stays apart, with
// the mode its file declared. Undone, everything is what it was.
func TestRelaysMigrationKeepsEachConnectionWithItsRelay(t *testing.T) {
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
	to(18)
	exec(`INSERT INTO toolrack.users (username) VALUES ('pat')`)
	exec(`INSERT INTO toolrack.namespaces (kind, name, user_id) SELECT 'personal', username, id FROM toolrack.users`)
	exec(`INSERT INTO toolrack.connections (namespace_id, name, kind, address) SELECT id, 'notes', 'remote', 'https://mcp.example.com' FROM toolrack.namespaces`)
	exec(`INSERT INTO toolrack.connections (namespace_id, name, kind, address, relay_name, relay_server)
		SELECT id, v.name, 'relay', '', 'laptop', v.server FROM toolrack.namespaces, (VALUES ('my-files', 'files'), ('git', 'git')) AS v (name, server)`)
	exec(`INSERT INTO toolrack.projects (namespace_id, key, label) SELECT id, 'site-1a2b3c4d5e', 'site' FROM toolrack.namespaces`)
	exec(`INSERT INTO toolrack.connections (namespace_id, name, kind, address, relay_name, relay_server, project_id)
		SELECT p.namespace_id, 'db', 'relay', '', p.key, 'db', p.id FROM toolrack.projects p`)
	exec(`INSERT INTO toolrack.tools (connection_id, name, input_schema, accepted_schema, hash, accepted_hash, project_mode)
		SELECT c.id, 'query', '{}', '{}', 'h', 'h', 'draft' FROM toolrack.connections c WHERE c.name = 'db'`)

	before := `SELECT string_agg(c.name || ':' || c.relay_name || '/' || c.relay_server || ':' || COALESCE(p.key, '-'), ' ' ORDER BY c.name)
		FROM toolrack.connections c LEFT JOIN toolrack.projects p ON p.id = c.project_id`
	was := text(before)
	require.Equal(t, "db:site-1a2b3c4d5e/db:site-1a2b3c4d5e git:laptop/git:- my-files:laptop/files:- notes:/:-", was)

	to(19)
	require.Equal(t, "laptop:false: site-1a2b3c4d5e:true:site", text(
		`SELECT string_agg(name || ':' || directory || ':' || label, ' ' ORDER BY name) FROM toolrack.relays`))
	require.Equal(t, "db:site-1a2b3c4d5e/db:true git:laptop/git:false my-files:laptop/files:false notes:-/:false", text(
		`SELECT string_agg(c.name || ':' || COALESCE(r.name, '-') || '/' || c.relay_server || ':' || c.directory, ' ' ORDER BY c.name)
			FROM toolrack.connections c LEFT JOIN toolrack.relays r ON r.id = c.relay_id`))
	require.Equal(t, "draft", text(`SELECT t.declared_mode FROM toolrack.tools t WHERE t.name = 'query'`))

	// A connection cannot disagree with its relay on which kind it is, and
	// a relay's server is one connection.
	_, err := pool.Exec(ctx, `UPDATE toolrack.connections SET directory = true WHERE name = 'git'`)
	require.ErrorContains(t, err, "connections_relay_id")
	_, err = pool.Exec(ctx, `INSERT INTO toolrack.connections (namespace_id, name, kind, address, relay_id, relay_server)
		SELECT c.namespace_id, 'again', 'relay', '', c.relay_id, 'git' FROM toolrack.connections c WHERE c.name = 'git'`)
	require.ErrorContains(t, err, "connections_relay_server")
	// A project's server may have the name of one of the person's own.
	exec(`INSERT INTO toolrack.connections (namespace_id, name, kind, address, relay_id, relay_server, directory)
		SELECT c.namespace_id, 'notes', 'relay', '', c.relay_id, 'notes', true FROM toolrack.connections c WHERE c.name = 'db'`)
	exec(`DELETE FROM toolrack.connections WHERE directory AND name = 'notes'`)
	// Forgetting a relay removes what uses it.
	exec(`INSERT INTO toolrack.relays (namespace_id, name) SELECT id, 'desk' FROM toolrack.namespaces`)
	exec(`INSERT INTO toolrack.connections (namespace_id, name, kind, address, relay_id, relay_server)
		SELECT r.namespace_id, 'desk-files', 'relay', '', r.id, 'files' FROM toolrack.relays r WHERE r.name = 'desk'`)
	exec(`DELETE FROM toolrack.relays WHERE name = 'desk'`)
	require.Equal(t, "0", text(`SELECT count(*)::text FROM toolrack.connections WHERE name = 'desk-files'`))

	to(18)
	require.Equal(t, was, text(before))
	require.Equal(t, "draft", text(`SELECT t.project_mode FROM toolrack.tools t WHERE t.name = 'query'`))
}
