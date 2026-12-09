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
	b := &browser{t: t, handler: app(e)}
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

	plain, tok, err := e.Auth.CreateToken(t.Context(), ada.ID, "  laptop  ", auth.KindPersonal, 0)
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

	_, _, err = e.Auth.CreateToken(t.Context(), ada.ID, " ", auth.KindPersonal, 0)
	require.ErrorIs(t, err, auth.ErrTokenName)
	_, _, err = e.Auth.CreateToken(t.Context(), ada.ID, strings.Repeat("n", 101), auth.KindPersonal, 0)
	require.ErrorIs(t, err, auth.ErrTokenName)
}

func TestTokenAuthenticatesButNeverAdministers(t *testing.T) {
	e := authtest.New(t)
	root := e.User(t, "root", true)
	plain, _, err := e.Auth.CreateToken(t.Context(), root.ID, "agent", auth.KindPersonal, 0)
	require.NoError(t, err)

	code, body := withToken(t, e, plain, "/members")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "members", body)
	_, body = withToken(t, e, plain, "/open")
	require.Equal(t, "hello root", body)

	// The owner is an administrator. The token is still refused.
	code, body = withToken(t, e, plain, "/admin")
	require.Equal(t, http.StatusForbidden, code)
	require.Contains(t, body, "access token cannot be used here")
	code, _ = withToken(t, e, plain, "/session-only")
	require.Equal(t, http.StatusForbidden, code)

	// A token that is not valid is refused outright, even on a route open
	// to everyone and even beside a good session cookie.
	for _, bad := range []string{"trk_" + strings.Repeat("0", 64), "not-a-token", plain + "0"} {
		code, _ = withToken(t, e, bad, "/open")
		require.Equal(t, http.StatusUnauthorized, code, bad)
	}
	signedIn := signIn(t, e, "root")
	rec := signedIn.do(http.MethodGet, "/admin", nil, http.Header{"Authorization": {"Bearer trk_bad"}})
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	// And a valid token beside a session is still a token.
	rec = signedIn.do(http.MethodGet, "/admin", nil, http.Header{"Authorization": {"Bearer " + plain}})
	require.Equal(t, http.StatusForbidden, rec.Code)

	// A program that is not signed in gets a status, not a sign-in page.
	anon := &browser{t: t, handler: app(e)}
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

	revoked, revokedTok, err := e.Auth.CreateToken(ctx, ada.ID, "revoked", auth.KindPersonal, 0)
	require.NoError(t, err)
	short, _, err := e.Auth.CreateToken(ctx, ada.ID, "short", auth.KindPersonal, time.Hour)
	require.NoError(t, err)
	lasting, _, err := e.Auth.CreateToken(ctx, ada.ID, "lasting", auth.KindCLI, 0)
	require.NoError(t, err)

	// Nobody revokes another user's token, and it does not say it exists.
	require.ErrorIs(t, e.Auth.RevokeToken(ctx, bob.ID, revokedTok.ID), auth.ErrNotFound)
	code, _ := withToken(t, e, revoked, "/members")
	require.Equal(t, http.StatusOK, code)

	require.NoError(t, e.Auth.RevokeToken(ctx, ada.ID, revokedTok.ID))
	require.ErrorIs(t, e.Auth.RevokeToken(ctx, ada.ID, revokedTok.ID), auth.ErrNotFound)
	code, _ = withToken(t, e, revoked, "/members")
	require.Equal(t, http.StatusUnauthorized, code)

	tokens, err := e.Auth.Tokens(ctx, ada.ID)
	require.NoError(t, err)
	require.Len(t, tokens, 2)

	e.Clock.Advance(time.Hour + time.Second)
	code, _ = withToken(t, e, short, "/members")
	require.Equal(t, http.StatusUnauthorized, code, "expired")
	code, _ = withToken(t, e, lasting, "/members")
	require.Equal(t, http.StatusOK, code)
	tokens, err = e.Auth.Tokens(ctx, ada.ID)
	require.NoError(t, err)
	require.Len(t, tokens, 1)
	require.NotNil(t, tokens[0].LastUsed)

	// A password reset does not end tokens; disabling the user does.
	require.NoError(t, e.Auth.SetPassword(ctx, ada.ID, "a temporary password", true))
	code, _ = withToken(t, e, lasting, "/members")
	require.Equal(t, http.StatusOK, code)
	require.NoError(t, e.Auth.SetDisabled(ctx, ada.ID, true))
	code, _ = withToken(t, e, lasting, "/members")
	require.Equal(t, http.StatusUnauthorized, code)
}

func TestDeviceSignIn(t *testing.T) {
	e := authtest.New(t)
	ada := e.User(t, "ada", false)
	ctx := t.Context()

	start, err := e.Auth.StartDevice(ctx, "ada's\tlaptop\n")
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

	require.NoError(t, e.Auth.DecideDevice(ctx, ada.ID, start.UserCode, true))
	require.ErrorIs(t, e.Auth.DecideDevice(ctx, ada.ID, start.UserCode, false), auth.ErrUnknownUserCode, "an answer is final")

	e.Clock.Advance(auth.DefaultDeviceInterval)
	plain, tok, err := e.Auth.PollDevice(ctx, start.DeviceCode)
	require.NoError(t, err)
	require.Equal(t, auth.KindCLI, tok.Kind)
	require.Equal(t, "toolrack CLI on ada'slaptop", tok.Name)
	code, _ := withToken(t, e, plain, "/members")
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

	denied, err := e.Auth.StartDevice(ctx, "")
	require.NoError(t, err)
	require.NoError(t, e.Auth.DecideDevice(ctx, ada.ID, denied.UserCode, false))
	_, _, err = e.Auth.PollDevice(ctx, denied.DeviceCode)
	require.ErrorIs(t, err, auth.ErrAccessDenied)
	_, _, err = e.Auth.PollDevice(ctx, denied.DeviceCode)
	require.ErrorIs(t, err, auth.ErrExpiredToken, "a denial uses the code up")

	late, err := e.Auth.StartDevice(ctx, "")
	require.NoError(t, err)
	e.Clock.Advance(10*time.Minute + time.Second)
	_, err = e.Auth.LookupDevice(ctx, ada.ID, late.UserCode)
	require.ErrorIs(t, err, auth.ErrUnknownUserCode)
	require.ErrorIs(t, e.Auth.DecideDevice(ctx, ada.ID, late.UserCode, true), auth.ErrUnknownUserCode)
	_, _, err = e.Auth.PollDevice(ctx, late.DeviceCode)
	require.ErrorIs(t, err, auth.ErrExpiredToken)

	// Approved, then the approver is disabled before the CLI collects.
	stale, err := e.Auth.StartDevice(ctx, "")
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
	start, err := e.Auth.StartDevice(ctx, "")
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
