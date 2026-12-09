package ui_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/relay"
)

func TestRelayPages(t *testing.T) {
	env := authtest.New(t)
	pat, sam := env.User(t, "pat", false), env.User(t, "sam", false)
	svc := newGateway(t, env)
	base := siteWith(t, env, svc)

	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)
	_, body := b.get("/connections")
	require.Contains(t, body, "No relay is connected.")
	requireNothingInline(t, "/connections", body)
	csrf := b.csrf("/connections")

	// A server nobody offers cannot be added by naming it.
	resp, body := b.post("/connections/relay", "csrf", csrf, "name", "files", "relay", "laptop", "server", "files")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "not connected, or no longer offers")

	laptop := gatewaytest.AttachRelay(t, svc, pat.ID, "laptop", "files", "notes")
	_, body = b.get("/connections")
	require.Contains(t, body, `<code>laptop</code> <span class="state ok">connected</span>`)
	require.Contains(t, body, `<input type="hidden" name="server" value="notes">`)
	require.Contains(t, body, `id="add-laptop-files" name="name" value="files"`)
	requireNothingInline(t, "/connections", body)

	// Someone else sees nothing of it, and cannot add from it or end it.
	other := newBrowser(t, base)
	other.signIn("sam", authtest.Password)
	_, theirs := other.get("/connections")
	require.NotContains(t, theirs, "laptop")
	theirCSRF := other.csrf("/connections")
	resp, _ = other.post("/connections/relay", "csrf", theirCSRF, "name", "files", "relay", "laptop", "server", "files")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	resp, _ = other.post("/connections/relay/disconnect", "csrf", theirCSRF, "relay", "laptop")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Empty(t, laptop.Closed())
	list, err := svc.Connections(t.Context(), sam.ID)
	require.NoError(t, err)
	require.Empty(t, list)

	// A post without the session's token, and one with an access token,
	// change nothing: adding is a signed-in person's to do.
	resp, _ = b.post("/connections/relay", "name", "files", "relay", "laptop", "server", "files")
	require.Equal(t, http.StatusForbidden, resp.code)
	token, _, err := env.Auth.CreateToken(t.Context(), pat.ID, "cli", auth.KindCLI, 0)
	require.NoError(t, err)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/connections/relay", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	require.Equal(t, http.StatusForbidden, res.StatusCode)

	// A bad name is said, and nothing is added.
	resp, body = b.post("/connections/relay", "csrf", csrf, "name", "My Files", "relay", "laptop", "server", "files")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "lower-case letters and digits")

	// Added under a name of the person's choosing, with its tools listed
	// and hidden.
	resp, _ = b.post("/connections/relay", "csrf", csrf, "name", "my-files", "relay", "laptop", "server", "files")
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

	_, body = b.get("/connections")
	require.Contains(t, body, `<a href="`+page+`"><code>my-files</code></a>`)
	require.NotContains(t, body, `id="add-laptop-files"`, "an added server is not offered again")
	require.Contains(t, body, `id="add-laptop-notes"`)

	// Posting a credential to it is refused in words.
	resp, body = b.post(page+"/credential", "csrf", csrf, "auth", "bearer", "credential", "x")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "has no credential")

	// Disconnected from the page: the relay is told a person did it, and
	// the connection says where its server went.
	resp, _ = b.post("/connections/relay/disconnect", "csrf", csrf, "relay", "laptop")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, relay.CodeDisconnect, laptop.Closed())
	_, body = b.get(resp.header.Get("Location"))
	require.Contains(t, body, "The relay was disconnected.")
	require.Contains(t, body, "No relay is connected.")
	require.Contains(t, body, `<span class="state">relay offline</span>`)
	_, body = b.get(page)
	require.Contains(t, body, "the relay there is not connected")
	resp, body = b.post(page+"/refresh", "csrf", csrf)
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "Start the relay on that machine")

	// The overview does not ask its owner to mend a machine that is off.
	_, body = b.get("/")
	require.NotContains(t, body, "could not be reached")
}
