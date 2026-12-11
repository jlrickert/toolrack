package ui_test

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/httpauth"
	"github.com/jlrickert/toolrack/internal/migrations"
	"github.com/jlrickert/toolrack/internal/server"
	"github.com/jlrickert/toolrack/internal/ui"
)

// What the tests of this package share. Two ways to ask for a page: get and
// getAs call the interface alone, with whoever the test says is signed in;
// a browser signs in to the whole server, as toolrackd assembles it.

// asAdmin returns a context that carries a signed-in administrator, which
// every page under /admin requires.
func asAdmin(t *testing.T) context.Context {
	t.Helper()
	return httpauth.WithPerson(t.Context(), auth.User{ID: 1, Username: "root", IsAdmin: true})
}

// getAs requests path as user, or as nobody when user is nil.
func getAs(t *testing.T, opts ui.Options, user *auth.User, path string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := chi.NewRouter()
	ui.Mount(opts)(r)
	ctx := t.Context()
	if user != nil {
		ctx = httpauth.WithPerson(ctx, *user)
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func get(t *testing.T, opts ui.Options, path string) *httptest.ResponseRecorder {
	t.Helper()
	r := chi.NewRouter()
	ui.Mount(opts)(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(asAdmin(t), http.MethodGet, path, nil))
	return rec
}

func current(context.Context) ([]migrations.SetStatus, error) {
	return []migrations.SetStatus{{Name: "core", Version: 3}, {Name: "billing", Version: 1}}, nil
}

// browser is a cookie-keeping client for a running interface. It does not
// follow redirects, so a test sees each answer.
type browser struct {
	t    *testing.T
	base string
	c    *http.Client
	// headers are sent with every request, in pairs of name and value.
	headers []string
}

// htmx returns the same browser asking as htmx does once a page is loaded:
// for what goes in the region with the id target.
func (b *browser) htmx(target string) *browser {
	as := *b
	as.headers = []string{"HX-Request", "true", "HX-Target", target}
	return &as
}

// newGateway returns a gateway for a test's environment: one that may reach
// the test's own machine, with a key made for the test.
func newGateway(t *testing.T, env *authtest.Env) *gateway.Service {
	t.Helper()
	return gatewaytest.New(t, env, gateway.Options{Guard: gatewaytest.Loopback})
}

// assemble returns the handler toolrackd serves: the API and the interface
// behind the sign-in middleware. A nil gateway is a server without one.
func assemble(t *testing.T, env *authtest.Env, gw *gateway.Service, pages ...ui.Page) http.Handler {
	t.Helper()
	lib := env.Core(gw, nil)
	guard := authtest.Guard(t, lib, httpauth.Options{})
	var exts []string
	for _, p := range pages {
		if !slices.Contains(exts, p.Extension) {
			exts = append(exts, p.Extension)
		}
	}
	mounts := []func(chi.Router){
		api.MountAccount(api.AccountOptions{Core: lib, Guard: guard}),
		ui.Mount(ui.Options{Core: lib, Guard: guard, Clock: env.Clock, Migrations: current, Extensions: exts, Pages: pages}),
	}
	if gw != nil {
		mounts = append(mounts, api.MountGateway(api.GatewayOptions{Core: lib}))
	}
	return server.New(server.Options{
		Middleware: []func(http.Handler) http.Handler{guard.Middleware},
		Mounts:     mounts,
	})
}

// site serves the interface the way toolrackd does, on a real listener,
// with a gateway of its own.
func site(t *testing.T, env *authtest.Env) string {
	t.Helper()
	return siteWith(t, env, newGateway(t, env))
}

// siteWith is site with the gateway the test made, or with none, and with
// the pages an extension adds.
func siteWith(t *testing.T, env *authtest.Env, gw *gateway.Service, pages ...ui.Page) string {
	t.Helper()
	srv := httptest.NewServer(assemble(t, env, gw, pages...))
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
	for i := 0; i+1 < len(b.headers); i += 2 {
		req.Header.Set(b.headers[i], b.headers[i+1])
	}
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

// inlineHandler matches an attribute that runs script, such as onclick,
// inside a tag. Text a page shows may say anything.
var inlineHandler = regexp.MustCompile(`(?i)<[^<>]*\son[a-z]+\s*=`)

// requireNothingInline fails when a page carries a style or a script of
// its own. The Content-Security-Policy allows only files toolrackd serves.
func requireNothingInline(t *testing.T, path, body string) {
	t.Helper()
	require.NotContains(t, body, "<style", path)
	require.NotContains(t, body, " style=", path)
	require.NotRegexp(t, inlineHandler, body, path)
	for _, part := range strings.Split(body, "<script")[1:] {
		require.True(t, strings.HasPrefix(part, ` src="/static/`), "%s has an inline script", path)
	}
}

// Where a person's pages are.

func connectionsURL(u auth.User) string { return "/@" + u.Username + "/connections" }

func connectionURL(u auth.User, c gateway.Connection) string {
	return connectionsURL(u) + "/" + c.Name
}

func userURL(u auth.User) string { return "/admin/users/" + strconv.FormatInt(u.ID, 10) }
