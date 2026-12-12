package ui_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/relay"
)

// Rule: a machine's relay is on the Relays page, and its own page is where
// its person adds the servers it offers. It stays there when it is not
// connected. Nobody sees another's relay, adds from it, ends it or forgets
// it; forgetting one removes the connections that use it, and says so
// first.
func TestRelayPages(t *testing.T) {
	env := authtest.New(t)
	pat, sam := env.User(t, "pat", false), env.User(t, "sam", false)
	svc := newGateway(t, env)
	base := siteWith(t, env, svc)

	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)
	_, body := b.get("/@pat/relays")
	require.Contains(t, body, "No relay has connected yet.")
	requireNothingInline(t, "/@pat/relays", body)
	// The connections page says where a machine's servers are added.
	_, body = b.get("/@pat/connections")
	require.Contains(t, body, `<a href="/@pat/relays">Relays</a>`)
	requireNothingInline(t, "/@pat/connections", body)
	csrf := b.csrf("/@pat/connections")

	// A server nobody offers cannot be added by naming it.
	resp, _ := b.post("/@pat/connections", "csrf", csrf, "name", "files", "relay", "laptop", "server", "files")
	require.Equal(t, http.StatusNotFound, resp.code, "there is no relay page to say it on")

	laptop := gatewaytest.AttachRelay(t, svc, pat.ID, "laptop", "files", "notes")
	_, body = b.get("/@pat/relays")
	require.Contains(t, body, `<a href="/@pat/relays/laptop"><code>laptop</code></a>`)
	require.Contains(t, body, `<td data-label="Kind">Machine</td>`)
	require.Contains(t, body, `<span class="state ok">now</span>`)
	_, body = b.get("/@pat/relays/laptop")
	require.Contains(t, body, `<input type="hidden" name="server" value="notes">`)
	require.Contains(t, body, `id="add-files" name="name" value="files"`)
	require.Contains(t, body, "No connection uses it.")
	requireNothingInline(t, "/@pat/relays/laptop", body)
	resp, body = b.post("/@pat/connections", "csrf", csrf, "name", "other", "relay", "laptop", "server", "missing")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "not connected, or no longer offers")
	require.Contains(t, body, "<h1>laptop</h1>", "the refusal is on the relay's page")

	// Someone else sees nothing of it, and cannot add from it, end it or
	// forget it.
	other := newBrowser(t, base)
	other.signIn("sam", authtest.Password)
	_, theirs := other.get("/@sam/relays")
	require.NotContains(t, theirs, "laptop")
	theirCSRF := other.csrf("/@sam/connections")
	for _, path := range []string{"/@pat/relays/laptop", "/@sam/relays/laptop"} {
		resp, _ = other.get(path)
		require.Equal(t, http.StatusNotFound, resp.code, path)
	}
	resp, _ = other.post("/@sam/connections", "csrf", theirCSRF, "name", "files", "relay", "laptop", "server", "files")
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, _ = other.post("/@sam/relays/laptop/disconnect", "csrf", theirCSRF)
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, _ = other.post("/@sam/relays/laptop/forget", "csrf", theirCSRF)
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, _ = other.post("/@pat/relays/laptop/forget", "csrf", theirCSRF)
	require.Equal(t, http.StatusNotFound, resp.code)
	require.Empty(t, laptop.Closed())
	list, err := svc.Connections(t.Context(), sam.NamespaceID)
	require.NoError(t, err)
	require.Empty(t, list)

	// A post without the session's token, and one with the CLI's sign-in,
	// change nothing: adding is a signed-in person's to do.
	resp, _ = b.post("/@pat/connections", "name", "files", "relay", "laptop", "server", "files")
	require.Equal(t, http.StatusForbidden, resp.code)
	token, _ := env.CLISignIn(t, pat.ID, "laptop")
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/@pat/connections", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	require.Equal(t, http.StatusForbidden, res.StatusCode)

	// A bad name is said, and nothing is added.
	resp, body = b.post("/@pat/connections", "csrf", csrf, "name", "My Files", "relay", "laptop", "server", "files")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "lower-case letters and digits")

	// Added under a name of the person's choosing, with its tools listed
	// and in no rack.
	resp, _ = b.post("/@pat/connections", "csrf", csrf, "name", "my-files", "relay", "laptop", "server", "files")
	require.Equal(t, http.StatusSeeOther, resp.code)
	_, body = b.get(resp.header.Get("Location"))
	require.Contains(t, body, "The connection was added.")
	page, _, _ := strings.Cut(resp.header.Get("Location"), "?")
	require.Contains(t, body, "<h1>my-files</h1>")
	require.Contains(t, body, `<dd><span><code>files</code> on the relay <code>laptop</code></span></dd>`)
	require.Contains(t, body, `<span class="state ok">ready</span>`)
	require.Contains(t, body, "<code>echo</code>")
	require.NotContains(t, body, "Replace credential", "a relay connection has no credential")
	require.NotContains(t, body, "<dt>Credential</dt>")
	requireNothingInline(t, page, body)

	_, body = b.get("/@pat/relays/laptop")
	require.Contains(t, body, `<a href="`+page+`"><code>my-files</code></a>`)
	require.NotContains(t, body, `id="add-files"`, "an added server is not offered again")
	require.Contains(t, body, `id="add-notes"`)
	require.Contains(t, body, "with the 1 connection that uses it")

	// Posting a credential to it is refused in words.
	resp, body = b.post(page+"/credential", "csrf", csrf, "auth", "bearer", "credential", "x")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "has no credential")

	// Disconnected from its page: the relay is told a person did it. It
	// stays on the list, and the connection says where its server went.
	resp, _ = b.post("/@pat/relays/laptop/disconnect")
	require.Equal(t, http.StatusForbidden, resp.code)
	resp, _ = b.post("/@pat/relays/laptop/disconnect", "csrf", csrf)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, relay.CodeDisconnect, laptop.Closed())
	_, body = b.get(resp.header.Get("Location"))
	require.Contains(t, body, "The relay was disconnected.")
	require.Contains(t, body, `<span class="state">not now</span>`)
	require.Contains(t, body, `<a href="`+page+`"><code>my-files</code></a>`)
	require.NotContains(t, body, `id="add-notes"`, "a server that is not offered cannot be added")
	_, body = b.get("/@pat/connections")
	require.Contains(t, body, `<span class="state">relay offline</span>`)
	_, body = b.get(page)
	require.Contains(t, body, "the relay there is not connected")
	resp, body = b.post(page+"/refresh", "csrf", csrf)
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "Start the relay on that machine")

	// The overview does not ask its owner to mend a machine that is off.
	_, body = b.get("/@pat")
	require.NotContains(t, body, "could not be reached")

	// Forgetting needs the session's token, and takes the connection too.
	resp, _ = b.post("/@pat/relays/laptop/forget")
	require.Equal(t, http.StatusForbidden, resp.code)
	resp, _ = b.post("/@pat/relays/laptop/forget", "csrf", csrf)
	require.Equal(t, http.StatusSeeOther, resp.code)
	_, body = b.get(resp.header.Get("Location"))
	require.Contains(t, body, "The relay was forgotten.")
	require.Contains(t, body, "No relay has connected yet.")
	resp, _ = b.get(page)
	require.Equal(t, http.StatusNotFound, resp.code)
}

