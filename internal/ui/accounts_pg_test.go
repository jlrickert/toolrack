package ui_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/httpauth"
)

func TestSignInAndOut(t *testing.T) {
	env := authtest.New(t)
	env.User(t, "root", true)
	b := newBrowser(t, site(t, env))

	resp, _ := b.get("/admin")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/login?next=%2Fadmin", resp.header.Get("Location"))

	// A wrong password and an unknown user get the same answer.
	resp, wrong := b.post("/login", "username", "root", "password", "not the password")
	require.Equal(t, http.StatusUnauthorized, resp.code)
	resp, unknown := b.post("/login", "username", "nobody", "password", "not the password")
	require.Equal(t, http.StatusUnauthorized, resp.code)
	require.Contains(t, wrong, string(auth.ErrInvalidCredentials))
	require.Equal(t, strings.ReplaceAll(wrong, `value="root"`, ``), strings.ReplaceAll(unknown, `value="nobody"`, ``))
	require.NotContains(t, wrong, "not the password", "a password is never sent back")

	// Signing in returns to where the person was going, and only there.
	resp, _ = b.post("/login", "username", "ROOT", "password", authtest.Password, "next", "/admin")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/admin", resp.header.Get("Location"))
	cookie := resp.cookies[0]
	require.True(t, cookie.HttpOnly)
	require.Equal(t, http.SameSiteLaxMode, cookie.SameSite)

	resp, body := b.get("/admin")
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, `<a href="/admin/users">Users</a>`)
	require.Contains(t, body, `<a href="/account">root</a>`)
	resp, _ = b.get("/login?next=/account")
	require.Equal(t, "/account", resp.header.Get("Location"), "a signed-in person skips the form")

	// Signing out needs the session's token, then ends the session.
	resp, _ = b.post("/logout")
	require.Equal(t, http.StatusForbidden, resp.code)
	resp, _ = b.post("/logout", "csrf", b.csrf("/account"))
	require.Equal(t, http.StatusSeeOther, resp.code)
	resp, _ = b.get("/admin")
	require.Equal(t, http.StatusSeeOther, resp.code)

	other := newBrowser(t, site(t, env))
	resp, _ = other.post("/login", "username", "root", "password", authtest.Password, "next", "https://elsewhere.example/")
	require.Equal(t, "/", resp.header.Get("Location"), "sign-in never sends a person to another site")
}

func TestCrossSitePostIsRefused(t *testing.T) {
	env := authtest.New(t)
	env.User(t, "root", true)
	base := site(t, env)
	b := newBrowser(t, base)

	// Even sign-in, which has no session to hold a token yet.
	form := strings.NewReader(url.Values{"username": {"root"}, "password": {authtest.Password}}.Encode())
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/login", form)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Origin", "https://elsewhere.example")
	resp, _ := b.do(req)
	require.Equal(t, http.StatusForbidden, resp.code)
	require.Empty(t, resp.cookies)
}

