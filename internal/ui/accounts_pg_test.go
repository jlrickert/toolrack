package ui_test

import (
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

// site serves the interface the way toolrackd does, on a real listener.
func site(t *testing.T, env *authtest.Env) string {
	t.Helper()
	h := server.New(server.Options{
		Middleware: []func(http.Handler) http.Handler{env.Auth.Middleware},
		Mounts:     []func(chi.Router){ui.Mount(ui.Options{Auth: env.Auth, Clock: env.Clock, Migrations: current})},
	})
	srv := httptest.NewServer(h)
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

func TestAccountPagesHaveNothingInline(t *testing.T) {
	env := authtest.New(t)
	root := env.User(t, "root", true)
	b := newBrowser(t, site(t, env))
	_, body := b.get("/login")
	pages := map[string]string{"/login": body}
	b.signIn("root", authtest.Password)
	for _, path := range []string{"/account", "/account/password", "/admin/users", "/admin/users/" + strconv.FormatInt(root.ID, 10)} {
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