// Rule: a project's relay is on the same list, and its page shows what the
// project's file set and sets nothing itself: each tool's mode and a custom
// tool's rule. Its servers are not among the person's connections and
// cannot be added. Nobody sees another's. Where a project's pages were
// answers with where they are.
func TestProjectRelayPages(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	env.User(t, "sam", false)
	svc := newGateway(t, env)
	base := siteWith(t, env, svc)

	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)

	const key = "site-1a2b3c4d"
	site := gatewaytest.AttachProject(t, svc, pat, key, []string{"deploy", "query"},
		relay.Declared{Name: "db", Up: true, Mode: relay.ModeDraft, Tools: []relay.DeclaredTool{
			{Name: "deploy", Mode: relay.ModeCustom, Rule: `args.env == "devel"`},
		}})
	_, body := b.get("/@pat/relays")
	require.Contains(t, body, `<a href="/@pat/relays/`+key+`">`+key+`</a>`)
	require.Contains(t, body, `<td data-label="Kind">Project</td>`)
	require.Contains(t, body, `<span class="state ok">now</span>`)
	requireNothingInline(t, "/@pat/relays", body)

	_, body = b.get("/@pat/relays/" + key)
	require.Contains(t, body, `<span class="mode custom">custom</span> <code>args.env == &#34;devel&#34;</code>`)
	require.Contains(t, body, `<span class="mode draft">draft</span>`)
	require.Contains(t, body, `<span class="state ok">running</span>`)
	require.NotContains(t, body, `name="mode"`, "nothing is set on the page")
	require.NotContains(t, body, `name="server"`, "a project's server is not added")
	requireNothingInline(t, "/@pat/relays/"+key, body)

	// Its server is not among the person's connections, and naming it does
	// not add it.
	csrf := b.csrf("/@pat/connections")
	_, body = b.get("/@pat/connections")
	require.NotContains(t, body, "/@pat/connections/db")
	resp, body := b.post("/@pat/connections", "csrf", csrf, "name", "mine", "relay", key, "server", "db")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "not connected, or no longer offers")

	// The old addresses lead here.
	for from, to := range map[string]string{"/@pat/projects": "/@pat/relays", "/@pat/projects/" + key: "/@pat/relays/" + key} {
		resp, _ = b.get(from)
		require.Equal(t, http.StatusPermanentRedirect, resp.code, from)
		require.Equal(t, to, resp.header.Get("Location"))
	}

	// Someone else finds nothing there, to read or to forget.
	other := newBrowser(t, base)
	other.signIn("sam", authtest.Password)
	resp, _ = other.get("/@pat/relays/" + key)
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, _ = other.get("/@sam/relays/" + key)
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, _ = other.post("/@sam/relays/"+key+"/forget", "csrf", other.csrf("/@sam/relays"))
	require.Equal(t, http.StatusNotFound, resp.code)
	require.Empty(t, site.Closed())

	// Forgetting needs the session's token, and ends the forwarding.
	resp, _ = b.post("/@pat/relays/" + key + "/forget")
	require.Equal(t, http.StatusForbidden, resp.code)
	resp, _ = b.post("/@pat/relays/"+key+"/forget", "csrf", csrf)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, relay.CodeDisconnect, site.Closed())
	_, body = b.get("/@pat/relays")
	require.Contains(t, body, "No relay has connected yet.")
}
