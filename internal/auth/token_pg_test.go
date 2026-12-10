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

// withToken requests path presenting an access token.
func withToken(t *testing.T, e *authtest.Env, token, path string, header ...string) (int, string) {
	t.Helper()
	b := &browser{t: t, handler: app(t, e)}
	h := http.Header{"Authorization": {"Bearer " + token}}
	for i := 0; i+1 < len(header); i += 2 {
		h.Set(header[i], header[i+1])
	}
	rec := b.do(http.MethodGet, path, nil, h)
	return rec.Code, rec.Body.String()
}

func TestTokensAreStoredHashedAndShownOnce(t *testing.T) {
	e := authtest.New(t)
	ada := e.User(t, "ada", false)

	plain, tok, err := e.Auth.CreateToken(t.Context(), ada.ID, "  laptop  ", 0)
	require.NoError(t, err)
	require.Regexp(t, `^trk_[0-9a-f]{64}$`, plain)
	require.Equal(t, "laptop", tok.Name)
	require.Equal(t, plain[:12], tok.Prefix)
	require.Nil(t, tok.ExpiresAt)

	// Nothing in the row lets anyone rebuild the token.
	var hash, prefix string
	require.NoError(t, e.Pool.QueryRow(t.Context(), `SELECT token_hash, prefix FROM toolrack.tokens WHERE id = $1`, tok.ID).Scan(&hash, &prefix))
	require.NotContains(t, hash, plain[4:])
	require.Len(t, prefix, 12)

	_, _, err = e.Auth.CreateToken(t.Context(), ada.ID, " ", 0)
	require.ErrorIs(t, err, auth.ErrTokenName)
	_, _, err = e.Auth.CreateToken(t.Context(), ada.ID, strings.Repeat("n", 101), 0)
	require.ErrorIs(t, err, auth.ErrTokenName)
}

// Rule: an access token works under /api/ and opens no page, whoever made
// it. What it may do under /api/ is the core's to say, and is proved
// through every door in internal/rules.
func TestATokenWorksUnderTheAPIAndOpensNoPage(t *testing.T) {
	e := authtest.New(t)
	root := e.User(t, "root", true)
	plain, _, err := e.Auth.CreateToken(t.Context(), root.ID, "agent", 0)
	require.NoError(t, err)

	code, body := withToken(t, e, plain, "/api/members")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "members", body)
	_, body = withToken(t, e, plain, "/api/open")
	require.Equal(t, "hello root", body)

	// Behind the gates a page sits behind it is refused, under /api as
	// well.
	code, body = withToken(t, e, plain, "/api/admin")
	require.Equal(t, http.StatusForbidden, code)
	require.Contains(t, body, "cannot be used here")
	code, _ = withToken(t, e, plain, "/api/session-only")
	require.Equal(t, http.StatusForbidden, code)

	// Outside /api a token is refused whatever the route asks for: a route
	// has to be put under /api before a token reaches it.
	for _, path := range []string{"/open", "/members", "/admin", "/session-only", "/nowhere", "/apix/open", "/api/../members", "//members"} {
		code, body = withToken(t, e, plain, path)
		require.Equal(t, http.StatusForbidden, code, path)
		require.Contains(t, body, "cannot be used here", path)
	}

	// A token that is not valid is refused outright, even on a route open
	// to everyone and even beside a good session cookie.
	for _, bad := range []string{"trk_" + strings.Repeat("0", 64), "not-a-token", plain + "0"} {
		code, _ = withToken(t, e, bad, "/api/open")
		require.Equal(t, http.StatusUnauthorized, code, bad)
	}
	signedIn := signIn(t, e, "root")
	rec := signedIn.do(http.MethodGet, "/api/admin", nil, http.Header{"Authorization": {"Bearer trk_bad"}})
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	// And a valid token beside a session is still a token.
	rec = signedIn.do(http.MethodGet, "/api/admin", nil, http.Header{"Authorization": {"Bearer " + plain}})
	require.Equal(t, http.StatusForbidden, rec.Code)
	rec = signedIn.do(http.MethodGet, "/admin", nil, http.Header{"Authorization": {"Bearer " + plain}})
	require.Equal(t, http.StatusForbidden, rec.Code)

	// A program that is not signed in gets a status, not a sign-in page.
	anon := &browser{t: t, handler: app(t, e)}
	rec = anon.do(http.MethodGet, "/members", nil, http.Header{"Accept": {"application/json"}})
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Equal(t, "Bearer", rec.Header().Get("WWW-Authenticate"))
}

