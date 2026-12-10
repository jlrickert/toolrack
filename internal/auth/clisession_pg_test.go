package auth_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
)

const day = 24 * time.Hour

// Rule: the CLI's sign-in is kept as a hash, works under /api/, and opens
// no page: a page is made for a browser. What it may do under /api/ is the
// core's to say, and is proved through every door in internal/rules.
func TestCLISignInIsKeptHashedAndOpensNoPage(t *testing.T) {
	e := authtest.New(t)
	root := e.User(t, "root", true)
	secret, signIn := e.CLISignIn(t, root.ID, "laptop")
	require.Equal(t, secret[:len(auth.CLISecretPrefix)+8], signIn.Prefix)

	code, body := withToken(t, e, secret, "/api/open")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "hello root", body)

	// It is refused behind the gates a page sits behind, wherever they are
	// put, and everywhere outside /api.
	for _, path := range []string{"/api/admin", "/api/session-only", "/open", "/members", "/admin", "/api/../members"} {
		code, body = withToken(t, e, secret, path)
		require.Equal(t, http.StatusForbidden, code, path)
		require.Contains(t, body, "cannot be used here", path)
	}

	// Only the SHA-256 of the secret is stored.
	var hash string
	require.NoError(t, e.Pool.QueryRow(t.Context(), `SELECT secret_hash FROM toolrack.cli_sessions WHERE id = $1`, signIn.ID).Scan(&hash))
	require.NotContains(t, hash, strings.TrimPrefix(secret, auth.CLISecretPrefix))
	require.Len(t, hash, 64)

	// One that was never issued is refused outright.
	code, _ = withToken(t, e, auth.CLISecretPrefix+strings.Repeat("0", 64), "/api/open")
	require.Equal(t, http.StatusUnauthorized, code)
}

func TestCLISignInLastsWhileItIsUsed(t *testing.T) {
	e := authtest.New(t)
	ada := e.User(t, "ada", false)
	ctx := t.Context()
	used, _ := e.CLISignIn(t, ada.ID, "desk")
	idle, _ := e.CLISignIn(t, ada.ID, "old laptop")
	_, relay := e.CLISignIn(t, ada.ID, "server")

	// Sixty days, in which one is used every ten and one is only asked
	// about, as a relay's connection asks. Neither ends.
	for range 6 {
		e.Clock.Advance(10 * day)
		code, _ := withToken(t, e, used, "/api/members")
		require.Equal(t, http.StatusOK, code)
		live, err := e.Auth.TouchCLISession(ctx, relay.ID)
		require.NoError(t, err)
		require.True(t, live)
	}
	// The one nobody used ended after fourteen days.
	code, _ := withToken(t, e, idle, "/api/members")
	require.Equal(t, http.StatusUnauthorized, code)

	signIns, err := e.Auth.CLISessions(ctx, ada.ID)
	require.NoError(t, err)
	require.Len(t, signIns, 2)
	for _, s := range signIns {
		require.WithinDuration(t, e.Clock.Now().Add(14*day), s.ExpiresAt, time.Second, s.Name)
	}

	// Left alone, the used one ends too, and asking about it says so.
	e.Clock.Advance(14*day + time.Second)
	code, _ = withToken(t, e, used, "/api/members")
	require.Equal(t, http.StatusUnauthorized, code)
	live, err := e.Auth.TouchCLISession(ctx, relay.ID)
	require.NoError(t, err)
	require.False(t, live)
}

func TestCLISignInEnds(t *testing.T) {
	e := authtest.New(t)
	e.User(t, "root", true)
	ada := e.User(t, "ada", false)
	bob := e.User(t, "bob", false)
	ctx := t.Context()
	laptop, laptopSignIn := e.CLISignIn(t, ada.ID, "laptop")
	desk, deskSignIn := e.CLISignIn(t, ada.ID, "desk")
	bobs, _ := e.CLISignIn(t, bob.ID, "bob's")
	works := func(secret string) bool {
		code, _ := withToken(t, e, secret, "/api/members")
		return code == http.StatusOK
	}

	// Nobody signs another user's machine out, and it does not say it
	// exists.
	require.ErrorIs(t, e.Auth.CloseCLISession(ctx, bob.ID, laptopSignIn.ID), auth.ErrNotFound)
	require.True(t, works(laptop))

	require.NoError(t, e.Auth.CloseCLISession(ctx, ada.ID, laptopSignIn.ID))
	require.ErrorIs(t, e.Auth.CloseCLISession(ctx, ada.ID, laptopSignIn.ID), auth.ErrNotFound)
	require.False(t, works(laptop))
	require.True(t, works(desk))

	// A disabled owner's sign-in does not work, and works again after.
	require.NoError(t, e.Auth.SetDisabled(ctx, ada.ID, true))
	require.False(t, works(desk))
	live, err := e.Auth.TouchCLISession(ctx, deskSignIn.ID)
	require.NoError(t, err)
	require.False(t, live)
	require.NoError(t, e.Auth.SetDisabled(ctx, ada.ID, false))
	require.True(t, works(desk))

	// An administrator's password reset ends it, and nobody else's.
	require.NoError(t, e.Auth.SetPassword(ctx, ada.ID, "a temporary password", true))
	require.False(t, works(desk))
	require.True(t, works(bobs))
}

func TestCLISignInsAreLimitedPerPerson(t *testing.T) {
	e := authtest.New(t)
	ada := e.User(t, "ada", false)
	bob := e.User(t, "bob", false)
	ctx := t.Context()
	// Straight into the table: starting this many sign-ins from one address
	// is itself throttled.
	_, err := e.Pool.Exec(ctx, `INSERT INTO toolrack.cli_sessions (user_id, name, secret_hash, prefix, created_at, last_used_at, expires_at)
		SELECT $1, 'machine ' || n, 'hash ' || n, 'trc_', $2, $2, $3 FROM generate_series(1, 25) n`,
		ada.ID, e.Clock.Now(), e.Clock.Now().Add(day))
	require.NoError(t, err)

	start, err := e.Auth.StartDevice(ctx, "one more", "192.0.2.20")
	require.NoError(t, err)
	require.NoError(t, e.Auth.DecideDevice(ctx, ada.ID, start.UserCode, true))
	_, _, err = e.Auth.PollDevice(ctx, start.DeviceCode)
	require.ErrorIs(t, err, auth.ErrAccessDenied)

	// Someone else is not held to ada's count, and once ada's have ended
	// she can sign in again.
	e.CLISignIn(t, bob.ID, "bob's")
	e.Clock.Advance(day + time.Second)
	e.CLISignIn(t, ada.ID, "new")
	signIns, err := e.Auth.CLISessions(ctx, ada.ID)
	require.NoError(t, err)
	require.Len(t, signIns, 1)
}