func TestAdministratorManagesUsers(t *testing.T) {
	env := authtest.New(t)
	root := env.User(t, "root", true)
	base := site(t, env)
	b := newBrowser(t, base)
	b.signIn("root", authtest.Password)
	token := b.csrf("/admin/users")

	// Refused forms say why and keep what was typed, except the password.
	resp, body := b.post("/admin/users", "csrf", token, "username", "Sam Smith", "password", authtest.Password)
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, string(auth.ErrInvalidUsername))
	require.Contains(t, body, `value="Sam Smith"`)
	resp, body = b.post("/admin/users", "csrf", token, "username", "sam", "password", "short")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "at least 12")
	require.NotContains(t, body, `"short"`)
	resp, _ = b.post("/admin/users", "csrf", token, "username", "root", "password", authtest.Password)
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)

	resp, _ = b.post("/admin/users", "csrf", token, "username", "sam", "display_name", "Sam", "password", authtest.Password)
	require.Equal(t, http.StatusSeeOther, resp.code)
	page := strings.TrimSuffix(resp.header.Get("Location"), "?notice=created")
	resp, body = b.get(page + "?notice=created")
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, "The user was created.")
	require.Contains(t, body, `<span class="state warn">must change password</span>`)

	// The new user must choose a password before anything else, and is not
	// an administrator afterwards either.
	sam := newBrowser(t, base)
	sam.signIn("sam", authtest.Password)
	resp, _ = sam.get("/account")
	require.Equal(t, "/account/password", resp.header.Get("Location"))
	samToken := sam.csrf("/account/password")
	resp, _ = sam.post("/account/sessions/close-others", "csrf", samToken)
	require.Equal(t, http.StatusForbidden, resp.code)
	resp, body = sam.post("/account/password", "csrf", samToken, "current", authtest.Password, "new", "a much better secret", "confirm", "a much bettr secret")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "not the same")
	resp, _ = sam.post("/account/password", "csrf", samToken, "current", authtest.Password, "new", "a much better secret", "confirm", "a much better secret")
	require.Equal(t, "/account?notice=password", resp.header.Get("Location"))
	resp, body = sam.get("/account")
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, "this one")
	resp, _ = sam.get("/admin/users")
	require.Equal(t, http.StatusForbidden, resp.code)
	resp, _ = sam.post(page+"/admin", "csrf", samToken, "value", "1")
	require.Equal(t, http.StatusForbidden, resp.code, "a user cannot promote themselves")

	// Without the token nothing changes.
	resp, _ = b.post(page+"/disabled", "value", "1")
	require.Equal(t, http.StatusForbidden, resp.code)

	// An administrator cannot take away their own access: the page offers
	// no button for it, and a hand-made request is refused.
	rootPage := "/admin/users/" + strconv.FormatInt(root.ID, 10)
	_, body = b.get(rootPage)
	require.NotContains(t, body, rootPage+"/disabled")
	for _, change := range []string{"/admin", "/disabled"} {
		value := map[string]string{"/admin": "0", "/disabled": "1"}[change]
		resp, body = b.post(rootPage+change, "csrf", token, "value", value)
		require.Equal(t, http.StatusUnprocessableEntity, resp.code, change)
		require.Contains(t, body, "your own access", change)
	}
	resp, _ = b.get("/admin")
	require.Equal(t, http.StatusOK, resp.code, "still signed in, still an administrator")

	// Resetting a password signs the user out and makes them choose again.
	resp, _ = b.post(page+"/password", "csrf", token, "password", "temporary words here")
	require.Equal(t, http.StatusSeeOther, resp.code)
	resp, _ = sam.get("/account")
	require.Equal(t, "/login?next=%2Faccount", resp.header.Get("Location"))
	sam.signIn("sam", "temporary words here")
	resp, _ = sam.get("/account")
	require.Equal(t, "/account/password", resp.header.Get("Location"))

	// Disabling signs the user out and keeps them out.
	resp, _ = b.post(page+"/disabled", "csrf", token, "value", "1")
	require.Equal(t, http.StatusSeeOther, resp.code)
	resp, _ = sam.get("/account/password")
	require.Equal(t, http.StatusSeeOther, resp.code)
	resp, _ = sam.post("/login", "username", "sam", "password", "temporary words here")
	require.Equal(t, http.StatusUnauthorized, resp.code)

	resp, _ = b.get("/admin/users/999999")
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, _ = b.get("/admin/users/x")
	require.Equal(t, http.StatusNotFound, resp.code)
}

var shownToken = regexp.MustCompile(`trk_[0-9a-f]{64}`)

