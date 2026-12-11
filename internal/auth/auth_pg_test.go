package auth_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/httpauth"
)

func TestCreateUserRules(t *testing.T) {
	e := authtest.New(t)
	ctx := t.Context()

	u, err := e.Auth.CreateUser(ctx, auth.NewUser{Username: "  Ada ", Password: authtest.Password})
	require.NoError(t, err)
	require.Equal(t, "ada", u.Username, "usernames are stored lower-case")
	require.True(t, u.HasPassword)
	require.False(t, u.Admin())

	// The account comes with a personal namespace that carries its name.
	var kind, name string
	require.NotZero(t, u.NamespaceID)
	require.NoError(t, e.Pool.QueryRow(ctx, `SELECT kind, name FROM toolrack.namespaces WHERE id = $1 AND user_id = $2`, u.NamespaceID, u.ID).Scan(&kind, &name))
	require.Equal(t, "personal", kind)
	require.Equal(t, "ada", name)
	read, err := e.Auth.UserByID(ctx, u.ID)
	require.NoError(t, err)
	require.Equal(t, u.NamespaceID, read.NamespaceID)

	// Names are one pool: a name a namespace that is nobody's own holds is taken, and the
	// refused account leaves nothing behind.
	_, err = e.Pool.Exec(ctx, `INSERT INTO toolrack.namespaces (name, kind) VALUES ('team', 'shared')`)
	require.NoError(t, err)
	_, err = e.Auth.CreateUser(ctx, auth.NewUser{Username: "team", Password: authtest.Password})
	require.ErrorIs(t, err, auth.ErrUsernameTaken)
	_, err = e.Auth.UserByUsername(ctx, "team")
	require.ErrorIs(t, err, auth.ErrNotFound)

	_, err = e.Auth.CreateUser(ctx, auth.NewUser{Username: "ADA", Password: authtest.Password})
	require.ErrorIs(t, err, auth.ErrUsernameTaken)
	_, err = e.Auth.CreateUser(ctx, auth.NewUser{Username: "has space", Password: authtest.Password})
	require.ErrorIs(t, err, auth.ErrInvalidUsername)

	var weak *auth.PasswordError
	_, err = e.Auth.CreateUser(ctx, auth.NewUser{Username: "bob", Password: "short"})
	require.ErrorAs(t, err, &weak)
	_, err = e.Auth.CreateUser(ctx, auth.NewUser{Username: "averylongusername", Password: "AVeryLongUsername"})
	require.ErrorAs(t, err, &weak, "the username is not a password")

	// The password is never stored as it was given.
	var stored string
	require.NoError(t, e.Pool.QueryRow(ctx, `SELECT password_hash FROM toolrack.users WHERE username = 'ada'`).Scan(&stored))
	require.True(t, strings.HasPrefix(stored, "$argon2id$"))
	require.NotContains(t, stored, authtest.Password)
}

func TestBootstrapOnlyOnAnEmptyInstall(t *testing.T) {
	e := authtest.New(t)
	ctx := t.Context()

	_, err := e.Auth.Bootstrap(ctx, "root", "")
	require.Error(t, err, "an administrator without a password is refused")
	has, err := e.Auth.HasUsers(ctx)
	require.NoError(t, err)
	require.False(t, has)

	created, err := e.Auth.Bootstrap(ctx, "root", authtest.Password)
	require.NoError(t, err)
	require.True(t, created)
	root, err := e.Auth.UserByUsername(ctx, "root")
	require.NoError(t, err)
	require.True(t, root.Admin())
	require.True(t, root.MustChangePassword)

	// Once anyone exists, the variables do nothing.
	created, err = e.Auth.Bootstrap(ctx, "second", authtest.Password)
	require.NoError(t, err)
	require.False(t, created)
	_, err = e.Auth.UserByUsername(ctx, "second")
	require.ErrorIs(t, err, auth.ErrNotFound)
}

