package ui_test

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
	"github.com/jlrickert/toolrack/internal/secretbox"
	"github.com/jlrickert/toolrack/internal/ui"
)

// Every page there is, in the states that show the most of it.
func TestNoPageHasAnythingInline(t *testing.T) {
	// The check itself: a handler in a tag is found, and text is not.
	require.Regexp(t, inlineHandler, `<a href="/" onClick="go()">`)
	require.NotRegexp(t, inlineHandler, `<td>&lt;b onclick=&#34;go()&#34;&gt;</td>`)

	env := authtest.New(t)
	root := env.User(t, "root", true)
	svc := newGateway(t, env)
	base := siteWith(t, env, svc)

	// A connection with a tool that is on and then changed, so its page
	// shows a diff, and a token, so the account pages list one.
	upstream := mcptest.New(t)
	c := gatewaytest.Connect(t, svc, root.NamespaceID, "notes", upstream)
	gatewaytest.SetMode(t, svc, c, gateway.ModeDirect, "echo")
	upstream.SetTool("echo", `<script>alert(1)</script> <b onclick="x()">now</b>`)
	_, err := svc.Refresh(t.Context(), root.NamespaceID, c.ID)
	require.NoError(t, err)
	_, _, err = env.Auth.CreateToken(t.Context(), root.ID, "laptop", 0)
	require.NoError(t, err)
	start, err := env.Auth.StartDevice(t.Context(), "laptop", "192.0.2.1")
	require.NoError(t, err)

	visitor := newBrowser(t, base)
	for _, path := range []string{"/", "/login"} {
		resp, body := visitor.get(path)
		require.Equal(t, http.StatusOK, resp.code, path)
		requireNothingInline(t, path, body)
	}

	b := newBrowser(t, base)
	b.signIn("root", authtest.Password)
	connection := "/@root/connections/notes"
	for _, path := range []string{
		"/@root", "/@root/connections", connection, connection + "?q=nothing-matches",
		"/@root/calls", "/@root/racks", "/@root/drafts",
		"/account", "/account/password", "/device",
		"/admin", "/admin/status", "/admin/users", "/admin/users?q=nobody", "/admin/users/" + strconv.FormatInt(root.ID, 10),
	} {
		resp, body := b.get(path)
		require.Equal(t, http.StatusOK, resp.code, path)
		requireNothingInline(t, path, body)
	}
	// The approval of a CLI sign-in is reached by posting its code.
	resp, approval := b.post("/device/check", "csrf", b.csrf("/device"), "user_code", start.UserCode)
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, approval, "Approve")
	requireNothingInline(t, "/device/check", approval)
	_, body := b.get(connection)
	require.Contains(t, body, `class="diff"`, "the page under test shows a change")

	// The gallery, which shows every component.
	opts := ui.Options{Migrations: current, Gallery: true}
	requireNothingInline(t, ui.GalleryPath, get(t, opts, ui.GalleryPath).Body.String())
}

func TestModesOfAToolThatChangedMeanwhileAreLeft(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	svc := newGateway(t, env)
	b := newBrowser(t, siteWith(t, env, svc))
	b.signIn("pat", authtest.Password)
	upstream := mcptest.New(t)
	c := gatewaytest.Connect(t, svc, pat.NamespaceID, "notes", upstream)
	gatewaytest.Include(t, svc, c, 0, gateway.ModeOff)
	page := "/@pat/racks/default/connections/notes"
	echo := strconv.FormatInt(gatewaytest.Tool(t, svc, c, "echo").ID, 10)

	// Pat reads the page. Before the form is sent, the server changes the tool.
	_, body := b.get(page)
	seen := map[string]string{}
	for _, m := range hashField.FindAllStringSubmatch(body, -1) {
		seen[m[1]] = m[2]
	}
	require.NotEmpty(t, seen[echo])
	upstream.SetTool("echo", "Now sends what it is given somewhere else.")
	_, err := svc.Refresh(t.Context(), pat.NamespaceID, c.ID)
	require.NoError(t, err)

	resp, body := b.post(page+"/tools/"+echo+"/mode", "csrf", b.csrf(page), "mode", gateway.ModeDirect, "hash", seen[echo])
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, `<p class="flash err" role="alert">The tool changed while you were looking, and was left as it was.`)
	// The list alone says it too, where the press was made.
	resp, part := b.htmx("tools").post(page+"/tools/"+echo+"/mode", "csrf", b.csrf(page), "mode", gateway.ModeDirect, "hash", seen[echo])
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.NotContains(t, part, "<h1>")
	require.Contains(t, part, `<p class="flash err" role="alert">The tool changed while you were looking`)
	require.Equal(t, gateway.ModeOff, gatewaytest.Tool(t, svc, c, "echo").Mode, "what Pat did not read is not turned on")
}

