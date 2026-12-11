package daemon_test

import (
	"context"
	"html/template"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
	"github.com/jlrickert/toolrack/internal/testutil"
	"github.com/jlrickert/toolrack/pkg/daemon"
)

// decidingExt is an extension that says who may use a connector.
type decidingExt struct {
	env   *daemon.Env
	use   atomic.Bool
	asked atomic.Int64
}

func (*decidingExt) Name() string                               { return "deciding" }
func (*decidingExt) Migrations() fs.FS                          { return nil }
func (*decidingExt) Routes(chi.Router)                          {}
func (*decidingExt) Commands(*toolkit.Runtime) []*cobra.Command { return nil }

func (e *decidingExt) Init(_ context.Context, env daemon.Env) error {
	e.env = &env
	if err := env.Admin.AddPage(daemon.AdminPage{Title: "Deciding", Body: func(r *http.Request) (template.HTML, error) {
		return template.HTML(`<p id="form-token">` + template.HTMLEscapeString(daemon.FormToken(r.Context())) + `</p>`), nil //nolint:gosec // escaped
	}}); err != nil {
		return err
	}
	return env.Connectors.Decide(func(_ context.Context, userID int64, connector string) (daemon.ConnectorAccess, error) {
		e.asked.Store(userID)
		return daemon.ConnectorAccess{Use: e.use.Load() && connector == "my-service", Features: []string{"send"}}, nil
	})
}

// Rule: a connector service is named in the configuration, and an
// extension says who may use it. Its answer is asked for every request, so
// a change takes effect at once.
func TestAnExtensionSaysWhoMayUseAConnector(t *testing.T) {
	dbURL := testutil.NewDB(t)
	service := mcptest.NewConnector(t)
	ext := &decidingExt{}
	exts := []daemon.Extension{ext}
	_, err := run(t, t.Context(), dbURL, exts, "migrate", "up")
	require.NoError(t, err)

	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	root, _, rt := newRoot(t, exts...)
	require.NoError(t, rt.Set("TOOLRACK_DATABASE_URL", dbURL))
	require.NoError(t, rt.Set("TOOLRACK_BOOTSTRAP_ADMIN_USER", "root"))
	require.NoError(t, rt.Set("TOOLRACK_BOOTSTRAP_ADMIN_PASSWORD", "first password here"))
	require.NoError(t, rt.Set("TOOLRACK_CONNECTOR_MY_SERVICE_URL", service.URL))
	require.NoError(t, rt.Set("TOOLRACK_CONNECTOR_MY_SERVICE_SECRET", service.Secret))
	root.SetArgs([]string{"serve", "--addr", addr})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()
	defer func() {
		cancel()
		require.NoError(t, <-done)
	}()

	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	send := func(method, path string, form url.Values) (int, string) {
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
		if err != nil {
			return 0, ""
		}
		defer func() { _ = resp.Body.Close() }()
		text, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(text)
	}
	require.Eventually(t, func() bool {
		code, _ := send(http.MethodGet, "/healthz", nil)
		return code == http.StatusOK
	}, 10*time.Second, 20*time.Millisecond)

	// The first administrator signs in and chooses a password.
	code, _ := send(http.MethodPost, "/login", url.Values{"username": {"root"}, "password": {"first password here"}})
	require.Equal(t, http.StatusSeeOther, code)
	_, page := send(http.MethodGet, "/account/password", nil)
	token := csrfField.FindStringSubmatch(page)
	require.NotNil(t, token)
	code, _ = send(http.MethodPost, "/account/password", url.Values{
		"csrf": {token[1]}, "current": {"first password here"}, "new": {"second password here"}, "confirm": {"second password here"},
	})
	require.Equal(t, http.StatusSeeOther, code)

	// A form on the extension's page is given the token to send back.
	_, page = send(http.MethodGet, "/admin/ext/deciding", nil)
	require.Contains(t, page, `<p id="form-token">`+csrfField.FindStringSubmatch(page)[1]+`</p>`)

	// The extension is handed the connectors and the people.
	listed := ext.env.Connectors.List(t.Context())
	require.Len(t, listed, 1)
	require.Equal(t, "my-service", listed[0].Name)
	require.Equal(t, "Test connector", listed[0].Title)
	require.Equal(t, []daemon.ConnectorFeature{{Name: "send", Title: "Sending"}}, listed[0].Features)
	person, ok, err := ext.env.People.ByUsername(t.Context(), "Root")
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, person.Admin)
	same, ok, err := ext.env.People.ByID(t.Context(), person.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, person, same)
	_, ok, err = ext.env.People.ByUsername(t.Context(), "nobody")
	require.NoError(t, err)
	require.False(t, ok)
	require.Error(t, ext.env.Connectors.Decide(nil), "who decides is said from Init")

	// Not allowed: the connector is not shown. Allowed: it is, at once.
	code, body := send(http.MethodGet, "/api/v1/namespaces/~", nil)
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, `"connectors":[]`)
	require.Equal(t, person.ID, ext.asked.Load())
	ext.use.Store(true)
	_, body = send(http.MethodGet, "/api/v1/namespaces/~", nil)
	require.Contains(t, body, `"connectors":[{"name":"my-service","title":"Test connector"`)
}

// Rule: a connector that cannot be one stops the server at start, and the
// message names the setting and not the secret.
func TestServeRefusesAConnectorThatCannotBeOne(t *testing.T) {
	dbURL := testutil.NewDB(t)
	_, err := run(t, t.Context(), dbURL, nil, "migrate", "up")
	require.NoError(t, err)
	root, _, rt := newRoot(t)
	require.NoError(t, rt.Set("TOOLRACK_DATABASE_URL", dbURL))
	require.NoError(t, rt.Set("TOOLRACK_CONNECTOR_MY_SERVICE_URL", "ftp://connector.example.internal"))
	require.NoError(t, rt.Set("TOOLRACK_CONNECTOR_MY_SERVICE_SECRET", "a secret made for this test"))
	root.SetArgs([]string{"serve", "--addr", "127.0.0.1:0"})
	err = root.ExecuteContext(t.Context())
	require.ErrorContains(t, err, "TOOLRACK_CONNECTOR_MY_SERVICE")
	require.NotContains(t, err.Error(), "a secret made for this test")
}