func TestLoginFailuresLookTheSame(t *testing.T) {
	e := authtest.New(t)
	ctx := t.Context()
	e.User(t, "ada", false)
	disabled := e.User(t, "gone", false)
	require.NoError(t, e.Auth.SetDisabled(ctx, disabled.ID, true))
	_, err := e.Auth.CreateUser(ctx, auth.NewUser{Username: "sso-only"})
	require.NoError(t, err)

	for _, c := range []struct{ user, pass string }{
		{"ada", "wrong password here"},
		{"nobody", authtest.Password},
		{"gone", authtest.Password},
		{"sso-only", ""},
		{"sso-only", authtest.Password},
	} {
		_, err := e.Auth.Login(ctx, c.user, c.pass, "192.0.2.1")
		require.ErrorIs(t, err, auth.ErrInvalidCredentials, c.user)
	}

	cookie, err := e.Auth.Login(ctx, "ADA", authtest.Password, "192.0.2.1")
	require.NoError(t, err)
	require.Len(t, cookie, 64)

	// Only the cookie's hash is stored.
	var n int
	require.NoError(t, e.Pool.QueryRow(ctx, `SELECT count(*) FROM toolrack.sessions WHERE id_hash = $1`, cookie).Scan(&n))
	require.Zero(t, n)
}

func TestLoginIsThrottled(t *testing.T) {
	e := authtest.New(t)
	ctx := t.Context()
	e.User(t, "ada", false)

	for range 5 {
		_, err := e.Auth.Login(ctx, "ada", "wrong password here", "192.0.2.1")
		require.ErrorIs(t, err, auth.ErrInvalidCredentials)
	}
	// Now even the right password is refused from that address.
	_, err := e.Auth.Login(ctx, "ada", authtest.Password, "192.0.2.1")
	require.ErrorIs(t, err, auth.ErrThrottled)
	// Another address is unaffected, so one attacker cannot lock a user out everywhere.
	_, err = e.Auth.Login(ctx, "ada", authtest.Password, "192.0.2.2")
	require.NoError(t, err)

	e.Clock.Advance(11 * time.Minute)
	_, err = e.Auth.Login(ctx, "ada", authtest.Password, "192.0.2.1")
	require.NoError(t, err)
}

func TestLastAdministratorIsProtected(t *testing.T) {
	e := authtest.New(t)
	ctx := t.Context()
	root := e.User(t, "root", true)
	ada := e.User(t, "ada", false)

	require.ErrorIs(t, e.Auth.SetAdmin(ctx, root.ID, false), auth.ErrLastAdmin)
	require.ErrorIs(t, e.Auth.SetDisabled(ctx, root.ID, true), auth.ErrLastAdmin)
	require.ErrorIs(t, e.Auth.SetAdmin(ctx, 999999, false), auth.ErrNotFound)

	require.NoError(t, e.Auth.SetAdmin(ctx, ada.ID, true))
	require.NoError(t, e.Auth.SetAdmin(ctx, root.ID, false))
	// Now ada is the last one. A disabled administrator does not count.
	require.NoError(t, e.Auth.SetAdmin(ctx, root.ID, true))
	require.NoError(t, e.Auth.SetDisabled(ctx, root.ID, true))
	require.ErrorIs(t, e.Auth.SetDisabled(ctx, ada.ID, true), auth.ErrLastAdmin)
	require.ErrorIs(t, e.Auth.SetAdmin(ctx, ada.ID, false), auth.ErrLastAdmin)
}

func TestChangePassword(t *testing.T) {
	e := authtest.New(t)
	ctx := t.Context()
	ada := e.User(t, "ada", false)
	const next = "a brand new passphrase"

	var bad *auth.PasswordError
	require.ErrorAs(t, e.Auth.ChangePassword(ctx, ada.ID, "not the current one", next, nil), &bad)
	require.ErrorAs(t, e.Auth.ChangePassword(ctx, ada.ID, authtest.Password, authtest.Password, nil), &bad)
	require.ErrorAs(t, e.Auth.ChangePassword(ctx, ada.ID, authtest.Password, "short", nil), &bad)

	require.NoError(t, e.Auth.ChangePassword(ctx, ada.ID, authtest.Password, next, nil))
	_, err := e.Auth.Login(ctx, "ada", authtest.Password, "192.0.2.1")
	require.ErrorIs(t, err, auth.ErrInvalidCredentials)
	_, err = e.Auth.Login(ctx, "ada", next, "192.0.2.1")
	require.NoError(t, err)
}

