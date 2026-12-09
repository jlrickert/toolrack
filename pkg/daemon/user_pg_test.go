package daemon_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/testutil"
)

// runIn executes toolrackd with args and input on standard input.
func runIn(t *testing.T, url, input string, args ...string) (string, error) {
	t.Helper()
	root, out, rt := newRoot(t)
	require.NoError(t, rt.Set("TOOLRACK_DATABASE_URL", url))
	root.SetIn(strings.NewReader(input))
	root.SetArgs(args)
	err := root.ExecuteContext(t.Context())
	return out.String(), err
}

func TestUserCommands(t *testing.T) {
	url := testutil.NewDB(t)
	_, err := run(t, t.Context(), url, nil, "migrate", "up")
	require.NoError(t, err)

	// The password comes from standard input and is never printed.
	out, err := runIn(t, url, "first password here\n", "user", "create", "Root", "--admin", "--name", "The Admin")
	require.NoError(t, err)
	require.Equal(t, "created root\n", out)
	out, err = runIn(t, url, "another password here\n", "user", "create", "sam")
	require.NoError(t, err)
	require.NotContains(t, out, "another password")

	_, err = runIn(t, url, "short\n", "user", "create", "pat")
	require.ErrorContains(t, err, "at least 12")
	_, err = runIn(t, url, "another password here\n", "user", "create", "sam")
	require.ErrorContains(t, err, "already taken")

	out, err = runIn(t, url, "", "user", "list")
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Len(t, lines, 3)
	require.Equal(t, []string{"root", "administrator", "must", "change", "password"}, strings.Fields(lines[1]))
	require.Equal(t, []string{"sam", "user", "must", "change", "password"}, strings.Fields(lines[2]))

	// The last administrator cannot be locked out from here either.
	_, err = runIn(t, url, "", "user", "disable", "root")
	require.ErrorContains(t, err, "last administrator")
	_, err = runIn(t, url, "", "user", "revoke-admin", "root")
	require.ErrorContains(t, err, "last administrator")

	out, err = runIn(t, url, "", "user", "grant-admin", "sam")
	require.NoError(t, err)
	require.Equal(t, "made an administrator of sam\n", out)
	out, err = runIn(t, url, "", "user", "disable", "root")
	require.NoError(t, err)
	require.Equal(t, "disabled root\n", out)
	out, err = runIn(t, url, "", "user", "enable", "root")
	require.NoError(t, err)
	require.Equal(t, "enabled root\n", out)

	out, err = runIn(t, url, "a third password here\n", "user", "reset-password", "sam")
	require.NoError(t, err)
	require.Equal(t, "reset the password of sam\n", out)
	_, err = runIn(t, url, "a third password here\n", "user", "reset-password", "nobody")
	require.ErrorContains(t, err, "No such user")
}

func TestServeNeedsBothBootstrapSettings(t *testing.T) {
	url := testutil.NewDB(t)
	_, err := run(t, t.Context(), url, nil, "migrate", "up")
	require.NoError(t, err)

	root, _, rt := newRoot(t)
	require.NoError(t, rt.Set("TOOLRACK_DATABASE_URL", url))
	require.NoError(t, rt.Set("TOOLRACK_BOOTSTRAP_ADMIN_USER", "root"))
	root.SetArgs([]string{"serve", "--addr", "127.0.0.1:0"})
	err = root.ExecuteContext(t.Context())
	require.ErrorContains(t, err, "TOOLRACK_BOOTSTRAP_ADMIN_PASSWORD")

	// A password that breaks the rules stops the start, without repeating it.
	root, _, rt = newRoot(t)
	require.NoError(t, rt.Set("TOOLRACK_DATABASE_URL", url))
	require.NoError(t, rt.Set("TOOLRACK_BOOTSTRAP_ADMIN_USER", "root"))
	require.NoError(t, rt.Set("TOOLRACK_BOOTSTRAP_ADMIN_PASSWORD", "hunter2"))
	root.SetArgs([]string{"serve", "--addr", "127.0.0.1:0"})
	err = root.ExecuteContext(t.Context())
	require.ErrorContains(t, err, "first administrator")
	require.NotContains(t, err.Error(), "hunter2")
}