func TestAccessTokensOnTheAccountPage(t *testing.T) {
	env := authtest.New(t)
	root := env.User(t, "root", true)
	base := site(t, env)
	b := newBrowser(t, base)
	b.signIn("root", authtest.Password)
	token := b.csrf("/account")

	resp, body := b.post("/account/tokens", "csrf", token, "name", "", "lifetime", "90")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, string(auth.ErrTokenName))
	resp, _ = b.post("/account/tokens", "csrf", token, "name", "ci", "lifetime", "forever")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)

	// The new token is in this answer, which is never cached, and nowhere
	// after it.
	resp, body = b.post("/account/tokens", "csrf", token, "name", "ci <runner>", "lifetime", "30")
	require.Equal(t, http.StatusOK, resp.code)
	require.Equal(t, "no-store", resp.header.Get("Cache-Control"))
	plain := shownToken.FindString(body)
	require.NotEmpty(t, plain)
	require.Contains(t, body, "ci &lt;runner&gt;")
	_, body = b.get("/account")
	require.NotContains(t, body, plain)
	require.Contains(t, body, plain[:12]+"…")

	// The token works for the API and for nothing a person must do.
	as := func(method, path string) int {
		req, err := http.NewRequestWithContext(t.Context(), method, base+path, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+plain)
		resp, _ := newBrowser(t, base).do(req)
		return resp.code
	}
	require.Equal(t, http.StatusForbidden, as(http.MethodGet, "/admin"))
	require.Equal(t, http.StatusForbidden, as(http.MethodGet, "/admin/users"))
	require.Equal(t, http.StatusForbidden, as(http.MethodGet, "/account"))
	require.Equal(t, http.StatusForbidden, as(http.MethodPost, "/account/tokens"), "a token cannot make tokens")
	require.Equal(t, http.StatusForbidden, as(http.MethodPost, "/account/password"))
	require.Equal(t, http.StatusForbidden, as(http.MethodPost, "/device"), "a token cannot approve a sign-in")
	require.Equal(t, http.StatusForbidden, as(http.MethodPost, "/admin/users/"+strconv.FormatInt(root.ID, 10)+"/password"))

	// Revoking needs the session's token, and only reaches one's own.
	tokens, err := env.Auth.Tokens(t.Context(), root.ID)
	require.NoError(t, err)
	revoke := "/account/tokens/" + strconv.FormatInt(tokens[0].ID, 10) + "/revoke"
	resp, _ = b.post(revoke)
	require.Equal(t, http.StatusForbidden, resp.code)
	env.User(t, "sam", false)
	other := newBrowser(t, base)
	other.signIn("sam", authtest.Password)
	resp, _ = other.post(revoke, "csrf", other.csrf("/account"))
	require.Equal(t, http.StatusNotFound, resp.code)

	resp, _ = b.post(revoke, "csrf", token)
	require.Equal(t, "/account?notice=token-revoked", resp.header.Get("Location"))
	_, body = b.get("/account")
	require.Contains(t, body, "No access tokens.")
}

// Rule: a person chooses the theme their own pages are shown in, from the
// ones there are. It is kept with their account, so it is theirs in every
// browser, and nobody else's pages change.
func TestAPersonChoosesTheirTheme(t *testing.T) {
	env := authtest.New(t)
	env.User(t, "pat", false)
	env.User(t, "sam", false)
	base := site(t, env)
	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)

	_, body := b.get("/account")
	require.Contains(t, body, `<html lang="en">`, "the default theme is not named")
	require.Contains(t, body, `<option value="" selected>Cortex</option>`)

	resp, body := b.post("/account/theme", "csrf", b.csrf("/account"), "theme", "none-such")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "Choose one of the themes listed.")

	resp, _ = b.post("/account/theme", "csrf", b.csrf("/account"), "theme", "kanagawa-wave")
	require.Equal(t, "/account?notice=theme", resp.header.Get("Location"))

	again := newBrowser(t, base)
	again.signIn("pat", authtest.Password)
	_, body = again.get("/account")
	require.Contains(t, body, `<html lang="en" data-theme="kanagawa-wave">`)
	require.Contains(t, body, `<option value="kanagawa-wave" selected>Kanagawa Wave</option>`)

	other := newBrowser(t, base)
	other.signIn("sam", authtest.Password)
	_, body = other.get("/account")
	require.Contains(t, body, `<html lang="en">`)
}

