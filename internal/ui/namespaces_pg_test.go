package ui_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
)

// Rule: an administrator of the server decides on a page who makes shared
// namespaces, and makes one for a person there. Until they let people make
// their own, a person's list of namespaces has no way to make one and
// says whom to ask. A form that is refused comes back with what was typed
// and why.
func TestSharedNamespacesAreMadeAndRemovedOnPages(t *testing.T) {
	env := authtest.New(t)
	env.User(t, "pat", false)
	env.User(t, "root", true)
	base := site(t, env)
	admin := newBrowser(t, base)
	admin.signIn("root", authtest.Password)
	pat := newBrowser(t, base)
	pat.signIn("pat", authtest.Password)

	// Off: nothing to press, and a request made anyway is refused in words.
	_, body := pat.get("/namespaces")
	require.Contains(t, body, `<code>@pat</code>`)
	require.Contains(t, body, "Only an administrator makes shared namespaces on this server.")
	require.NotContains(t, body, `commandfor="new-namespace"`)
	require.NotContains(t, body, `<dialog`)
	resp, body := pat.post("/namespaces", "csrf", pat.csrf("/namespaces"), "name", "crew")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "Only an administrator makes shared namespaces here.")
	// The administrator's pages are not a person's.
	resp, _ = pat.get("/admin/namespaces")
	require.Equal(t, http.StatusForbidden, resp.code)

	// The administrator makes one for pat, and stays out of it.
	_, body = admin.get("/admin/namespaces")
	require.Contains(t, body, `<a href="/admin/namespaces" aria-current="page">Namespaces</a>`)
	require.Contains(t, body, `<span class="count">0</span>`)
	csrf := admin.csrf("/admin/namespaces")
	resp, body = admin.post("/admin/namespaces", "csrf", csrf, "name", "team", "owner", "nobody")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "There is no user with that username")
	require.Contains(t, body, `value="team"`, "what was typed stays")
	require.Contains(t, body, `value="nobody"`)
	resp, _ = admin.post("/admin/namespaces", "csrf", csrf, "name", "team", "owner", "pat")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/admin/namespaces?notice=namespace-made", resp.header.Get("Location"))
	_, body = admin.get(resp.header.Get("Location"))
	require.Contains(t, body, `<span class="count">1</span>`)
	require.NotContains(t, body, "@team", "the page counts namespaces and names none")
	resp, _ = admin.get("/@team")
	require.Equal(t, http.StatusNotFound, resp.code)

	// Its owner finds it, and what its overview says of it.
	_, body = pat.get("/namespaces")
	require.Contains(t, body, `<a href="/@team"><code>@team</code></a>`)
	require.Contains(t, body, `<td data-label="Your role">owner</td>`)
	_, body = pat.get("/@team")
	require.Contains(t, body, "<h2>Shared namespace</h2>")
	require.Contains(t, body, "relays, projects and connectors stay in each person's own namespace")
	require.Contains(t, body, `action="/@team/remove"`)
	_, body = pat.get("/@pat")
	require.NotContains(t, body, "<h2>Shared namespace</h2>")
	require.NotContains(t, body, `/remove"`)
	// A token can be made for its rack.
	_, body = pat.get("/account")
	require.Contains(t, body, `<option value="@team/default">@team/default</option>`)

	// On: the switch, with a number that is out of bounds refused.
	resp, body = admin.post("/admin/namespaces/sharing", "csrf", csrf, "people", "1", "most", "0")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "a number from 1 to 1000")
	resp, _ = admin.post("/admin/namespaces/sharing", "csrf", csrf, "people", "1", "most", "2")
	require.Equal(t, http.StatusSeeOther, resp.code)
	_, body = admin.get("/admin/namespaces")
	require.Contains(t, body, `name="people" value="1" checked`)
	require.Contains(t, body, `name="most" value="2"`)

	_, body = pat.get("/namespaces")
	require.Contains(t, body, `commandfor="new-namespace">New namespace</button>`)
	require.NotContains(t, body, `<dialog class="confirm" id="new-namespace" aria-labelledby="new-namespace-title" aria-describedby="new-namespace-text" open>`)
	csrf = pat.csrf("/namespaces")
	resp, body = pat.post("/namespaces", "csrf", csrf, "name", "root")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, `aria-describedby="new-namespace-text" open>`, "the dialog comes back open")
	require.Contains(t, body, "That name is already taken.")
	require.Contains(t, body, `value="root"`)
	resp, _ = pat.post("/namespaces", "csrf", csrf, "name", "crew")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/@crew?notice=namespace-added", resp.header.Get("Location"))
	resp, body = pat.post("/namespaces", "csrf", csrf, "name", "more")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "You own as many shared namespaces as one person may here.")

	// Removing: a person's own stays, a shared one goes with a notice.
	resp, body = pat.post("/@pat/remove", "csrf", csrf)
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "Your own namespace cannot be removed")
	resp, _ = pat.post("/@crew/remove", "csrf", csrf)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/@pat?notice=namespace-removed", resp.header.Get("Location"))
	resp, _ = pat.get("/@crew")
	require.Equal(t, http.StatusNotFound, resp.code)
}