// app is a tiny site behind the auth middleware.
func app(t *testing.T, e *authtest.Env) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	// Each route exists twice: as a page, and under /api, the one place an
	// access token is accepted.
	for _, prefix := range []string{"", "/api"} {
		mux.HandleFunc(prefix+"/open", func(w http.ResponseWriter, r *http.Request) {
			if u, ok := personFrom(r); ok {
				_, _ = w.Write([]byte("hello " + u.Username))
				return
			}
			_, _ = w.Write([]byte("hello stranger"))
		})
		mux.Handle(prefix+"/members", httpauth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("members"))
		})))
		mux.Handle(prefix+"/admin", httpauth.RequireAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("admin " + r.Method)) //nolint:gosec // a test handler
		})))
		mux.Handle(prefix+"/session-only", httpauth.RequireSession(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("in person"))
		})))
	}
	mux.HandleFunc(httpauth.PasswordPath, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("change it")) })
	return e.Door(t)(mux)
}

// personFrom returns who a request to the tiny site is from.
func personFrom(r *http.Request) (core.Person, bool) {
	a, ok := httpauth.ActorFrom(r.Context())
	return a.Person, ok
}

type browser struct {
	t       *testing.T
	handler http.Handler
	cookie  string
}

func (b *browser) do(method, path string, form url.Values, header http.Header) *httptest.ResponseRecorder {
	b.t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequestWithContext(b.t.Context(), method, path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if b.cookie != "" {
		req.AddCookie(&http.Cookie{Name: "toolrack_session", Value: b.cookie}) //nolint:gosec // a request cookie has no attributes
	}
	rec := httptest.NewRecorder()
	b.handler.ServeHTTP(rec, req)
	return rec
}

func (b *browser) get(path string) *httptest.ResponseRecorder {
	return b.do(http.MethodGet, path, nil, nil)
}

func signIn(t *testing.T, e *authtest.Env, username string) *browser {
	t.Helper()
	cookie, err := e.Auth.Login(t.Context(), username, authtest.Password, "192.0.2.1")
	require.NoError(t, err)
	return &browser{t: t, handler: app(t, e), cookie: cookie}
}

func TestMiddlewareGates(t *testing.T) {
	e := authtest.New(t)
	e.User(t, "root", true)
	e.User(t, "ada", false)

	anon := &browser{t: t, handler: app(t, e)}
	require.Equal(t, "hello stranger", anon.get("/open").Body.String())
	rec := anon.get("/members?tab=2")
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "/login?next=%2Fmembers%3Ftab%3D2", rec.Header().Get("Location"))
	require.Equal(t, http.StatusSeeOther, anon.get("/admin").Code)

	// An htmx request cannot follow a redirect into a whole page.
	rec = anon.do(http.MethodGet, "/admin", nil, http.Header{"Hx-Request": {"true"}})
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Equal(t, "/login", rec.Header().Get("HX-Redirect"))

	ada := signIn(t, e, "ada")
	require.Equal(t, "hello ada", ada.get("/open").Body.String())
	require.Equal(t, "members", ada.get("/members").Body.String())
	require.Equal(t, http.StatusForbidden, ada.get("/admin").Code, "signed in, but not an administrator")

	root := signIn(t, e, "root")
	require.Equal(t, "admin GET", root.get("/admin").Body.String())

	// A made-up cookie is dropped, not trusted.
	fake := &browser{t: t, handler: app(t, e), cookie: strings.Repeat("a", 64)}
	rec = fake.get("/open")
	require.Equal(t, "hello stranger", rec.Body.String())
	require.Contains(t, rec.Header().Get("Set-Cookie"), "Max-Age=0")
}