func TestCommandLineSignInsOnTheAccountPage(t *testing.T) {
	env := authtest.New(t)
	root := env.User(t, "root", true)
	sam := env.User(t, "sam", false)
	base := site(t, env)
	b := newBrowser(t, base)
	b.signIn("root", authtest.Password)

	_, body := b.get("/account")
	require.Contains(t, body, "The command line is not signed in anywhere.")

	secret, _ := env.CLISignIn(t, sam.ID, "sam's <laptop>")
	_, desk := env.CLISignIn(t, sam.ID, "desk")
	other := newBrowser(t, base)
	other.signIn("sam", authtest.Password)
	_, body = other.get("/account")
	require.Contains(t, body, `<th scope="row" data-label="Machine">sam&#39;s &lt;laptop&gt;</th>`)
	require.Contains(t, body, `<th scope="row" data-label="Machine">desk</th>`)
	require.NotContains(t, body, secret)
	require.NotContains(t, body, "trc_", "nothing of the secret is shown")
	// It is not among the access tokens, and nothing says who made what.
	require.Contains(t, body, "No access tokens.")
	require.NotContains(t, body, "Made by")
	_, body = b.get("/account")
	require.NotContains(t, body, "desk", "nobody sees another person's machines")

	// Signing one out needs the session's token, and only reaches one's own.
	closeDesk := "/account/cli/" + strconv.FormatInt(desk.ID, 10) + "/close"
	resp, _ := other.post(closeDesk)
	require.Equal(t, http.StatusForbidden, resp.code)
	resp, _ = b.post(closeDesk, "csrf", b.csrf("/account"))
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, _ = other.post(closeDesk, "csrf", other.csrf("/account"))
	require.Equal(t, "/account?notice=cli-closed", resp.header.Get("Location"))
	_, body = other.get(resp.header.Get("Location"))
	require.Contains(t, body, "The machine was signed out.")
	require.NotContains(t, body, `data-label="Machine">desk<`)

	// An administrator sees a user's machines and signs one out; the id in
	// the address must be that user's.
	page := "/admin/users/" + strconv.FormatInt(sam.ID, 10)
	_, body = b.get(page)
	require.Contains(t, body, `data-label="Machine">sam&#39;s &lt;laptop&gt;</th>`)
	signIns, err := env.Auth.CLISessions(t.Context(), sam.ID)
	require.NoError(t, err)
	require.Len(t, signIns, 1)
	id := strconv.FormatInt(signIns[0].ID, 10)
	resp, body = b.post("/admin/users/"+strconv.FormatInt(root.ID, 10)+"/cli/"+id+"/close", "csrf", b.csrf(page))
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "not one of this user&#39;s command-line sign-ins")
	resp, _ = b.post(page+"/cli/"+id+"/close", "csrf", b.csrf(page))
	require.Equal(t, page+"?notice=cli-closed", resp.header.Get("Location"))
	signIns, err = env.Auth.CLISessions(t.Context(), sam.ID)
	require.NoError(t, err)
	require.Empty(t, signIns)

	// "Revoke all" ends both kinds.
	env.CLISignIn(t, sam.ID, "again")
	_, _, err = env.Auth.CreateToken(t.Context(), sam.ID, "agent", 0)
	require.NoError(t, err)
	resp, _ = b.post(page+"/tokens/revoke", "csrf", b.csrf(page))
	require.Equal(t, http.StatusSeeOther, resp.code)
	signIns, err = env.Auth.CLISessions(t.Context(), sam.ID)
	require.NoError(t, err)
	require.Empty(t, signIns)
	tokens, err := env.Auth.Tokens(t.Context(), sam.ID)
	require.NoError(t, err)
	require.Empty(t, tokens)
}

