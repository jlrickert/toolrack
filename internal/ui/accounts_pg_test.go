package ui_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/server"
	"github.com/jlrickert/toolrack/internal/ui"
)

// browser is a cookie-keeping client for a running interface. It does not
// follow redirects, so a test sees each answer.
type browser struct {
	t    *testing.T
	base string
	c    *http.Client
}

// assemble returns the handler toolrackd serves: the API and the interface
// behind the sign-in middleware.
func assemble(t *testing.T, env *authtest.Env) http.Handler {
	t.Helper()
	return server.New(server.Options{
		Middleware: []func(http.Handler) http.Handler{env.Auth.Middleware},
		Mounts: []func(chi.Router){
			api.MountAccount(api.AccountOptions{Auth: env.Auth}),
			api.MountGateway(api.GatewayOptions{Gateway: tools(t, env)}),
			ui.Mount(ui.Options{Auth: env.Auth, Clock: env.Clock, Migrations: current, Gateway: tools(t, env)}),
		},
	})
}

// site serves the interface the way toolrackd does, on a real listener.
func site(t *testing.T, env *authtest.Env) string {
	t.Helper()
	srv := httptest.NewServer(assemble(t, env))
	t.Cleanup(srv.Close)
	return srv.URL
}

func newBrowser(t *testing.T, base string) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	return &browser{t: t, base: base, c: &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// answer is a response with its body already read.
type answer struct {
	code    int
	header  http.Header
	cookies []*http.Cookie
}

func (b *browser) do(req *http.Request) (answer, string) {
	b.t.Helper()
	resp, err := b.c.Do(req)
	require.NoError(b.t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(b.t, err)
	return answer{code: resp.StatusCode, header: resp.Header, cookies: resp.Cookies()}, string(body)
}

func (b *browser) get(path string) (answer, string) {
	b.t.Helper()
	req, err := http.NewRequestWithContext(b.t.Context(), http.MethodGet, b.base+path, nil)
	require.NoError(b.t, err)
	return b.do(req)
}

var csrfField = regexp.MustCompile(`name="csrf" value="([0-9a-f]+)"`)

// csrf reads the session's token from a page, as a form would send it.
func (b *browser) csrf(path string) string {
	b.t.Helper()
	_, body := b.get(path)
	m := csrfField.FindStringSubmatch(body)
	require.NotNil(b.t, m, "no CSRF field on %s", path)
	return m[1]
}

// post sends a form. Pairs are name, value.
func (b *browser) post(path string, pairs ...string) (answer, string) {
	b.t.Helper()
	form := url.Values{}
	for i := 0; i+1 < len(pairs); i += 2 {
		form.Set(pairs[i], pairs[i+1])
	}
	req, err := http.NewRequestWithContext(b.t.Context(), http.MethodPost, b.base+path, strings.NewReader(form.Encode()))
	require.NoError(b.t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.do(req)
}

func (b *browser) signIn(username, password string) {
	b.t.Helper()
	resp, _ := b.post("/login", "username", username, "password", password)
	require.Equal(b.t, http.StatusSeeOther, resp.code)
}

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

// An access token works under /api/ and nowhere else. This asks every route
// the server has, so a route added later is covered without being listed.
func TestEveryRouteOutsideTheAPIRefusesAToken(t *testing.T) {
	env := authtest.New(t)
	root := env.User(t, "root", true)
	plain, _, err := env.Auth.CreateToken(t.Context(), root.ID, "agent", auth.KindPersonal, 0)
	require.NoError(t, err)
	h := assemble(t, env)

	fill := regexp.MustCompile(`\{[^}]+\}|\*`)
	seen := map[string]bool{}
	walk := func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		seen[route] = true
		req := httptest.NewRequestWithContext(t.Context(), method, fill.ReplaceAllString(route, "1"), nil)
		req.Header.Set("Authorization", "Bearer "+plain)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		refused := rec.Code == http.StatusForbidden && strings.Contains(rec.Body.String(), "access token cannot be used here")
		if strings.HasPrefix(route, auth.TokenPathPrefix) {
			require.False(t, refused, "%s %s", method, route)
		} else {
			require.True(t, refused, "%s %s answered %d", method, route, rec.Code)
		}
		return nil
	}
	routes, ok := h.(chi.Routes)
	require.True(t, ok)
	require.NoError(t, chi.Walk(routes, walk))
	// The walk saw the routes that matter most, not an empty router.
	for _, route := range []string{"/", "/healthz", "/login", "/device", "/account/tokens", "/admin/users/{id}/password", "/oauth/token", "/api/v1/whoami",
		"/api/v1/mcp", "/connections", "/connections/{id}/credential", "/connections/{id}/modes", "/connections/{id}/tools/{tool}/accept"} {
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
		_, tok, err := env.Auth.CreateToken(ctx, u.ID, name, auth.KindPersonal, 0)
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

	// Not signed in: sign in first, then come back to the code.
	resp, _ := b.get("/device?user_code=" + start.UserCode)
	require.Equal(t, "/login?next="+url.QueryEscape("/device?user_code="+start.UserCode), resp.header.Get("Location"))
	b.signIn("root", authtest.Password)

	resp, body := b.get("/device")
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, `name="user_code"`)
	resp, body = b.get("/device?user_code=BCDF-BCDF")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "not waiting for approval")

	// The page names who asks and shows the code; opening it approves nothing.
	resp, body = b.get("/device?user_code=" + start.UserCode)
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, start.UserCode)
	require.Contains(t, body, "&lt;laptop&gt;")
	_, _, err = env.Auth.PollDevice(t.Context(), start.DeviceCode)
	require.ErrorIs(t, err, auth.ErrAuthorizationPending)

	resp, _ = b.post("/device", "user_code", start.UserCode, "decision", "approve")
	require.Equal(t, http.StatusForbidden, resp.code, "approval needs the session's token")
	resp, _ = b.post("/device", "csrf", b.csrf("/account"), "user_code", start.UserCode, "decision", "approve")
	require.Equal(t, "/device?notice=cli-approved", resp.header.Get("Location"))
	_, body = b.get("/device?notice=cli-approved")
	require.Contains(t, body, "The CLI is signed in.")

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

func TestAccountPagesHaveNothingInline(t *testing.T) {
	env := authtest.New(t)
	root := env.User(t, "root", true)
	b := newBrowser(t, site(t, env))
	_, body := b.get("/login")
	pages := map[string]string{"/login": body}
	b.signIn("root", authtest.Password)
	start, err := env.Auth.StartDevice(t.Context(), "laptop", "192.0.2.1")
	require.NoError(t, err)
	for _, path := range []string{"/account", "/account/password", "/device", "/device?user_code=" + start.UserCode, "/admin/users", "/admin/users/" + strconv.FormatInt(root.ID, 10)} {
		resp, body := b.get(path)
		require.Equal(t, http.StatusOK, resp.code, path)
		pages[path] = body
	}
	for path, body := range pages {
		require.NotContains(t, body, "<style", path)
		require.NotContains(t, body, " style=", path)
		require.NotContains(t, body, " onclick=", path)
		require.NotContains(t, body, " onsubmit=", path)
		for _, part := range strings.Split(body, "<script")[1:] {
			require.True(t, strings.HasPrefix(part, ` src="/static/`), "%s has an inline script", path)
		}
	}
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
		require.Contains(t, body, `<dialog class="confirm" id="`+id+`" aria-labelledby="`+id+`-title">`)
	}
	require.Contains(t, body, `command="close" commandfor="disable" autofocus`, "Cancel has the focus")
}
