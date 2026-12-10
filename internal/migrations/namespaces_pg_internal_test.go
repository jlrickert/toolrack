package migrations

import (
	"context"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/testutil"
)

// Migration 7 moves what people own to their namespaces. This starts from a
// database at migration 6 with two people's connections and calls in it.
func TestNamespacesMigrationMovesWhatPeopleOwn(t *testing.T) {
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
	to(6)
	exec(`INSERT INTO toolrack.users (username) VALUES ('pat'), ('sam'), ('idle')`)
	// Connection ids are made to differ from their owners' ids.
	exec(`INSERT INTO toolrack.connections (user_id, name, kind, address) SELECT id, 'spare', 'remote', 'https://mcp.example.com' FROM toolrack.users WHERE username = 'sam'`)
	exec(`INSERT INTO toolrack.connections (user_id, name, kind, address, auth_kind, credential, key_id)
		SELECT id, 'notes', 'remote', 'https://mcp.example.com', 'bearer', '\x01', 'k1' FROM toolrack.users WHERE username = 'pat'`)
	exec(`INSERT INTO toolrack.connections (user_id, name, kind, address, relay_name, relay_server)
		SELECT id, 'files', 'relay', '', 'laptop', 'files' FROM toolrack.users WHERE username = 'pat'`)
	// Both people may use the same connection name.
	exec(`INSERT INTO toolrack.connections (user_id, name, kind, address) SELECT id, 'notes', 'remote', 'https://mcp.example.com' FROM toolrack.users WHERE username = 'sam'`)
	exec(`INSERT INTO toolrack.calls (user_id, connection_id, tool, args_hash, outcome, duration_ms)
		SELECT c.user_id, c.id, 'echo', 'h', 'ok', 1 FROM toolrack.connections c`)

	to(7)
	require.Equal(t, 3, count(`SELECT count(*) FROM toolrack.namespaces n JOIN toolrack.users u ON u.id = n.user_id
		WHERE n.kind = 'personal' AND n.name = u.username`), "one personal namespace each, by username")
	require.Equal(t, 3, count(`SELECT count(*) FROM toolrack.connections c JOIN toolrack.namespaces n ON n.id = c.namespace_id
		WHERE n.name = 'pat' AND c.name IN ('notes', 'files') OR n.name = 'sam' AND c.name = 'spare'`))
	require.Equal(t, 1, count(`SELECT count(*) FROM toolrack.connections c JOIN toolrack.namespaces n ON n.id = c.namespace_id
		WHERE n.name = 'sam' AND c.name = 'notes'`))
	require.Equal(t, 4, count(`SELECT count(*) FROM toolrack.calls k JOIN toolrack.connections c ON c.id = k.connection_id
		JOIN toolrack.namespaces n ON n.id = k.namespace_id WHERE k.namespace_id = c.namespace_id AND n.user_id = k.user_id`),
		"a call belongs to its connection's namespace, and still names who made it")
	// A stored credential cannot follow its connection: it is removed, and
	// how it is sent is kept.
	require.Equal(t, 1, count(`SELECT count(*) FROM toolrack.connections WHERE name = 'notes' AND auth_kind = 'bearer' AND credential IS NULL AND key_id = ''`))
	require.Zero(t, count(`SELECT count(*) FROM toolrack.connections WHERE credential IS NOT NULL`))

	// The same name twice in one namespace is still refused, and so is the
	// same relay server twice.
	_, err := pool.Exec(ctx, `INSERT INTO toolrack.connections (namespace_id, name, kind, address)
		SELECT id, 'notes', 'remote', 'https://mcp.example.com' FROM toolrack.namespaces WHERE name = 'pat'`)
	require.ErrorContains(t, err, "connections_namespace_name")
	_, err = pool.Exec(ctx, `INSERT INTO toolrack.connections (namespace_id, name, kind, address, relay_name, relay_server)
		SELECT id, 'again', 'relay', '', 'laptop', 'files' FROM toolrack.namespaces WHERE name = 'pat'`)
	require.ErrorContains(t, err, "connections_relay_server")

	// Removing a person removes their namespace and what it owns.
	exec(`DELETE FROM toolrack.users WHERE username = 'sam'`)
	require.Zero(t, count(`SELECT count(*) FROM toolrack.namespaces WHERE name = 'sam'`))
	require.Equal(t, 2, count(`SELECT count(*) FROM toolrack.connections`))
	require.Equal(t, 2, count(`SELECT count(*) FROM toolrack.calls`))

	// And back: connections return to their people.
	to(6)
	require.Equal(t, 2, count(`SELECT count(*) FROM toolrack.connections c JOIN toolrack.users u ON u.id = c.user_id WHERE u.username = 'pat'`))
	to(7)
	require.Equal(t, 2, count(`SELECT count(*) FROM toolrack.connections c JOIN toolrack.namespaces n ON n.id = c.namespace_id WHERE n.name = 'pat'`))
}