// An access token works under /api/ and nowhere else, and so does the CLI's
// sign-in. This asks every route the server has with each, so a route added
// later is covered without being listed.
func TestEveryRouteOutsideTheAPIRefusesAToken(t *testing.T) {
	env := authtest.New(t)
	root := env.User(t, "root", true)
	token, _, err := env.Auth.CreateToken(t.Context(), root.ID, "agent", 0)
	require.NoError(t, err)
	signIn, _ := env.CLISignIn(t, root.ID, "laptop")
	h := assemble(t, env, newGateway(t, env))

	fill := regexp.MustCompile(`\{[^}]+\}|\*`)
	seen := map[string]bool{}
	walk := func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		seen[route] = true
		for _, plain := range []string{token, signIn} {
			req := httptest.NewRequestWithContext(t.Context(), method, fill.ReplaceAllString(route, "1"), nil)
			req.Header.Set("Authorization", "Bearer "+plain)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			refused := rec.Code == http.StatusForbidden && strings.Contains(rec.Body.String(), "cannot be used here")
			if strings.HasPrefix(route, httpauth.TokenPathPrefix) {
				require.False(t, refused, "%s %s", method, route)
			} else {
				require.True(t, refused, "%s %s answered %d", method, route, rec.Code)
			}
		}
		return nil
	}
	routes, ok := h.(chi.Routes)
	require.True(t, ok)
	require.NoError(t, chi.Walk(routes, walk))
	// The walk saw the routes that matter most, not an empty router.
	for _, route := range []string{"/", "/healthz", "/login", "/device", "/device/check", "/account/tokens", "/account/cli/{id}/close", "/admin/users/{id}/cli/{cli}/close", "/admin/users/{id}/password", "/oauth/token", "/api/v1/whoami",
		"/api/v1/mcp", "/@{namespace}", "/@{namespace}/racks", "/@{namespace}/connections", "/@{namespace}/connections/{connection}/credential",
		"/@{namespace}/racks/{rack}/connections/{connection}/tools/{tool}/mode", "/@{namespace}/racks/{rack}/connections/{connection}/tools/{tool}/rule/submit", "/@{namespace}/connections/{connection}/tools/{tool}/accept", "/@{namespace}/relays/{relay}/disconnect", "/@{namespace}/relays/{relay}/forget"} {
		require.True(t, seen[route], route)
	}
}

func TestAdministratorRevokesAUsersTokens(t *testing.T) {
	env := authtest.New(t)
	env.User(t, "root", true)
	sam := env.User(t, "sam", false)
	amy := env.User(t, "amy", false)
	ctx := t.Context()
	mint := func(u auth.User, name string) auth.Token {
		_, tok, err := env.Auth.CreateToken(ctx, u.ID, name, 0)
		require.NoError(t, err)
		return tok
	}
	first, amys := mint(sam, "sam <one>"), mint(amy, "amy's")
	mint(sam, "sam two")
	mint(sam, "sam three")
	live := func(u auth.User) int {
		tokens, err := env.Auth.Tokens(ctx, u.ID)
		require.NoError(t, err)
		return len(tokens)
	}

	base := site(t, env)
	b := newBrowser(t, base)
	b.signIn("root", authtest.Password)
	page := "/admin/users/" + strconv.FormatInt(sam.ID, 10)
	_, body := b.get(page)
	require.Contains(t, body, "sam &lt;one&gt;")
	require.Contains(t, body, first.Prefix+"…")
	require.NotContains(t, body, "amy's")
	token := b.csrf(page)

	// One token, and only one of this user's: another user's id in this
	// user's address revokes nothing.
	resp, _ := b.post(page+"/tokens/"+strconv.FormatInt(amys.ID, 10)+"/revoke", "csrf", token)
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Equal(t, 1, live(amy))
	resp, _ = b.post(page+"/tokens/"+strconv.FormatInt(first.ID, 10)+"/revoke", "csrf", token)
	require.Equal(t, page+"?notice=token-revoked", resp.header.Get("Location"))
	require.Equal(t, 2, live(sam))

	// All of them.
	resp, _ = b.post(page+"/tokens/revoke", "csrf", token)
	require.Equal(t, page+"?notice=tokens-revoked", resp.header.Get("Location"))
	require.Zero(t, live(sam))
	require.Equal(t, 1, live(amy))
	_, body = b.get(page + "?notice=tokens-revoked")
	require.Contains(t, body, "access tokens were revoked")
	require.Contains(t, body, "No access tokens.")

	// A reset says what it does to tokens. Only an administrator does any
	// of this.
	mint(sam, "sam four")
	resp, _ = b.post(page+"/password", "csrf", token, "password", "a temporary password")
	require.Equal(t, page+"?notice=password-reset", resp.header.Get("Location"))
	require.Zero(t, live(sam))
	other := newBrowser(t, base)
	other.signIn("amy", authtest.Password)
	resp, _ = other.post(page+"/tokens/revoke", "csrf", other.csrf("/account"))
	require.Equal(t, http.StatusForbidden, resp.code)
}

