package ui_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/auth/oidctest"
	"github.com/jlrickert/toolrack/internal/httpauth"
	"github.com/jlrickert/toolrack/internal/server"
	"github.com/jlrickert/toolrack/internal/ui"
)

// oidcSite serves the interface with sign-in through issuer turned on.
// change adjusts the provider settings before the site starts.
func oidcSite(t *testing.T, env *authtest.Env, issuer *oidctest.Issuer, change func(*auth.OIDCOptions)) string {
	t.Helper()
	// The provider is told toolrack's address, so the address must be known
	// before the handler is built.
	srv := httptest.NewUnstartedServer(nil)
	base := "http://" + srv.Listener.Addr().String()
	opts := auth.OIDCOptions{Issuer: issuer.URL, ClientID: issuer.ClientID, BaseURL: base}
	if change != nil {
		change(&opts)
	}
	provider, err := auth.NewOIDC(env.Auth, opts)
	require.NoError(t, err)
	lib := env.Core(nil, provider)
	guard := authtest.Guard(t, lib, httpauth.Options{})
	srv.Config.Handler = server.New(server.Options{
		Middleware: []func(http.Handler) http.Handler{guard.Middleware},
		Mounts: []func(chi.Router){
			ui.Mount(ui.Options{Core: lib, Guard: guard, OIDCLabel: "Company sign-on", Clock: env.Clock, Migrations: current}),
		},
	})
	srv.Start()
	t.Cleanup(srv.Close)
	return base
}

// getURL requests an address on any host, without following redirects.
func (b *browser) getURL(address string) (answer, string) {
	b.t.Helper()
	req, err := http.NewRequestWithContext(b.t.Context(), http.MethodGet, address, nil)
	require.NoError(b.t, err)
	return b.do(req)
}

// toProvider starts a sign-in and returns the address the provider sends
// the browser back to, without going there.
func (b *browser) toProvider(next string) string {
	b.t.Helper()
	resp, _ := b.get("/auth/oidc/login?next=" + url.QueryEscape(next))
	require.Equal(b.t, http.StatusSeeOther, resp.code)
	resp, body := b.getURL(resp.header.Get("Location"))
	require.Equal(b.t, http.StatusFound, resp.code, body)
	return resp.header.Get("Location")
}

// viaProvider signs in through the provider and returns the last answer.
func (b *browser) viaProvider(next string) (answer, string) {
	b.t.Helper()
	return b.getURL(b.toProvider(next))
}

var ada = oidctest.Person{Subject: "sub-ada", Username: "ada", Name: "Ada Lovelace", Email: "ada@example.com"}

func TestOIDCSignInCreatesThenReusesAUser(t *testing.T) {
	env := authtest.New(t)
	env.User(t, "root", true)
	issuer := oidctest.New(t)
	base := oidcSite(t, env, issuer, nil)
	issuer.SignInAs(ada)
	b := newBrowser(t, base)

	// The sign-in page offers the provider and keeps where the person was going.
	resp, _ := b.get("/account")
	require.Equal(t, "/login?next=%2Faccount", resp.header.Get("Location"))
	_, body := b.get("/login?next=%2Faccount")
	require.Contains(t, body, `href="/auth/oidc/login?next=%2Faccount">Company sign-on</a>`)

	resp, _ = b.viaProvider("/account")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/account", resp.header.Get("Location"))

	user, err := env.Auth.UserByUsername(t.Context(), "ada")
	require.NoError(t, err)
	require.Equal(t, "Ada Lovelace", user.DisplayName)
	require.Equal(t, "ada@example.com", user.Email)
	require.False(t, user.HasPassword)
	require.False(t, user.Admin())
	require.False(t, user.MustChangePassword)
	require.NotZero(t, user.NamespaceID, "a provider's user has a personal namespace too")

	resp, body = b.get("/account")
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, "<td>oidc</td>")
	require.Contains(t, body, "Set a password", "a provider user may add a password")

	// Signing out of toolrack offers, and does not force, signing out at
	// the provider.
	resp, body = b.post("/logout", "csrf", b.csrf("/account"))
	require.Equal(t, http.StatusOK, resp.code)
	logout := issuer.URL + "/logout?client_id=" + issuer.ClientID + "&amp;post_logout_redirect_uri=" + url.QueryEscape(base+"/login")
	require.Contains(t, body, `href="`+logout+`"`)
	require.NotContains(t, body, `action="/logout"`, "the page shows nobody signed in")
	resp, _ = b.get("/account")
	require.Equal(t, http.StatusSeeOther, resp.code)

	// The same person again is the same user, with what the provider says now.
	renamed := ada
	renamed.Username, renamed.Name = "countess", "Ada King"
	issuer.SignInAs(renamed)
	resp, _ = b.viaProvider("/")
	require.Equal(t, "/", resp.header.Get("Location"))
	users, err := env.Auth.Users(t.Context())
	require.NoError(t, err)
	require.Len(t, users, 2)
	again, err := env.Auth.UserByID(t.Context(), user.ID)
	require.NoError(t, err)
	require.Equal(t, "ada", again.Username, "a username is kept once given")
	require.Equal(t, "Ada King", again.DisplayName)
}

