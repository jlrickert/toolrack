package daemon_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/testutil"
	"github.com/jlrickert/toolrack/pkg/daemon"
)

// run executes toolrackd with args against the database at url.
func run(t *testing.T, ctx context.Context, url string, exts []daemon.Extension, args ...string) (string, error) {
	t.Helper()
	root, out, rt := newRoot(t, exts...)
	require.NoError(t, rt.Set("TOOLRACK_DATABASE_URL", url))
	// Used by serve only, and only while the database has no user.
	require.NoError(t, rt.Set("TOOLRACK_BOOTSTRAP_ADMIN_USER", "root"))
	require.NoError(t, rt.Set("TOOLRACK_BOOTSTRAP_ADMIN_PASSWORD", "first password here"))
	root.SetArgs(args)
	err := root.ExecuteContext(ctx)
	return out.String(), err
}

func TestMigrateUpAndStatus(t *testing.T) {
	url := testutil.NewDB(t)
	exts := []daemon.Extension{newFakeExt()}

	out, err := run(t, t.Context(), url, exts, "migrate", "status")
	require.NoError(t, err)
	require.Equal(t, "core: version 0, 28 pending\nfake: version 0, 1 pending\n", out)

	out, err = run(t, t.Context(), url, exts, "migrate", "up")
	require.NoError(t, err)
	require.Equal(t, "core: version 28, 0 pending\nfake: version 1, 0 pending\n", out)

	// Applying again changes nothing.
	out, err = run(t, t.Context(), url, exts, "migrate", "up")
	require.NoError(t, err)
	require.Equal(t, "core: version 28, 0 pending\nfake: version 1, 0 pending\n", out)
}

func TestMigrateUsesTheMigrateURLWhenSet(t *testing.T) {
	url := testutil.NewDB(t)
	root, out, rt := newRoot(t)
	// The runtime URL points nowhere; only the migrate URL can succeed.
	require.NoError(t, rt.Set("TOOLRACK_DATABASE_URL", "postgres://nobody@127.0.0.1:1/none?connect_timeout=1"))
	require.NoError(t, rt.Set("TOOLRACK_MIGRATE_DATABASE_URL", url))
	root.SetArgs([]string{"migrate", "up"})
	require.NoError(t, root.ExecuteContext(t.Context()))
	require.Equal(t, "core: version 28, 0 pending\n", out.String())
}

// migrate and the user commands read the database settings and nothing else,
// so a mistake in a setting only serve uses cannot stop them.
func TestDatabaseCommandsIgnoreOtherSettings(t *testing.T) {
	url := testutil.NewDB(t)
	for _, args := range [][]string{{"migrate", "up"}, {"user", "list"}} {
		root, _, rt := newRoot(t)
		require.NoError(t, rt.Set("TOOLRACK_DATABASE_URL", url))
		require.NoError(t, rt.Set("TOOLRACK_BASE_URL", "not an address"))
		require.NoError(t, rt.Set("TOOLRACK_TRUSTED_PROXIES", "nonsense"))
		root.SetArgs(args)
		require.NoError(t, root.ExecuteContext(t.Context()), args)
	}

	root, _, rt := newRoot(t)
	require.NoError(t, rt.Set("TOOLRACK_DATABASE_URL", url))
	require.NoError(t, rt.Set("TOOLRACK_BASE_URL", "not an address"))
	root.SetArgs([]string{"serve", "--addr", "127.0.0.1:0"})
	require.ErrorContains(t, root.ExecuteContext(t.Context()), "TOOLRACK_BASE_URL")
}

func TestServeRefusesAnOutOfDateSchema(t *testing.T) {
	url := testutil.NewDB(t)

	_, err := run(t, t.Context(), url, nil, "serve", "--addr", "127.0.0.1:0")
	require.ErrorContains(t, err, "toolrackd migrate up")
	require.ErrorContains(t, err, "core")
	require.NotContains(t, err.Error(), "toolrack:toolrack", "the error must not carry the URL")

	// Core migrated, extension not: still refused, and the extension is named.
	_, err = run(t, t.Context(), url, nil, "migrate", "up")
	require.NoError(t, err)
	ext := newFakeExt()
	_, err = run(t, t.Context(), url, []daemon.Extension{ext}, "serve", "--addr", "127.0.0.1:0")
	require.ErrorContains(t, err, "pending: fake")
	require.Nil(t, ext.env, "Init must not run against an out-of-date schema")
}

func TestServeFailsWhenTheDatabaseIsUnreachable(t *testing.T) {
	testutil.RequirePG(t) // Not needed, but keeps the slow dial out of the plain run.
	_, err := run(t, t.Context(), "postgres://nobody:hunter2@127.0.0.1:1/none?connect_timeout=1", nil, "serve", "--addr", "127.0.0.1:0")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "hunter2")
}

var csrfField = regexp.MustCompile(`name="csrf" value="([0-9a-f]+)"`)