func TestApprovingACLISignIn(t *testing.T) {
	env := authtest.New(t)
	root := env.User(t, "root", true)
	b := newBrowser(t, site(t, env))

	start, err := env.Auth.StartDevice(t.Context(), "<laptop>", "192.0.2.1")
	require.NoError(t, err)

	// Not signed in: sign in first, then come back to the page.
	resp, _ := b.get("/device")
	require.Equal(t, "/login?next="+url.QueryEscape("/device"), resp.header.Get("Location"))
	b.signIn("root", authtest.Password)

	resp, body := b.get("/device")
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, `name="user_code"`)
	require.Contains(t, body, `method="post" action="/device/check"`)

	// A code in the address is ignored: it is neither looked up nor shown,
	// so a link cannot carry someone to the approval.
	resp, body = b.get("/device?user_code=" + start.UserCode)
	require.Equal(t, http.StatusOK, resp.code)
	require.NotContains(t, body, start.UserCode)
	require.NotContains(t, body, "Approve")

	// The typed code is posted, with the session's token.
	resp, _ = b.post("/device/check", "user_code", start.UserCode)
	require.Equal(t, http.StatusForbidden, resp.code, "looking a code up needs the session's token")
	resp, body = b.post("/device/check", "csrf", b.csrf("/device"), "user_code", "BCDF-BCDF")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "not waiting for approval")

	// The page names who asks, when and from where, and shows the code;
	// opening it approves nothing.
	env.Clock.Advance(2 * time.Minute)
	resp, body = b.post("/device/check", "csrf", b.csrf("/device"), "user_code", start.UserCode)
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, start.UserCode)
	require.Contains(t, body, "&lt;laptop&gt;")
	require.Contains(t, body, "started 2 minutes ago, from the address <code>192.0.2.1</code>")
	_, _, err = env.Auth.PollDevice(t.Context(), start.DeviceCode)
	require.ErrorIs(t, err, auth.ErrAuthorizationPending)

	resp, _ = b.post("/device", "user_code", start.UserCode, "decision", "approve")
	require.Equal(t, http.StatusForbidden, resp.code, "approval needs the session's token")
	resp, _ = b.post("/device", "csrf", b.csrf("/account"), "user_code", start.UserCode, "decision", "approve")
	require.Equal(t, "/device?notice=cli-approved", resp.header.Get("Location"))
	_, body = b.get("/device?notice=cli-approved")
	// Said on the page, where it stays: a toast would fade and leave the
	// page with nothing on it.
	require.Contains(t, body, `<p class="flash ok" role="status">The CLI is signed in.`)
	require.NotContains(t, body, `class="toast`)
	require.Contains(t, body, `<a href="/device">enter its code</a>`)
	require.NotContains(t, body, `name="user_code"`)

	env.Clock.Advance(auth.DefaultDeviceInterval)
	_, tok, err := env.Auth.PollDevice(t.Context(), start.DeviceCode)
	require.NoError(t, err)
	require.Equal(t, root.ID, tok.UserID)

	// Anything but an explicit approval is a denial.
	second, err := env.Auth.StartDevice(t.Context(), "", "192.0.2.1")
	require.NoError(t, err)
	resp, _ = b.post("/device", "csrf", b.csrf("/account"), "user_code", second.UserCode, "decision", "")
	require.Equal(t, "/device?notice=cli-denied", resp.header.Get("Location"))
	_, _, err = env.Auth.PollDevice(t.Context(), second.DeviceCode)
	require.ErrorIs(t, err, auth.ErrAccessDenied)
}