func TestOIDCNeverTakesOverAnExistingAccount(t *testing.T) {
	env := authtest.New(t)
	local := env.User(t, "ada", true)
	issuer := oidctest.New(t)
	base := oidcSite(t, env, issuer, nil)

	// Same username and same email as a local administrator: still a
	// separate, ordinary user.
	issuer.SignInAs(ada)
	b := newBrowser(t, base)
	resp, _ := b.viaProvider("/")
	require.Equal(t, http.StatusSeeOther, resp.code)
	other, err := env.Auth.UserByUsername(t.Context(), "ada-2")
	require.NoError(t, err)
	require.NotEqual(t, local.ID, other.ID)
	require.False(t, other.Admin())
	resp, _ = b.get("/admin")
	require.Equal(t, http.StatusForbidden, resp.code)

	_, err = env.Pool.Exec(t.Context(), `INSERT INTO toolrack.namespaces (name, kind) VALUES ('team', 'shared')`)
	require.NoError(t, err)

	// Usernames the provider allows and toolrack does not are made to fit.
	// In order: each case depends on the names the ones before it took.
	for i, c := range []struct{ given, want string }{
		{"Grace Hopper@Example.COM", "grace-hopper-example.com"},
		{"", "user"},
		{"_", "user-2"},
		{"ada", "ada-3"},
		// A name a namespace that is nobody's own holds is taken as well.
		{"team", "team-2"},
	} {
		subject := "sub-" + strconv.Itoa(i)
		issuer.SignInAs(oidctest.Person{Subject: subject, Username: c.given})
		resp, _ := newBrowser(t, base).viaProvider("/")
		require.Equal(t, http.StatusSeeOther, resp.code, c.given)
		_, err := env.Auth.UserByUsername(t.Context(), c.want)
		require.NoError(t, err, "%q should become %q", c.given, c.want)
	}
}

func TestOIDCRefusesABrokenRoundTrip(t *testing.T) {
	env := authtest.New(t)
	env.User(t, "root", true)
	issuer := oidctest.New(t)
	base := oidcSite(t, env, issuer, nil)
	issuer.SignInAs(ada)

	refused := func(resp answer, body string, why string) {
		t.Helper()
		require.Equal(t, http.StatusUnauthorized, resp.code, why)
		require.Contains(t, body, string(auth.ErrOIDCFailed), why)
		require.Empty(t, resp.header.Get("Location"), why)
	}

	// A callback address works once.
	b := newBrowser(t, base)
	back := b.toProvider("/")
	resp, _ := b.getURL(back)
	require.Equal(t, http.StatusSeeOther, resp.code)
	resp, body := newBrowserWithCookiesOf(t, b, base).getURL(back)
	refused(resp, body, "replayed")

	// Another browser cannot finish a sign-in it did not start, which is
	// what tricking someone into opening the address would be.
	back = newBrowser(t, base).toProvider("/")
	resp, body = newBrowser(t, base).getURL(back)
	refused(resp, body, "another browser")

	// Made-up or missing parts.
	for _, query := range []string{"", "?state=x&code=y", "?code=y", "?error=access_denied&error_description=<b>no</b>"} {
		b := newBrowser(t, base)
		b.toProvider("/")
		resp, body := b.get("/auth/oidc/callback" + query)
		refused(resp, body, query)
		require.NotContains(t, body, "<b>no</b>")
	}

	// ID tokens that must not be believed.
	for why, change := range map[string]func(map[string]any){
		"wrong nonce":    func(c map[string]any) { c["nonce"] = "another" },
		"no nonce":       func(c map[string]any) { delete(c, "nonce") },
		"wrong audience": func(c map[string]any) { c["aud"] = "another-client" },
		"wrong issuer":   func(c map[string]any) { c["iss"] = "https://id.example.com/realms/other" },
		"expired":        func(c map[string]any) { c["exp"] = 1 },
		"no subject":     func(c map[string]any) { delete(c, "sub") },
	} {
		issuer.Tamper(change)
		resp, body := newBrowser(t, base).viaProvider("/")
		refused(resp, body, why)
	}
	issuer.Tamper(nil)

	users, err := env.Auth.Users(t.Context())
	require.NoError(t, err)
	require.Len(t, users, 2, "only the one good sign-in made a user")
}

// newBrowserWithCookiesOf returns a second browser holding the first one's
// cookies, as a copied cookie jar would.
func newBrowserWithCookiesOf(t *testing.T, from *browser, base string) *browser {
	t.Helper()
	u, err := url.Parse(base + "/auth/oidc/callback")
	require.NoError(t, err)
	b := newBrowser(t, base)
	b.c.Jar.SetCookies(u, from.c.Jar.Cookies(u))
	return b
}

