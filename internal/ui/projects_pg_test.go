package ui_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/relay"
)

// Rule: the Projects pages show what a project's file set and set nothing
// themselves. A person sees their own projects, with each tool's mode and
// a custom tool's rule, and can forget one. Nobody sees another's.
func TestProjectPages(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	env.User(t, "sam", false)
	svc := newGateway(t, env)
	base := siteWith(t, env, svc)

	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)
	_, body := b.get("/@pat/projects")
	require.Contains(t, body, "No project has forwarded a server yet.")
	requireNothingInline(t, "/@pat/projects", body)

	const key = "site-1a2b3c4d"
	site := gatewaytest.AttachProject(t, svc, pat, key, []string{"deploy", "query"},
		relay.Declared{Name: "db", Up: true, Mode: relay.ModeDraft, Tools: []relay.DeclaredTool{
			{Name: "deploy", Mode: relay.ModeCustom, Rule: `args.env == "devel"`},
		}})
	_, body = b.get("/@pat/projects")
	require.Contains(t, body, `<a href="/@pat/projects/`+key+`">`+key+`</a>`)
	require.Contains(t, body, `<span class="state ok">now</span>`)

	_, body = b.get("/@pat/projects/" + key)
	require.Contains(t, body, `<span class="mode custom">custom</span> <code>args.env == &#34;devel&#34;</code>`)
	require.Contains(t, body, `<span class="mode draft">draft</span>`)
	require.Contains(t, body, `<span class="state ok">running</span>`)
	require.NotContains(t, body, `name="mode"`, "nothing is set on the page")
	requireNothingInline(t, "/@pat/projects/"+key, body)

	// Its server is not among the person's connections.
	_, body = b.get("/@pat/connections")
	require.NotContains(t, body, "/@pat/connections/db")

	// Someone else finds nothing there, to read or to forget.
	other := newBrowser(t, base)
	other.signIn("sam", authtest.Password)
	resp, _ := other.get("/@pat/projects/" + key)
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, _ = other.get("/@sam/projects/" + key)
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, _ = other.post("/@sam/projects/"+key+"/forget", "csrf", other.csrf("/@sam/projects"))
	require.Equal(t, http.StatusNotFound, resp.code)
	require.Empty(t, site.Closed())

	// Forgetting needs the session's token, and ends the forwarding.
	resp, _ = b.post("/@pat/projects/" + key + "/forget")
	require.Equal(t, http.StatusForbidden, resp.code)
	resp, _ = b.post("/@pat/projects/"+key+"/forget", "csrf", b.csrf("/@pat/projects"))
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, relay.CodeDisconnect, site.Closed())
	_, body = b.get("/@pat/projects")
	require.Contains(t, body, "No project has forwarded a server yet.")
}