func TestUsersListFiltersAndPages(t *testing.T) {
	env := authtest.New(t)
	env.User(t, "root", true)
	for i := range 24 {
		env.User(t, fmt.Sprintf("member%02d", i), false)
	}
	_, err := env.Auth.CreateUser(t.Context(), auth.NewUser{Username: "pat", DisplayName: "Pat 100%", Password: authtest.Password})
	require.NoError(t, err)
	b := newBrowser(t, site(t, env))
	b.signIn("root", authtest.Password)

	// 26 accounts: a full first page, and the way to the second.
	_, body := b.get("/admin/users")
	require.Equal(t, 20, strings.Count(body, `data-label="Username"`))
	require.Contains(t, body, "1 to 20 of 26")
	require.Contains(t, body, `<a href="/admin/users?page=2" rel="next">Next</a>`)
	require.Contains(t, body, `<span aria-disabled="true">Previous</span>`)

	_, body = b.get("/admin/users?page=2")
	require.Equal(t, 6, strings.Count(body, `data-label="Username"`))
	require.Contains(t, body, "21 to 26 of 26")
	require.Contains(t, body, `<a href="/admin/users" rel="prev">Previous</a>`)

	// A page past the end, or one that is no number, still shows a page.
	_, body = b.get("/admin/users?page=99")
	require.Contains(t, body, "21 to 26 of 26")
	_, body = b.get("/admin/users?page=-3")
	require.Contains(t, body, "1 to 20 of 26")

	// The filter narrows the list and travels with the pager.
	_, body = b.get("/admin/users?q=MEMBER")
	require.Contains(t, body, "1 to 20 of 24")
	require.Contains(t, body, `<a href="/admin/users?page=2&amp;q=MEMBER" rel="next">Next</a>`)
	require.Contains(t, body, `value="MEMBER"`)

	_, body = b.get("/admin/users?role=admin")
	require.Equal(t, 1, strings.Count(body, `data-label="Username"`))
	require.Contains(t, body, ">root<")
	require.NotContains(t, body, `class="pager"`, "one page needs no pager")
	_, body = b.get("/admin/users?role=user&q=member0")
	require.Equal(t, 10, strings.Count(body, `data-label="Username"`))

	// A query is plain text: % and _ match themselves only.
	_, body = b.get("/admin/users?q=" + url.QueryEscape("%"))
	require.Equal(t, 1, strings.Count(body, `data-label="Username"`))
	_, body = b.get("/admin/users?q=" + url.QueryEscape("member_0"))
	require.Contains(t, body, "No account matches.")

	// An unknown role is no filter.
	_, body = b.get("/admin/users?role=owner")
	require.Contains(t, body, "1 to 20 of 26")
}

func TestDangerousChangesAskFirst(t *testing.T) {
	env := authtest.New(t)
	env.User(t, "root", true)
	sam := env.User(t, "sam", false)
	b := newBrowser(t, site(t, env))
	b.signIn("root", authtest.Password)

	_, body := b.get("/admin/users/" + strconv.FormatInt(sam.ID, 10))
	for _, id := range []string{"disable", "reset-password"} {
		// The page's button only opens the dialog; the form inside makes the change.
		require.Contains(t, body, `command="show-modal" commandfor="`+id+`"`)
		require.Contains(t, body, `<dialog class="confirm" id="`+id+`" aria-labelledby="`+id+`-title" aria-describedby="`+id+`-text">`)
	}
	require.Contains(t, body, `command="close" commandfor="disable" autofocus`, "Cancel has the focus")
}