func TestStateChangesNeedTheCSRFToken(t *testing.T) {
	e := authtest.New(t)
	e.User(t, "root", true)
	root := signIn(t, e, "root")

	var token string
	require.NoError(t, e.Pool.QueryRow(t.Context(), `SELECT csrf_token FROM toolrack.sessions`).Scan(&token))

	require.Equal(t, http.StatusForbidden, root.do(http.MethodPost, "/admin", url.Values{}, nil).Code)
	require.Equal(t, http.StatusForbidden, root.do(http.MethodPost, "/admin", url.Values{"csrf": {"wrong"}}, nil).Code)
	require.Equal(t, "admin POST", root.do(http.MethodPost, "/admin", url.Values{"csrf": {token}}, nil).Body.String())
	require.Equal(t, "admin POST", root.do(http.MethodPost, "/admin", nil, http.Header{"X-Csrf-Token": {token}}).Body.String())
}

func TestForcedPasswordChangeBlocksEverythingElse(t *testing.T) {
	e := authtest.New(t)
	_, err := e.Auth.Bootstrap(t.Context(), "root", authtest.Password)
	require.NoError(t, err)
	root := signIn(t, e, "root")

	rec := root.get("/admin")
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, httpauth.PasswordPath, rec.Header().Get("Location"))
	require.Equal(t, "change it", root.get(httpauth.PasswordPath).Body.String())

	u, err := e.Auth.UserByUsername(t.Context(), "root")
	require.NoError(t, err)
	require.NoError(t, e.Auth.ChangePassword(t.Context(), u.ID, authtest.Password, "a brand new passphrase", nil))
	// Changing the password without naming a session to keep ends them all.
	require.Equal(t, http.StatusSeeOther, root.get("/admin").Code)
	require.Contains(t, root.get("/admin").Header().Get("Location"), "/login")
}

func TestSessionsExpireSlideAndEnd(t *testing.T) {
	e := authtest.New(t)
	ada := e.User(t, "ada", false)
	b := signIn(t, e, "ada")

	// Use keeps a session alive past its original lifetime.
	e.Clock.Advance(10 * 24 * time.Hour)
	require.Equal(t, "hello ada", b.get("/open").Body.String())
	e.Clock.Advance(10 * 24 * time.Hour)
	require.Equal(t, "hello ada", b.get("/open").Body.String())
	// Fifteen idle days end it.
	e.Clock.Advance(15 * 24 * time.Hour)
	require.Equal(t, "hello stranger", b.get("/open").Body.String())

	// Use does not keep a session alive for ever: thirty days after it was
	// opened it ends, though it was used two days before.
	b = signIn(t, e, "ada")
	for range 3 {
		e.Clock.Advance(9 * 24 * time.Hour)
		require.Equal(t, "hello ada", b.get("/open").Body.String())
	}
	e.Clock.Advance(2 * 24 * time.Hour)
	require.Equal(t, "hello ada", b.get("/open").Body.String())
	e.Clock.Advance(2 * 24 * time.Hour)
	require.Equal(t, "hello stranger", b.get("/open").Body.String())

	// Disabling a user signs them out at once.
	b = signIn(t, e, "ada")
	require.Equal(t, "hello ada", b.get("/open").Body.String())
	other := e.User(t, "root", true)
	_ = other
	require.NoError(t, e.Auth.SetDisabled(t.Context(), ada.ID, true))
	require.Equal(t, "hello stranger", b.get("/open").Body.String())
}

func TestSafeNext(t *testing.T) {
	for _, ok := range []string{"/admin", "/admin/users?x=1", "/a/b"} {
		require.Equal(t, ok, auth.SafeNext(ok))
	}
	for _, bad := range []string{"", "admin", "//evil.example.com", "https://evil.example.com", "/\\evil.example.com", "/login", "/login?next=/x", "/a\r\nb"} {
		require.Equal(t, "/", auth.SafeNext(bad), bad)
	}
}
