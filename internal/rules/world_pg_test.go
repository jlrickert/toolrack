package rules_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/httpauth"
	"github.com/jlrickert/toolrack/internal/testutil"
	"github.com/jlrickert/toolrack/internal/ui"
)

// world is a whole toolrack for one test: the core, and a server with the
// REST API, the agent endpoint and the pages in front of it.
type world struct {
	env    *authtest.Env
	gw     *gateway.Service
	core   *core.Service
	guard  *httpauth.Guard
	server string
	trace  *testutil.Trace
	// trips counts the requests the server was sent.
	trips atomic.Int64
}

func newWorld(t *testing.T) *world {
	t.Helper()
	return newWorldWith(t, gateway.Options{})
}

// newWorldWith is newWorld with a gateway built as opts say.
func newWorldWith(t *testing.T, opts gateway.Options) *world {
	t.Helper()
	return newGatedWorld(t, opts, core.Gate{})
}

// newGatedWorld is newWorldWith with a core that asks a gate.
func newGatedWorld(t *testing.T, opts gateway.Options, gate core.Gate) *world {
	t.Helper()
	w := &world{env: authtest.New(t)}
	w.env.Gate = gate
	opts.Guard = gatewaytest.Loopback
	w.gw = gatewaytest.New(t, w.env, opts)
	w.core, w.guard = w.env.Doors(t, w.gw)
	w.trace = testutil.TraceOf(t, w.env.Pool)

	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
			w.trips.Add(1)
			next.ServeHTTP(rw, req)
		})
	})
	r.Use(w.guard.Middleware)
	api.Mount(api.ServerInfo{Name: "toolrack", Version: "test", Capabilities: api.Core})(r)
	api.MountAccount(api.AccountOptions{Core: w.core, Guard: w.guard})(r)
	api.MountGateway(api.GatewayOptions{Core: w.core, Version: "test"})(r)
	api.MountREST(api.RESTOptions{Core: w.core})(r)
	ui.Mount(ui.Options{Version: "test", Core: w.core, Guard: w.guard})(r)
	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)
	w.server = ts.URL
	return w
}

// tripsDuring returns how many requests the server was sent while do ran.
func (w *world) tripsDuring(do func()) int {
	before := w.trips.Load()
	do()
	return int(w.trips.Load() - before)
}

// client returns the REST client a program with that credential uses.
func (w *world) client(credential string) *api.Client {
	return &api.Client{Server: w.server, Credential: credential}
}

// asker is one way of being signed in, or of not being.
type asker struct {
	name string
	// actor is who the core is told is asking.
	actor core.Actor
	// credential is what a program presents: an access token or the CLI's
	// secret. Empty for a browser and for nobody.
	credential string
	// cookie and csrf are a browser's session.
	cookie *http.Cookie
	csrf   string
	// htmx marks a browser asking as htmx does once a page is loaded: for
	// the page's content, to put in the main region.
	htmx bool
	// rack marks an asker that exists only inside the agent endpoint, which
	// offers no workflow but listing and calling tools: it has no REST
	// request and no page to make.
	rack bool
}

// browser signs a person in as a browser does.
func (w *world) browser(t *testing.T, name, username string) asker {
	t.Helper()
	session, err := w.core.SignIn(t.Context(), core.Actor{}, username, authtest.Password, "192.0.2.1")
	require.NoError(t, err)
	a, err := w.core.Browser(t.Context(), session)
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	w.guard.SetSessionCookie(rec, session)
	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	return asker{name: name, actor: a, cookie: cookies[0], csrf: a.Session.CSRFToken}
}

// program returns the asker a credential stands for.
func (w *world) program(t *testing.T, name, credential string) asker {
	t.Helper()
	a, err := w.core.Authenticate(t.Context(), credential)
	require.NoError(t, err)
	return asker{name: name, actor: a, credential: credential}
}

// throughRack is an asker as the agent endpoint sees it: served the rack
// it gets when nothing names another.
func (w *world) throughRack(t *testing.T, a asker) asker {
	t.Helper()
	served, err := w.core.Serve(t.Context(), a.actor, "")
	require.NoError(t, err)
	return asker{name: a.name + ", through the agent endpoint", actor: served, rack: true}
}

// answer is what a request came back with.
type answer struct {
	code     int
	location string
	body     string
}

// send makes one request as an asker. A form is posted as a browser posts
// it, JSON as a program does.
func (w *world) send(ctx context.Context, t *testing.T, who asker, method, path, json string, form url.Values) answer {
	t.Helper()
	var body io.Reader
	switch {
	case form != nil:
		body = strings.NewReader(form.Encode())
	case json != "":
		body = strings.NewReader(json)
	}
	req, err := http.NewRequestWithContext(ctx, method, w.server+path, body)
	require.NoError(t, err)
	switch {
	case form != nil:
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	case json != "":
		req.Header.Set("Content-Type", "application/json")
	}
	if !strings.HasPrefix(path, httpauth.TokenPathPrefix) {
		req.Header.Set("Accept", "text/html")
	}
	if who.credential != "" {
		req.Header.Set("Authorization", "Bearer "+who.credential)
	}
	if who.htmx {
		req.Header.Set("HX-Request", "true")
		req.Header.Set("HX-Target", "main")
	}
	if who.cookie != nil {
		req.AddCookie(who.cookie)
		req.Header.Set(httpauth.CSRFHeader, who.csrf)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	text, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	return answer{code: res.StatusCode, location: res.Header.Get("Location"), body: string(text)}
}