func TestOIDCRoles(t *testing.T) {
	env := authtest.New(t)
	issuer := oidctest.New(t)
	base := oidcSite(t, env, issuer, func(o *auth.OIDCOptions) {
		o.RolesClaim = "realm_access.roles"
		o.AdminRole = "toolrack-admin"
		o.RequiredRole = "toolrack"
	})
	signIn := func(p oidctest.Person) (answer, string) {
		t.Helper()
		issuer.SignInAs(p)
		return newBrowser(t, base).viaProvider("/")
	}
	admin := func(username string) bool {
		t.Helper()
		u, err := env.Auth.UserByUsername(t.Context(), username)
		require.NoError(t, err)
		return u.Admin()
	}

	// Without the required role nobody gets in, and no user is made.
	outsider := oidctest.Person{Subject: "sub-eve", Username: "eve", Roles: []string{"toolrack-admin"}}
	resp, body := signIn(outsider)
	require.Equal(t, http.StatusUnauthorized, resp.code)
	require.Contains(t, body, string(auth.ErrOIDCNotAllowed))
	_, err := env.Auth.UserByUsername(t.Context(), "eve")
	require.ErrorIs(t, err, auth.ErrNotFound)

	// The administrator role is given at sign-in...
	boss := ada
	boss.Roles = []string{"toolrack", "toolrack-admin"}
	resp, _ = signIn(boss)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.True(t, admin("ada"))

	// ...and is not taken from the only administrator there is.
	boss.Roles = []string{"toolrack"}
	resp, _ = signIn(boss)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.True(t, admin("ada"), "the instance keeps an administrator")

	// With another administrator present, the provider's word stands.
	env.User(t, "root", true)
	resp, _ = signIn(boss)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.False(t, admin("ada"))

	// A grant made inside toolrack is not the provider's to remove.
	u, err := env.Auth.UserByUsername(t.Context(), "ada")
	require.NoError(t, err)
	require.NoError(t, env.Auth.SetAdmin(t.Context(), u.ID, true))
	resp, _ = signIn(boss)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.True(t, admin("ada"))

	// A disabled user stays out, whatever the provider says.
	require.NoError(t, env.Auth.SetDisabled(t.Context(), u.ID, true))
	resp, body = signIn(boss)
	require.Equal(t, http.StatusUnauthorized, resp.code)
	require.Contains(t, body, string(auth.ErrOIDCNotAllowed))
}

// A session opened through the provider lasts a day, used or not, so what
// the provider says about a person is read again daily. A password session
// is not cut short by it.
func TestOIDCSessionsEndAfterADay(t *testing.T) {
	env := authtest.New(t)
	env.User(t, "root", true)
	issuer := oidctest.New(t)
	base := oidcSite(t, env, issuer, nil)

	issuer.SignInAs(ada)
	viaProvider := newBrowser(t, base)
	resp, _ := viaProvider.viaProvider("/")
	require.Equal(t, http.StatusSeeOther, resp.code)
	withPassword := newBrowser(t, base)
	withPassword.signIn("root", authtest.Password)

	for range 3 {
		env.Clock.Advance(7 * time.Hour)
		resp, _ = viaProvider.get("/account")
		require.Equal(t, http.StatusOK, resp.code)
	}
	env.Clock.Advance(4 * time.Hour)
	resp, _ = viaProvider.get("/account")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Contains(t, resp.header.Get("Location"), "/login")
	resp, _ = withPassword.get("/account")
	require.Equal(t, http.StatusOK, resp.code)

	// Signing in again is the provider's round trip, and reads the roles
	// again.
	resp, _ = viaProvider.viaProvider("/")
	require.Equal(t, http.StatusSeeOther, resp.code)
	resp, _ = viaProvider.get("/account")
	require.Equal(t, http.StatusOK, resp.code)
}

func TestPasswordsWorkWhileTheProviderIsDown(t *testing.T) {
	env := authtest.New(t)
	env.User(t, "root", true)
	issuer := oidctest.New(t)
	issuer.Stop()
	// Starting does not need the provider.
	base := oidcSite(t, env, issuer, nil)
	b := newBrowser(t, base)

	resp, body := b.get("/auth/oidc/login")
	require.Equal(t, http.StatusServiceUnavailable, resp.code)
	require.Contains(t, body, string(auth.ErrOIDCUnavailable))
	require.Contains(t, body, `action="/login"`, "the password form is right there")
	require.False(t, strings.Contains(body, issuer.URL), "the provider's address is not shown")

	b.signIn("root", authtest.Password)
	resp, _ = b.get("/admin")
	require.Equal(t, http.StatusOK, resp.code)
	require.Zero(t, issuer.Authorizations())
}
