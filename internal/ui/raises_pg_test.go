package ui_test

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// Rule: a person raises a draft tool on its connection's page in a rack,
// sees until when it runs at once there and on the rack's page, and ends
// the raise there. Only a tool a raise can lift has the box to tick, and a
// raise that is refused says why with the page as it was. A call that ran
// on a raise says so on the Calls page.
func TestAToolIsRaisedAndLoweredOnThePages(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	svc := newGateway(t, env)
	base := siteWith(t, env, svc)
	ctx := t.Context()

	c := gatewaytest.Connect(t, svc, pat.NamespaceID, "notes", mcptest.New(t))
	gatewaytest.SetMode(t, svc, c, gateway.ModeDirect, "echo")
	gatewaytest.SetMode(t, svc, c, gateway.ModeDraft, "fail")
	fail := strconv.FormatInt(gatewaytest.Tool(t, svc, c, "fail").ID, 10)
	echo := strconv.FormatInt(gatewaytest.Tool(t, svc, c, "echo").ID, 10)
	page := "/@pat/racks/default/connections/notes"

	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)
	csrf := b.csrf(page)

	// The draft tool can be raised. The direct one and the ones that are
	// off cannot, and have no box.
	resp, body := b.get(page)
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, `<input type="checkbox" id="raise-`+fail+`" name="tool" value="notes__fail" form="f-raise">`)
	require.NotContains(t, body, `id="raise-`+echo+`"`)
	require.Contains(t, body, `<form method="post" action="`+page+`/raise" id="f-raise" class="stack">`)
	require.Contains(t, body, `<option value="30" selected>30 minutes</option>`)
	require.Contains(t, body, `<option value="480">8 hours</option>`)
	requireNothingInline(t, page, body)
	_, body = b.get("/@pat/racks/default")
	require.NotContains(t, body, "Raised now")

	// A raise that cannot be made says why, and nothing is raised.
	resp, body = b.post(page+"/raise", "csrf", csrf, "tool", "notes__echo", "for", "30")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "notes__echo runs at once in this rack already.")
	resp, body = b.post(page+"/raise", "csrf", csrf, "for", "30")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "Name the tools to raise.")
	resp, body = b.post(page+"/raise", "csrf", csrf, "tool", "notes__fail", "for", "999")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "from one minute to 8 hours")

	// Raised for an hour: the page says until when, and offers to end it.
	until := env.Clock.Now().Add(time.Hour).UTC().Format("2006-01-02 15:04:05 UTC")
	resp, _ = b.post(page+"/raise", "csrf", csrf, "tool", "notes__fail", "for", "60")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, page+"?notice=raised", resp.header.Get("Location"))
	_, body = b.get(page + "?notice=raised")
	require.Contains(t, body, "The tools are raised.")
	require.Contains(t, body, `<span class="state warn">at once until `+until+`</span>`)
	require.Contains(t, body, `<button type="submit" form="f-lower" name="tool" value="notes__fail" class="button quiet">End</button>`)
	require.NotContains(t, body, `id="raise-`+fail+`"`)
	_, body = b.get("/@pat/racks/default")
	require.Contains(t, body, "Raised now")
	require.Contains(t, body, `<a href="/@pat/racks/default?open=notes"><code>notes__fail</code></a>`, "a raised tool leads to its connection, open on the rack's page")
	require.Contains(t, body, until)

	// An agent's call to it runs, and the Calls page says why.
	_, err := svc.Call(ctx, pat.NamespaceID, 0, gateway.Caller{UserID: pat.ID}, "notes__fail", nil)
	require.NoError(t, err)
	_, body = b.get("/@pat/calls")
	require.Contains(t, body, `<span class="state warn">on a raise</span>`)

	// Ended: the tool needs a draft again.
	resp, _ = b.post(page+"/lower", "csrf", csrf, "tool", "notes__fail")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, page+"?notice=lowered", resp.header.Get("Location"))
	_, body = b.get(page)
	require.NotContains(t, body, "at once until")
	require.Contains(t, body, `id="raise-`+fail+`"`)
	resp, _ = b.post(page+"/lower", "csrf", csrf)
	require.Equal(t, http.StatusNotFound, resp.code)
}