func TestTokensEndByRevocationExpiryAndDisabling(t *testing.T) {
	e := authtest.New(t)
	e.User(t, "root", true)
	ada := e.User(t, "ada", false)
	bob := e.User(t, "bob", false)
	ctx := t.Context()

	revoked, revokedTok, err := e.Auth.CreateToken(ctx, ada.ID, "revoked", 0)
	require.NoError(t, err)
	short, _, err := e.Auth.CreateToken(ctx, ada.ID, "short", time.Hour)
	require.NoError(t, err)
	lasting, _, err := e.Auth.CreateToken(ctx, ada.ID, "lasting", 0)
	require.NoError(t, err)

	// Nobody revokes another user's token, and it does not say it exists.
	require.ErrorIs(t, e.Auth.RevokeToken(ctx, bob.ID, revokedTok.ID), auth.ErrNotFound)
	code, _ := withToken(t, e, revoked, "/api/members")
	require.Equal(t, http.StatusOK, code)

	require.NoError(t, e.Auth.RevokeToken(ctx, ada.ID, revokedTok.ID))
	require.ErrorIs(t, e.Auth.RevokeToken(ctx, ada.ID, revokedTok.ID), auth.ErrNotFound)
	code, _ = withToken(t, e, revoked, "/api/members")
	require.Equal(t, http.StatusUnauthorized, code)

	tokens, err := e.Auth.Tokens(ctx, ada.ID)
	require.NoError(t, err)
	require.Len(t, tokens, 2)

	e.Clock.Advance(time.Hour + time.Second)
	code, _ = withToken(t, e, short, "/api/members")
	require.Equal(t, http.StatusUnauthorized, code, "expired")
	code, _ = withToken(t, e, lasting, "/api/members")
	require.Equal(t, http.StatusOK, code)
	tokens, err = e.Auth.Tokens(ctx, ada.ID)
	require.NoError(t, err)
	require.Len(t, tokens, 1)
	require.NotNil(t, tokens[0].LastUsed)

	// Disabling the user ends their tokens, and enabling them again does
	// not bring a revoked one back.
	require.NoError(t, e.Auth.SetDisabled(ctx, ada.ID, true))
	code, _ = withToken(t, e, lasting, "/api/members")
	require.Equal(t, http.StatusUnauthorized, code)
	require.NoError(t, e.Auth.SetDisabled(ctx, ada.ID, false))
	code, _ = withToken(t, e, lasting, "/api/members")
	require.Equal(t, http.StatusOK, code)

	// An administrator's password reset revokes every token of the user,
	// and nobody else's.
	bobs, _, err := e.Auth.CreateToken(ctx, bob.ID, "bob's", 0)
	require.NoError(t, err)
	require.NoError(t, e.Auth.SetPassword(ctx, ada.ID, "a temporary password", true))
	code, _ = withToken(t, e, lasting, "/api/members")
	require.Equal(t, http.StatusUnauthorized, code)
	code, _ = withToken(t, e, bobs, "/api/members")
	require.Equal(t, http.StatusOK, code)

	// So does revoking them all, which also signs the user's CLI out and
	// says how many of both it ended.
	bobsCLI, _ := e.CLISignIn(t, bob.ID, "laptop")
	n, err := e.Auth.RevokeTokens(ctx, bob.ID)
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	code, _ = withToken(t, e, bobs, "/api/members")
	require.Equal(t, http.StatusUnauthorized, code)
	code, _ = withToken(t, e, bobsCLI, "/api/members")
	require.Equal(t, http.StatusUnauthorized, code)
	n, err = e.Auth.RevokeTokens(ctx, bob.ID)
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestStartingCLISignInsIsLimitedPerAddress(t *testing.T) {
	e := authtest.New(t)
	ctx := t.Context()
	for range 20 {
		_, err := e.Auth.StartDevice(ctx, "", "192.0.2.1")
		require.NoError(t, err)
	}
	_, err := e.Auth.StartDevice(ctx, "", "192.0.2.1")
	require.ErrorIs(t, err, auth.ErrThrottled)
	// Another address is not held back by the first.
	_, err = e.Auth.StartDevice(ctx, "", "192.0.2.2")
	require.NoError(t, err)
	e.Clock.Advance(11 * time.Minute)
	_, err = e.Auth.StartDevice(ctx, "", "192.0.2.1")
	require.NoError(t, err)
}

func TestDeviceSignIn(t *testing.T) {
	e := authtest.New(t)
	ada := e.User(t, "ada", false)
	ctx := t.Context()

	start, err := e.Auth.StartDevice(ctx, "ada's\tlaptop\n", "192.0.2.1")
	require.NoError(t, err)
	require.Regexp(t, `^[BCDFGHJKLMNPQRSTVWXZ]{4}-[BCDFGHJKLMNPQRSTVWXZ]{4}$`, start.UserCode)
	require.Equal(t, 10*time.Minute, start.ExpiresIn)

	// Nothing to hand out until a person approves.
	_, _, err = e.Auth.PollDevice(ctx, start.DeviceCode)
	require.ErrorIs(t, err, auth.ErrAuthorizationPending)
	_, _, err = e.Auth.PollDevice(ctx, start.DeviceCode)
	require.ErrorIs(t, err, auth.ErrSlowDown, "polled again too soon")
	e.Clock.Advance(auth.DefaultDeviceInterval)
	_, _, err = e.Auth.PollDevice(ctx, start.DeviceCode)
	require.ErrorIs(t, err, auth.ErrAuthorizationPending)

	// The person sees the code as typed in any case, and the machine's name
	// with its control characters gone.
	pending, err := e.Auth.LookupDevice(ctx, ada.ID, strings.ToLower(strings.ReplaceAll(start.UserCode, "-", " ")))
	require.NoError(t, err)
	require.Equal(t, start.UserCode, pending.UserCode)
	require.Equal(t, "ada'slaptop", pending.ClientName)
	// And when it was started and from where, which the requester did not
	// choose.
	require.Equal(t, auth.DefaultDeviceInterval, pending.Age)
	require.Equal(t, "192.0.2.1", pending.RemoteAddr)

	require.NoError(t, e.Auth.DecideDevice(ctx, ada.ID, start.UserCode, true))
	require.ErrorIs(t, e.Auth.DecideDevice(ctx, ada.ID, start.UserCode, false), auth.ErrUnknownUserCode, "an answer is final")

	e.Clock.Advance(auth.DefaultDeviceInterval)
	plain, signIn, err := e.Auth.PollDevice(ctx, start.DeviceCode)
	require.NoError(t, err)
	require.Equal(t, "ada'slaptop", signIn.Name)
	require.True(t, strings.HasPrefix(plain, auth.CLISecretPrefix), "a sign-in's secret is told from an access token")
	// It is the CLI's sign-in, and no access token was made.
	tokens, err := e.Auth.Tokens(ctx, ada.ID)
	require.NoError(t, err)
	require.Empty(t, tokens)
	code, _ := withToken(t, e, plain, "/api/members")
	require.Equal(t, http.StatusOK, code)

	// The device code worked once.
	_, _, err = e.Auth.PollDevice(ctx, start.DeviceCode)
	require.ErrorIs(t, err, auth.ErrExpiredToken)
	_, _, err = e.Auth.PollDevice(ctx, "never issued")
	require.ErrorIs(t, err, auth.ErrExpiredToken)
}

func TestDeviceSignInDeniedExpiredOrByADisabledUser(t *testing.T) {
	e := authtest.New(t)
	e.User(t, "root", true)
	ada := e.User(t, "ada", false)
	ctx := t.Context()

	denied, err := e.Auth.StartDevice(ctx, "", "192.0.2.1")
	require.NoError(t, err)
	require.NoError(t, e.Auth.DecideDevice(ctx, ada.ID, denied.UserCode, false))
	_, _, err = e.Auth.PollDevice(ctx, denied.DeviceCode)
	require.ErrorIs(t, err, auth.ErrAccessDenied)
	_, _, err = e.Auth.PollDevice(ctx, denied.DeviceCode)
	require.ErrorIs(t, err, auth.ErrExpiredToken, "a denial uses the code up")

	late, err := e.Auth.StartDevice(ctx, "", "192.0.2.1")
	require.NoError(t, err)
	e.Clock.Advance(10*time.Minute + time.Second)
	_, err = e.Auth.LookupDevice(ctx, ada.ID, late.UserCode)
	require.ErrorIs(t, err, auth.ErrUnknownUserCode)
	require.ErrorIs(t, e.Auth.DecideDevice(ctx, ada.ID, late.UserCode, true), auth.ErrUnknownUserCode)
	_, _, err = e.Auth.PollDevice(ctx, late.DeviceCode)
	require.ErrorIs(t, err, auth.ErrExpiredToken)

	// Approved, then the approver is disabled before the CLI collects.
	stale, err := e.Auth.StartDevice(ctx, "", "192.0.2.1")
	require.NoError(t, err)
	require.NoError(t, e.Auth.DecideDevice(ctx, ada.ID, stale.UserCode, true))
	require.NoError(t, e.Auth.SetDisabled(ctx, ada.ID, true))
	_, _, err = e.Auth.PollDevice(ctx, stale.DeviceCode)
	require.ErrorIs(t, err, auth.ErrAccessDenied)
	var n int
	require.NoError(t, e.Pool.QueryRow(ctx, `SELECT count(*) FROM toolrack.tokens`).Scan(&n))
	require.Zero(t, n)
}

func TestGuessingUserCodesIsThrottled(t *testing.T) {
	e := authtest.New(t)
	ada := e.User(t, "ada", false)
	ctx := t.Context()
	start, err := e.Auth.StartDevice(ctx, "", "192.0.2.1")
	require.NoError(t, err)

	for range 5 {
		_, err := e.Auth.LookupDevice(ctx, ada.ID, "BCDF-BCDF")
		require.ErrorIs(t, err, auth.ErrUnknownUserCode)
	}
	_, err = e.Auth.LookupDevice(ctx, ada.ID, start.UserCode)
	require.ErrorIs(t, err, auth.ErrThrottled, "even the right code waits")
	e.Clock.Advance(11 * time.Minute)
	_, err = e.Auth.LookupDevice(ctx, ada.ID, "BCDF-BCDF")
	require.ErrorIs(t, err, auth.ErrUnknownUserCode)
}
