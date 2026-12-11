package ui_test

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// Rule: a person makes racks, chooses each rack's tools on a connection's
// page, makes a token for one rack, and removes a rack, all on the pages. A
// person with one rack is shown a connection as before; another person's
// racks are not found.
func TestRacksAreMadeFilledAndRemovedOnThePages(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	env.User(t, "sam", false)
	svc := newGateway(t, env)
	base := siteWith(t, env, svc)
	ctx := t.Context()

	c := gatewaytest.Connect(t, svc, pat.NamespaceID, "notes", mcptest.New(t))
	gatewaytest.SetMode(t, svc, c, gateway.ModeDirect, "echo")
	page := "/@pat/connections/notes"

	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)
	csrf := b.csrf("/@pat/racks")

	// One rack: the default, and a connection's page says nothing of racks.
	resp, body := b.get("/@pat/racks")
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, `<a href="/@pat/racks" aria-current="page">Racks</a>`)
	require.Contains(t, body, `<a href="/@pat/racks/default"><code>default</code></a>`)
	require.Contains(t, body, `<code>@pat/default</code>`)
	_, body = b.get(page)
	require.Contains(t, body, "4, of which agents can call 1")
	require.NotContains(t, body, "Modes for the rack")
	require.Contains(t, body, `<input type="hidden" name="rack" value="default">`)

	// A name that cannot be a rack's is refused with the form as it was.
	resp, body = b.post("/@pat/racks", "csrf", csrf, "name", "Not A Name")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "A rack&#39;s name is lower-case letters and digits")
	require.Contains(t, body, `value="Not A Name"`)

	// Making one goes to its page.
	resp, _ = b.post("/@pat/racks", "csrf", csrf, "name", "review")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/@pat/racks/review?notice=rack-added", resp.header.Get("Location"))
	resp, body = b.get("/@pat/racks/review")
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, `<a href="/@pat/racks" aria-current="true">Racks</a>`, "the rail marks the page above this one")
	require.Contains(t, body, `<p class="crumbs"><a href="/@pat/racks">Racks</a></p>`)
	require.Contains(t, body, `<code>@pat/review</code>`)
	require.Contains(t, body, `<code>toolrack mcp --rack @pat/review</code>`)
	require.Contains(t, body, `<a href="/@pat/connections/notes?rack=review#tools">Choose tools<span class="visually-hidden"> of notes</span></a>`)
	require.Contains(t, body, `action="/@pat/racks/review/remove"`)
	requireNothingInline(t, "/@pat/racks/review", body)

	// The default rack's page has no way to remove it, and posting one is
	// refused in words.
	_, body = b.get("/@pat/racks/default")
	require.NotContains(t, body, `/remove"`)
	require.Contains(t, body, "It cannot be removed.")
	resp, body = b.post("/@pat/racks/default/remove", "csrf", csrf)
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "The default rack cannot be removed.")

	// With two racks a connection's page says which rack its modes are
	// for, and every address on it keeps that rack.
	in := page + "?rack=review"
	resp, body = b.get(in)
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, `<label for="f-rack-choice">Modes for the rack</label>`)
	require.Contains(t, body, `<option value="review" selected>review</option>`)
	require.Contains(t, body, `given the rack <a href="/@pat/racks/review"><code>review</code></a> can call 0`)
	require.Contains(t, body, `<input type="hidden" name="rack" value="review">`)
	require.Contains(t, body, `<input type="hidden" name="return" value="/@pat/connections/notes?rack=review">`)
	require.NotContains(t, body, `value="direct" selected`, "nothing is in a new rack")
	_, part := b.htmx("tools").get(in + "&state=hidden")
	require.Contains(t, part, `<a href="/@pat/connections/notes?rack=review">Clear</a>`)
	require.Contains(t, part, `<input type="hidden" name="rack" value="review">`)
	resp, _ = b.get(page + "?rack=absent")
	require.Equal(t, http.StatusNotFound, resp.code)

	// Put fail in review. The default rack is as it was.
	fail := gatewaytest.Tool(t, svc, c, "fail")
	id := strconv.FormatInt(fail.ID, 10)
	resp, _ = b.post(page+"/modes", "csrf", csrf, "rack", "review", "return", in, "mode-"+id, gateway.ModeDirect, "hash-"+id, fail.Hash)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, in+"&notice=modes-saved", resp.header.Get("Location"))
	review, err := svc.Rack(ctx, pat.NamespaceID, "review")
	require.NoError(t, err)
	require.True(t, gatewaytest.ToolIn(t, svc, c, review.ID, "fail").Offered())
	require.False(t, gatewaytest.Tool(t, svc, c, "fail").Offered())
	require.True(t, gatewaytest.Tool(t, svc, c, "echo").Offered())
	// Modes posted for a rack that is not there change nothing.
	resp, _ = b.post(page+"/modes", "csrf", csrf, "rack", "absent", "mode-"+id, gateway.ModeDirect, "hash-"+id, fail.Hash)
	require.Equal(t, http.StatusNotFound, resp.code)

	// A token is made for one rack, and the list says which.
	_, body = b.get("/account")
	require.Contains(t, body, `<label for="f-rack">For the rack</label>`)
	require.Contains(t, body, `<option value="default" selected>default</option>`)
	resp, body = b.post("/account/tokens", "csrf", csrf, "name", "reviewer", "lifetime", "90", "rack", "review")
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, `<td data-label="Rack"><code>@pat/review</code></td>`)
	resp, _ = b.post("/account/tokens", "csrf", csrf, "name", "lost", "lifetime", "90", "rack", "absent")
	require.Equal(t, http.StatusNotFound, resp.code)
	_, body = b.get("/@pat/racks")
	rows := strings.Split(body, "<tr>")
	require.Contains(t, rows[len(rows)-1], `<code>review</code>`)
	require.Contains(t, rows[len(rows)-1], `<td data-label="Tools offered" class="num">1</td>`)
	require.Contains(t, rows[len(rows)-1], `<td data-label="Access tokens" class="num">1</td>`)

	// A call names its rack, with the way to it.
	_, err = svc.Call(ctx, pat.NamespaceID, review.ID, gateway.Caller{UserID: pat.ID}, "notes__fail", nil)
	require.NoError(t, err)
	_, body = b.get("/@pat/calls")
	require.Contains(t, body, `<td data-label="Rack"><a href="/@pat/racks/review"><code>review</code></a></td>`)

	// Another person's racks are not theirs to see or change.
	other := newBrowser(t, base)
	other.signIn("sam", authtest.Password)
	theirs := other.csrf("/@sam/racks")
	for _, path := range []string{"/@pat/racks", "/@pat/racks/review", "/@sam/racks/review"} {
		resp, _ = other.get(path)
		require.Equal(t, http.StatusNotFound, resp.code, path)
	}
	resp, _ = other.post("/@pat/racks/review/remove", "csrf", theirs)
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, _ = other.post("/@pat/racks", "csrf", theirs, "name", "mine")
	require.Equal(t, http.StatusNotFound, resp.code)

	// Removing the rack ends its token and leaves the call, which says
	// its rack is gone.
	resp, _ = b.post("/@pat/racks/review/remove", "csrf", csrf)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/@pat/racks?notice=rack-removed", resp.header.Get("Location"))
	_, body = b.get("/account")
	require.NotContains(t, body, "reviewer")
	_, body = b.get("/@pat/calls")
	require.Contains(t, body, `<td data-label="Rack"><span class="state">removed</span></td>`)
	resp, _ = b.get("/@pat/racks/review")
	require.Equal(t, http.StatusNotFound, resp.code)
}
