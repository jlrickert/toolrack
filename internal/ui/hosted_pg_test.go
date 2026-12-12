package ui_test

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// Rule: a person adds a hosted connection after reading its service's
// warning, and sets its account up on the connection's page, which shows
// what the service says and takes the steps it offers. The page has no
// credential to enter, and the picture is served as a picture and nothing
// else.
func TestHostedConnectionPages(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	service := mcptest.NewConnector(t)
	svc := gatewaytest.New(t, env, gateway.Options{Guard: gatewaytest.Loopback, Connectors: gatewaytest.Connectors(service)})
	base := siteWith(t, env, svc)
	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)

	_, body := b.get("/@pat/connections")
	require.Contains(t, body, `Available to add <span class="count">1</span>`)
	require.Contains(t, body, "Test connector")
	require.Contains(t, body, "This connector is for tests. It reaches no real account.", "the warning is in the dialog that adds it")
	require.Contains(t, body, `<input type="hidden" name="connector" value="test">`)
	requireNothingInline(t, "/@pat/connections", body)
	csrf := b.csrf("/@pat/connections")

	resp, _ := b.post("/@pat/connections", "csrf", csrf, "connector", "test", "name", "phone")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/@pat/connections/phone?notice=hosted-added", resp.header.Get("Location"))

	// The account needs setting up, in the service's words.
	resp, body = b.get("/@pat/connections/phone")
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, `the hosted service <code>test</code>`)
	require.Contains(t, body, `<span class="state warn">needs setting up</span> Sign in to the test account.`)
	require.Contains(t, body, `<input type="hidden" name="action" value="sign-in">`)
	require.Contains(t, body, `type="tel" id="setup-phone" name="field-phone"`)
	require.NotContains(t, body, `id="credential"`, "a hosted connection has no credential of the person's")
	require.NotContains(t, body, `hx-trigger="every`, "a page with a form to fill does not replace itself")
	requireNothingInline(t, "/@pat/connections/phone", body)

	// A step without the session's token changes nothing.
	resp, _ = b.post("/@pat/connections/phone/setup", "action", "sign-in", "field-phone", "555 0100")
	require.Equal(t, http.StatusForbidden, resp.code)

	resp, _ = b.post("/@pat/connections/phone/setup", "csrf", csrf, "action", "sign-in", "field-phone", "555 0100")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/@pat/connections/phone#account", resp.header.Get("Location"))

	// Waiting: a code, a picture, and the unit asks again by itself.
	_, body = b.get("/@pat/connections/phone")
	require.Contains(t, body, `<span class="state">waiting</span> Waiting for 555 0100 to approve.`)
	require.Contains(t, body, `<p class="secret">`+mcptest.SetupCode+`</p>`)
	require.Contains(t, body, `hx-get="/@pat/connections/phone" hx-trigger="every 2s" hx-target="this" hx-swap="outerHTML"`)
	picture := pictureURL.FindStringSubmatch(body)
	require.NotNil(t, picture, body)
	resp, png := b.get(strings.ReplaceAll(picture[1], "&amp;", "&"))
	require.Equal(t, http.StatusOK, resp.code)
	require.Equal(t, "image/png", resp.header.Get("Content-Type"))
	require.Equal(t, "no-store", resp.header.Get("Cache-Control"))
	require.Equal(t, "nosniff", resp.header.Get("X-Content-Type-Options"))
	require.True(t, strings.HasPrefix(png, "\x89PNG"))
	resp, _ = b.get("/@pat/connections/phone/setup/image/0")
	require.Equal(t, http.StatusNotFound, resp.code, "only a picture is served as one")

	// The unit alone, as it asks for itself.
	_, part := b.htmx("account").get("/@pat/connections/phone")
	require.True(t, strings.HasPrefix(strings.TrimSpace(part), `<section class="unit" id="account"`), part)
	require.NotContains(t, part, `id="tools"`)

	// Approved somewhere else: the unit's next question loads the page
	// whole, with the tools that were listed.
	resp, _ = b.post("/@pat/connections/phone/setup", "csrf", csrf, "action", "finish")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Eventually(t, func() bool {
		_, body := b.get("/@pat/connections/phone")
		return strings.Contains(body, "Sends what it is given.")
	}, 5e9, 2e7)
	resp, _ = b.htmx("account").get("/@pat/connections/phone")
	require.Equal(t, "true", resp.header.Get("HX-Refresh"))
	_, body = b.get("/@pat/connections/phone")
	require.Contains(t, body, `<span class="state ok">ready</span> Signed in as 555 0100.`)
	require.NotContains(t, body, `hx-trigger="every`)
	// An action that asks first is a dialog.
	require.Contains(t, body, `<dialog class="confirm" id="setup-sign-out"`)
	require.Contains(t, body, "The test account is signed out.")

	// Someone else's connection is not there, for its setup or its picture.
	env.User(t, "sam", false)
	other := newBrowser(t, base)
	other.signIn("sam", authtest.Password)
	resp, _ = other.post("/@pat/connections/phone/setup", "csrf", other.csrf("/@sam/connections"), "action", "sign-out")
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, _ = other.get("/@pat/connections/phone/setup/image/1")
	require.Equal(t, http.StatusNotFound, resp.code)

	resp, _ = b.post("/@pat/connections/phone/remove", "csrf", csrf)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Len(t, service.Erased(), 1)
	_ = pat
}