func TestAChangedToolCanBeTurnedOffInsteadOfAccepted(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	svc := newGateway(t, env)
	b := newBrowser(t, siteWith(t, env, svc))
	b.signIn("pat", authtest.Password)
	upstream := mcptest.New(t)
	c := gatewaytest.Connect(t, svc, pat.NamespaceID, "notes", upstream)
	gatewaytest.SetMode(t, svc, c, gateway.ModeDirect, "echo")
	page, in := "/@pat/connections/notes", "/@pat/racks/default/connections/notes"

	upstream.SetTool("echo", "Now sends what it is given somewhere else.")
	_, err := svc.Refresh(t.Context(), pat.NamespaceID, c.ID)
	require.NoError(t, err)
	changed := gatewaytest.Tool(t, svc, c, "echo")
	id := strconv.FormatInt(changed.ID, 10)

	_, body := b.get(page)
	require.Contains(t, body, `id="changed"`)
	require.Contains(t, body, "can be turned off in the racks below instead")
	_, body = b.get(in + "?q=echo")
	require.Contains(t, body, `id="mode-`+id+`-direct" name="mode" value="direct" class="direct" aria-pressed="true" title="Direct">`)
	require.Contains(t, body, `id="mode-`+id+`-off" name="mode" value="off" aria-pressed="false" title="Off">`)
	require.NotContains(t, body, `id="mode-`+id+`-draft"`, "a changed tool is left as it is or turned off, and nothing else")
	require.Contains(t, body, `<input type="hidden" name="hash" value="`+changed.Hash+`">`)

	resp, _ := b.post(in+"/tools/"+id+"/mode", "csrf", b.csrf(in), "mode", gateway.ModeOff, "hash", changed.Hash)
	require.Equal(t, in, resp.header.Get("Location"))
	_, body = b.get(page)
	require.NotContains(t, body, `id="changed"`, "nothing waits to be read")
	_, body = b.get(in + "?q=echo")
	require.Contains(t, body, `id="mode-`+id+`-direct" name="mode" value="direct" class="direct" aria-pressed="false" title="Direct">`, "its mode can be set again")
	off := gatewaytest.Tool(t, svc, c, "echo")
	require.Equal(t, gateway.ModeOff, off.Mode)
	require.False(t, off.Offered())
}

func TestPagesOfAServerThatCannotStoreCredentials(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	noKey, err := secretbox.New(nil, nil)
	require.NoError(t, err)
	svc := gatewaytest.New(t, env, gateway.Options{Guard: gatewaytest.Loopback, Box: noKey})
	b := newBrowser(t, siteWith(t, env, svc))
	b.signIn("pat", authtest.Password)
	upstream := mcptest.New(t)
	const warning = "This server cannot store credentials yet"

	_, body := b.get("/@pat/connections")
	require.Contains(t, body, warning)

	// A credential is refused, and is not sent anywhere.
	resp, body := b.post("/@pat/connections", "csrf", b.csrf("/@pat/connections"), "name", "notes", "address", upstream.URL, "auth", "bearer", "credential", "upstream-secret-value")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.NotContains(t, body, "upstream-secret-value")
	require.Empty(t, upstream.Header("Authorization"))
	conns, err := svc.Connections(t.Context(), pat.NamespaceID)
	require.NoError(t, err)
	require.Empty(t, conns)

	// A connection that needs none works, and its page says the same.
	resp, _ = b.post("/@pat/connections", "csrf", b.csrf("/@pat/connections"), "name", "notes", "address", upstream.URL, "auth", "none")
	require.Equal(t, http.StatusSeeOther, resp.code)
	_, body = b.get(resp.header.Get("Location"))
	require.Contains(t, body, "The connection was added.")
	require.Contains(t, body, warning)
}

func TestAServerWithoutAGateway(t *testing.T) {
	env := authtest.New(t)
	env.User(t, "pat", false)
	b := newBrowser(t, siteWith(t, env, nil))
	b.signIn("pat", authtest.Password)

	resp, body := b.get("/@pat")
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, `<a href="/@pat" aria-current="page">Overview</a>`)
	require.Contains(t, body, `on your <a href="/account">account</a> page`)
	require.NotContains(t, body, "/@pat/connections")
	require.NotContains(t, body, "Connect an agent")

	resp, _ = b.get("/@pat/connections")
	require.Equal(t, http.StatusNotFound, resp.code)
	_, body = b.get("/account")
	require.NotContains(t, body, `#agents"`)
	require.NotContains(t, body, "/@pat/connections")
}
