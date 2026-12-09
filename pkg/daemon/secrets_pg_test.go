package daemon_test

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/db"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/secretbox"
	"github.com/jlrickert/toolrack/internal/testutil"
)

// runWith executes toolrackd with args and the given settings.
func runWith(t *testing.T, env map[string]string, args ...string) (string, error) {
	t.Helper()
	root, out, rt := newRoot(t)
	for name, value := range env {
		require.NoError(t, rt.Set(name, value))
	}
	root.SetArgs(args)
	err := root.ExecuteContext(t.Context())
	return out.String(), err
}

func TestSecretsRotate(t *testing.T) {
	url := testutil.NewDB(t)
	_, err := run(t, t.Context(), url, nil, "migrate", "up")
	require.NoError(t, err)
	_, err = runIn(t, url, "a password for pat\n", "user", "create", "pat")
	require.NoError(t, err)

	// A credential sealed with the key that is about to be replaced.
	oldKey, newKey := gatewaytest.Key(t), gatewaytest.Key(t)
	ctx := t.Context()
	pool, err := db.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	var userID int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT id FROM toolrack.users WHERE username = 'pat'`).Scan(&userID))
	oldBox, err := secretbox.New(oldKey, nil)
	require.NoError(t, err)
	before := gateway.New(pool, gateway.Options{Box: oldBox})
	t.Cleanup(before.Close)
	_, err = before.CreateConnection(ctx, userID, gateway.NewConnection{
		Name: "notes", Address: "https://mcp.example.com/mcp",
		Credential: gateway.Credential{Kind: gateway.AuthBearer, Value: "upstream-secret-value"},
	})
	require.NoError(t, err)
	keyID := func() string {
		t.Helper()
		var id string
		require.NoError(t, pool.QueryRow(ctx, `SELECT key_id FROM toolrack.connections`).Scan(&id))
		return id
	}
	sealedWith := keyID()

	b64 := base64.StdEncoding.EncodeToString
	settings := map[string]string{
		"TOOLRACK_DATABASE_URL":   url,
		"TOOLRACK_SECRET_KEY":     b64(newKey),
		"TOOLRACK_SECRET_KEY_OLD": b64(oldKey),
	}
	out, err := runWith(t, settings, "secrets", "rotate")
	require.NoError(t, err)
	require.Equal(t, "sealed 1 credentials again with the current key\n", out)
	require.NotEqual(t, sealedWith, keyID())
	out, err = runWith(t, settings, "secrets", "rotate")
	require.NoError(t, err)
	require.Equal(t, "sealed 0 credentials again with the current key\n", out)

	// With a third key and neither of the others, the credential does not
	// open. That is reported, and it is not a failure of the command.
	out, err = runWith(t, map[string]string{
		"TOOLRACK_DATABASE_URL": url, "TOOLRACK_SECRET_KEY": b64(gatewaytest.Key(t)),
	}, "secrets", "rotate")
	require.NoError(t, err)
	require.Contains(t, out, "sealed 0 credentials")
	require.Contains(t, out, "1 could not be read")

	// What is missing or wrong is named, and a key is never printed.
	_, err = runWith(t, map[string]string{"TOOLRACK_DATABASE_URL": url}, "secrets", "rotate")
	require.ErrorContains(t, err, "TOOLRACK_SECRET_KEY")
	notAKey := map[string]string{"TOOLRACK_DATABASE_URL": url, "TOOLRACK_SECRET_KEY": "not-a-key-at-all"} //nolint:gosec // not a key: the test is that it is refused
	_, err = runWith(t, notAKey, "secrets", "rotate")
	require.ErrorContains(t, err, "TOOLRACK_SECRET_KEY must be 32 random bytes")
	require.NotContains(t, err.Error(), "not-a-key-at-all")
	_, err = runWith(t, map[string]string{"TOOLRACK_SECRET_KEY": b64(newKey)}, "secrets", "rotate")
	require.ErrorContains(t, err, "TOOLRACK_DATABASE_URL")
}