// Rule: what a connector service says reaches a page only as text.
func TestAConnectorServicesWordsAreOnlyText(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	service := mcptest.NewConnector(t)
	svc := gatewaytest.New(t, env, gateway.Options{Guard: gatewaytest.Loopback, Connectors: gatewaytest.Connectors(service)})
	base := siteWith(t, env, svc)
	gatewaytest.Host(t, svc, pat, service)
	const markup = `<script>alert(1)</script><img src=x onerror=alert(1)>`
	service.Describe(map[string]any{"title": markup, "summary": markup, "warning": markup})
	service.Say(map[string]any{
		"state":   "needed",
		"message": markup,
		"show":    []map[string]any{{"kind": "text", "label": markup, "text": markup}, {"kind": "code", "text": markup}},
		"form": map[string]any{"action": "go", "submit": markup, "fields": []map[string]any{
			{"name": "one", "label": markup, "hint": markup},
		}},
		"actions": []map[string]any{{"name": "stop", "label": markup, "confirm": markup}},
	})
	env.Clock.Advance(2 * 60e9)

	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)
	for _, path := range []string{"/@pat/connections/hosted"} {
		_, body := b.get(path)
		require.Contains(t, body, "&lt;script&gt;alert(1)&lt;/script&gt;", path)
		require.NotContains(t, body, "<script>alert", path)
		require.NotContains(t, body, "<img src=x", path)
		requireNothingInline(t, path, body)
	}
	// And to someone who has not added it, in the list that offers it.
	env.User(t, "sam", false)
	other := newBrowser(t, base)
	other.signIn("sam", authtest.Password)
	_, body := other.get("/@sam/connections")
	require.Contains(t, body, "Available to add")
	require.Contains(t, body, "&lt;script&gt;alert(1)&lt;/script&gt;")
	require.NotContains(t, body, "<script>alert")
	require.NotContains(t, body, "<img src=x")
	requireNothingInline(t, "/@sam/connections", body)
}

// Rule: a tool of a part of a connector that is not turned on for a person
// says so where its mode would be, and a connector that is not turned on
// for them is not on their page at all.
func TestAPageShowsWhatIsNotTurnedOn(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	service := mcptest.NewConnector(t)
	var use atomic.Bool
	use.Store(true)
	svc := gatewaytest.New(t, env, gateway.Options{
		Guard: gatewaytest.Loopback, Connectors: gatewaytest.Connectors(service),
		Access: func(context.Context, int64, string) (gateway.Access, error) {
			return gateway.Access{Use: use.Load()}, nil
		},
	})
	base := siteWith(t, env, svc)
	gatewaytest.Host(t, svc, pat, service)
	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)

	_, body := b.get("/@pat/connections/hosted?q=send")
	require.Contains(t, body, `<span class="state">turned off</span>`)
	_, body = b.get("/@pat/connections/hosted?q=echo")
	require.Contains(t, body, `<span class="state ok">listed</span>`)
	conns, err := svc.Connections(t.Context(), pat.NamespaceID)
	require.NoError(t, err)
	gatewaytest.Include(t, svc, conns[0], 0, gateway.ModeDirect)
	_, body = b.get("/@pat/racks/default/connections/hosted?q=send")
	require.Contains(t, body, `<span class="state">turned off</span>`)
	require.NotContains(t, body, `class="choice" role="group" aria-label="Mode of`)
	_, body = b.get("/@pat/racks/default/connections/hosted?q=echo")
	require.Contains(t, body, `class="choice" role="group" aria-label="Mode of`)

	use.Store(false)
	_, body = b.get("/@pat/connections")
	require.NotContains(t, body, `id="hosted"`)
	_, body = b.get("/@pat/connections/hosted")
	require.Contains(t, body, `<span class="state">turned off</span> This hosted service is not turned on for you`)
	require.Contains(t, body, "Remove connection")
}