func TestServeInitsExtensionsMountsRoutesAndDrains(t *testing.T) {
	dbURL := testutil.NewDB(t)
	ext := newFakeExt()
	exts := []daemon.Extension{ext}
	_, err := run(t, t.Context(), dbURL, exts, "migrate", "up")
	require.NoError(t, err)

	// Reserve a free loopback port, then release it for serve to bind.
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := run(t, ctx, dbURL, exts, "serve", "--addr", addr)
		done <- err
	}()

	// One browser for the whole test: it keeps the session cookie and does
	// not follow redirects.
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	// do returns the status and where the answer points.
	do := func(method, path string, form url.Values) (int, string) {
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		req, err := http.NewRequestWithContext(context.Background(), method, "http://"+addr+path, body)
		require.NoError(t, err)
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode, resp.Header.Get("Location")
	}
	get := func(path string) (int, string) {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+addr+path, nil)
		require.NoError(t, err)
		resp, err := client.Do(req)
		if err != nil {
			return 0, ""
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	require.Eventually(t, func() bool {
		code, _ := get("/healthz")
		return code == http.StatusOK
	}, 10*time.Second, 20*time.Millisecond)

	code, body := get("/readyz")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "ready\n", body)

	require.NotNil(t, ext.env)
	require.NotNil(t, ext.env.Logger)
	code, body = get("/fake")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "fake route: 0 things", body)

	// Nobody is signed in: the home page offers sign-in, and the admin
	// pages, the extension's included, send the browser there.
	code, body = get("/")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, `href="/login"`)
	for _, path := range []string{"/admin", "/admin/ext/fake/things", "/fake/mine", "/account/ext/fake/export", "/@root/ext/fake"} {
		code, to := do(http.MethodGet, path, nil)
		require.Equal(t, http.StatusSeeOther, code, path)
		require.Contains(t, to, "/login?next=", path)
	}

	// The first administrator comes from the environment and must choose a
	// password before anything else.
	code, _ = do(http.MethodPost, "/login", url.Values{"username": {"root"}, "password": {"first password here"}})
	require.Equal(t, http.StatusSeeOther, code)
	_, to := do(http.MethodGet, "/admin", nil)
	require.Equal(t, "/account/password", to)
	_, body = get("/account/password")
	token := csrfField.FindStringSubmatch(body)
	require.NotNil(t, token)
	_, to = do(http.MethodPost, "/account/password", url.Values{
		"csrf": {token[1]}, "current": {"first password here"}, "new": {"second password here"}, "confirm": {"second password here"},
	})
	require.Equal(t, "/account?notice=password", to)

	// Signed in as an administrator: the status page and the extension's page.
	code, body = get("/admin")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, "<dd><code>test</code></dd>")
	require.Contains(t, body, `<a href="/admin/ext/fake/things">Fake things</a>`)
	require.Contains(t, body, `<span class="state ok">current</span>`)

	code, body = get("/admin/ext/fake/things")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, "<p>fake page body</p>")
	require.Contains(t, body, `aria-current="page">Fake things</a>`)

	// The extension's pages for the people who use toolrack: one on the
	// account, one on every namespace, which is told which namespace.
	code, body = get("/account")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, `<a href="/account/ext/fake/export">Fake export</a> <span class="planned">planned</span>`)
	code, body = get("/account/ext/fake/export")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, "<p>fake account body</p>")
	require.Contains(t, body, "Planned. This page is not built yet.")
	code, body = get("/@root/ext/fake")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, "<p>fake usage of root personal=true found=true id=true</p>")
	require.Contains(t, body, `<a href="/@root/ext/fake" aria-current="page">Fake usage</a>`)
	code, _ = get("/@nobody/ext/fake")
	require.Equal(t, http.StatusNotFound, code)
	_, found := daemon.NamespaceFrom(context.Background())
	require.False(t, found)

	// An access token is refused outside /api/ before it reaches a route,
	// an extension's included.
	for _, path := range []string{"/fake", "/fake/mine", "/admin/ext/fake/things", "/account/ext/fake/export", "/@root/ext/fake"} {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+addr+path, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer trk_0000")
		resp, err := client.Do(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, http.StatusForbidden, resp.StatusCode, path)
	}

	// An extension's own route can ask who is signed in.
	code, body = get("/fake/mine")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "root admin=true by-credential=false", body, "a browser session is not a credential a program holds")

	require.Error(t, ext.env.Admin.AddPage(daemon.AdminPage{Path: "late", Title: "Late", Body: nil}),
		"pages cannot be added once serve is running")
	require.Error(t, ext.env.Pages.AddToAccount(daemon.Page{Path: "late", Title: "Late", Body: nil}))

	// The server describes itself to the CLI, extension capabilities
	// included, without sign-in.
	anon := &http.Client{}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+addr+"/api/v1/server", nil)
	require.NoError(t, err)
	described, err := anon.Do(req)
	require.NoError(t, err)
	info, err := io.ReadAll(described.Body)
	require.NoError(t, described.Body.Close())
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, described.StatusCode)
	require.JSONEq(t, `{"name":"toolrack","version":"test","extensions":["fake"],"capabilities":["accounts","connectors","device-login","drafts","fake.things","gateway","groups","members","namespaces","policies","projects","published-connections","racks","raises","relay","shared-namespaces","tokens"],"retired":["fake.old-things"]}`, string(info))
	code, body = get("/admin")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, "<li>fake.things</li>")
	require.ErrorContains(t, ext.env.Capabilities.Add("late"), "Init")

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not shut down after its context was cancelled")
	}
}
