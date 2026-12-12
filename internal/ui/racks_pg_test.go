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

// Rule: a person makes racks, includes a connection in a rack with a
// starting mode, sets each tool's mode on the connection's page in that
// rack, takes the connection out again, makes a token for one rack, and
// removes a rack, all on the pages. Another person's racks are not found.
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
	require.Contains(t, body, `<td data-label="This connection in it">included, starting mode off</td>`)
	require.Contains(t, body, `<a href="/@pat/racks/default/connections/notes">Set its tools<span class="visually-hidden"> in default</span></a>`)
	_, body = b.get("/@pat/racks/default/connections/notes")
	require.Contains(t, body, "4 in all. Agents given this rack can call 1 <span")

	// A name that cannot be a rack's is refused with the form as it was.
	resp, body = b.post("/@pat/racks", "csrf", csrf, "name", "Not A Name")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "A rack&#39;s name is lower-case letters and digits")
	require.Contains(t, body, `value="Not A Name"`)
	// Rule: the form that makes a rack is in a dialog the button in the
	// page's head opens. Refused, it comes back open, with why inside it
	// and nowhere else.
	require.Contains(t, body, `<dialog class="confirm" id="new-rack" aria-labelledby="new-rack-title" aria-describedby="new-rack-text" open>`)
	require.Equal(t, 1, strings.Count(body, `role="alert"`))
	_, whole := b.get("/@pat/racks")
	require.Contains(t, whole, `<button type="button" class="button" command="show-modal" commandfor="new-rack">New rack</button>`)
	require.Contains(t, whole, `aria-describedby="new-rack-text">`, "it is closed until asked for")
	require.NotContains(t, whole, `<section class="unit" id="new-rack">`)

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
	require.Contains(t, body, "This rack includes no connection yet, so it offers nothing.")
	// Rule: a connection is included from a dialog that the button in the
	// page's head opens, and that a link to the page with #include opens.
	require.Contains(t, body, `<button type="button" class="button" command="show-modal" commandfor="include">Include a connection</button>`)
	require.Contains(t, body, `<dialog class="confirm" id="include" aria-labelledby="include-title" aria-describedby="include-text">`, "it is closed until asked for")
	require.NotContains(t, body, `<section class="unit" id="include">`)
	require.Contains(t, body, `<form method="post" action="/@pat/racks/review/connections" class="stack">`)
	require.Contains(t, body, `<option value="notes">notes</option>`)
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

	// A rack that does not include a connection has no page for it. A
	// starting mode that is not one is refused in words, and a connection
	// or a rack that is not there is not found.
	in := "/@pat/racks/review/connections/notes"
	resp, _ = b.get(in)
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, body = b.post("/@pat/racks/review/connections", "csrf", csrf, "connection", "notes", "mode", "everything")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "Choose a starting mode for the connection.")
	require.Contains(t, body, `<dialog class="confirm" id="include" aria-labelledby="include-title" aria-describedby="include-text" open>`, "refused, the dialog comes back open")
	require.Greater(t, strings.Index(body, `role="alert"`), strings.Index(body, `id="include"`), "and says why inside")
	resp, _ = b.post("/@pat/racks/review/connections", "csrf", csrf, "connection", "absent", "mode", gateway.ModeOff)
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, _ = b.post("/@pat/racks/absent/connections", "csrf", csrf, "connection", "notes", "mode", gateway.ModeOff)
	require.Equal(t, http.StatusNotFound, resp.code)

	// Included with every tool off, it opens the connection's page in the
	// rack, where nothing is direct. The default rack is as it was.
	resp, _ = b.post("/@pat/racks/review/connections", "csrf", csrf, "connection", "notes", "mode", gateway.ModeOff)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, in+"?notice=included", resp.header.Get("Location"))
	resp, body = b.get(in)
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, `<a href="/@pat/racks" aria-current="true">Racks</a>`)
	require.Contains(t, body, `<dt>Rack</dt><dd><a href="/@pat/racks/review"><code>review</code></a></dd>`)
	require.Contains(t, body, "4 in all. Agents given this rack can call 0 <span")
	require.Contains(t, body, `value="inherit" aria-pressed="true" title="Auto: as the connection: off">`)
	require.Contains(t, body, `<input type="hidden" name="return" value="/@pat/racks/review/connections/notes">`)
	require.NotContains(t, body, `value="direct" selected`, "nothing is direct in a rack that started off")
	requireNothingInline(t, in, body)
	_, part := b.htmx("tools").get(in + "?state=off")
	require.Contains(t, part, `<a href="/@pat/racks/review/connections/notes" hx-target="#tools" hx-select="unset" hx-select-oob="unset" hx-swap="outerHTML">Clear</a>`)
	require.NotContains(t, part, "<h1>")
	_, body = b.get("/@pat/racks/review")
	require.Contains(t, body, `<a href="/@pat/racks/review?open=notes" aria-expanded="false" hx-target="#rack" hx-swap="outerHTML show:none"><code>notes</code></a>`)
	require.Contains(t, body, `<td data-label="Starting mode">off</td>`)
	require.NotContains(t, body, `id="tools"`, "no connection is open until one is pressed")
	require.Contains(t, body, "Every connection you have is in this rack.")
	require.NotContains(t, body, `commandfor="include"`, "with nothing to include there is no button")

	// Put fail in review. The default rack is as it was.
	fail := gatewaytest.Tool(t, svc, c, "fail")
	id := strconv.FormatInt(fail.ID, 10)
	resp, _ = b.post(in+"/tools/"+id+"/mode", "csrf", csrf, "return", in+"?q=fail", "mode", gateway.ModeDirect, "hash", fail.Hash)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, in+"?q=fail", resp.header.Get("Location"))
	review, err := svc.Rack(ctx, pat.NamespaceID, "review")
	require.NoError(t, err)
	require.True(t, gatewaytest.ToolIn(t, svc, c, review.ID, "fail").Offered())
	require.False(t, gatewaytest.Tool(t, svc, c, "fail").Offered())
	require.True(t, gatewaytest.Tool(t, svc, c, "echo").Offered())
	// Modes posted for a rack that is not there change nothing.
	resp, _ = b.post("/@pat/racks/absent/connections/notes/tools/"+id+"/mode", "csrf", csrf, "mode", gateway.ModeDirect, "hash", fail.Hash)
	require.Equal(t, http.StatusNotFound, resp.code)

	// The starting mode set to direct offers every tool that has no mode
	// of its own. Taking the mode of fail away makes it follow too.
	resp, _ = b.post(in+"/start", "csrf", csrf, "mode", gateway.ModeDirect)
	require.Equal(t, in+"?notice=start-set", resp.header.Get("Location"))
	_, body = b.get(in)
	require.Contains(t, body, "4 in all. Agents given this rack can call 4 <span")
	require.Contains(t, body, `value="inherit" aria-pressed="true" title="Auto: as the connection: direct">`)
	require.Contains(t, body, `id="start-direct" name="mode" value="direct" class="direct" aria-pressed="true" title="Direct">`)
	echo := gatewaytest.ToolIn(t, svc, c, review.ID, "echo")
	echoID := strconv.FormatInt(echo.ID, 10)
	resp, _ = b.post(in+"/tools/"+echoID+"/mode", "csrf", csrf, "mode", gateway.ModeOff, "hash", echo.Hash)
	require.Equal(t, in, resp.header.Get("Location"))
	resp, _ = b.post(in+"/tools/"+id+"/mode", "csrf", csrf, "mode", "inherit", "hash", fail.Hash)
	require.Equal(t, in, resp.header.Get("Location"))
	require.False(t, gatewaytest.ToolIn(t, svc, c, review.ID, "echo").Offered())
	require.True(t, gatewaytest.ToolIn(t, svc, c, review.ID, "fail").Offered())
	_, body = b.get("/@pat/racks/review")
	require.Contains(t, body, `<td data-label="Direct" class="num">3</td>`)

	// Taken out of the rack, none of its tools is offered there, and what
	// was set for them is forgotten. Then back, as the rest of this needs.
	resp, _ = b.post(in+"/remove", "csrf", csrf)
	require.Equal(t, "/@pat/racks/review?notice=excluded", resp.header.Get("Location"))
	resp, _ = b.get(in)
	require.Equal(t, http.StatusNotFound, resp.code)
	require.False(t, gatewaytest.ToolIn(t, svc, c, review.ID, "fail").Offered())
	require.True(t, gatewaytest.Tool(t, svc, c, "echo").Offered(), "the default rack is as it was")
	gatewaytest.Include(t, svc, c, review.ID, gateway.ModeOff)
	gatewaytest.SetModeIn(t, svc, c, review.ID, gateway.ModeDirect, "fail")
	require.Equal(t, gateway.ModeOff, gatewaytest.ToolIn(t, svc, c, review.ID, "echo").Mode, "the mode echo had was forgotten")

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

// Rule: a rack's page opens one of its connections under the connection's
// row, and shows there what the connection's own page in the rack shows.
// Which one is open is in the address, so every press in it comes back to
// the rack's page with it still open.
func TestAConnectionOpensOnItsRacksPage(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	svc := newGateway(t, env)
	base := siteWith(t, env, svc)

	c := gatewaytest.Connect(t, svc, pat.NamespaceID, "notes", mcptest.New(t))
	gatewaytest.SetMode(t, svc, c, gateway.ModeDirect, "echo")
	other := gatewaytest.Connect(t, svc, pat.NamespaceID, "tracker", mcptest.New(t))
	gatewaytest.SetMode(t, svc, other, gateway.ModeOff, "echo")
	fail := gatewaytest.Tool(t, svc, c, "fail")
	id := strconv.FormatInt(fail.ID, 10)

	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)
	rack, open := "/@pat/racks/default", "/@pat/racks/default?open=notes"
	own := "/@pat/racks/default/connections/notes"
	csrf := b.csrf(rack)

	// Closed, each connection is a row whose link opens it.
	resp, body := b.get(rack)
	require.Equal(t, http.StatusOK, resp.code)
	require.Equal(t, 2, strings.Count(body, `<tbody class="fold">`))
	require.Contains(t, body, `<a href="`+open+`" aria-expanded="false" hx-target="#rack" hx-swap="outerHTML show:none"><code>notes</code></a>`)
	require.NotContains(t, body, `id="tools"`)
	require.Contains(t, body, `<dialog class="editor" id="editor"`, "the rule editor is on the page before a row is opened")

	// Open, the row's link closes it, the other row's opens that one
	// instead, and under the row is the connection as the rack has it.
	resp, body = b.get(open)
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, `<a href="`+rack+`" aria-expanded="true" hx-target="#rack" hx-swap="outerHTML show:none"><code>notes</code></a>`)
	require.Contains(t, body, `<a href="/@pat/racks/default?open=tracker" aria-expanded="false"`)
	require.Equal(t, 1, strings.Count(body, `id="tools"`), "one connection is open at a time")
	require.Equal(t, 1, strings.Count(body, `id="tools-rows"`))
	require.Contains(t, body, "4 in all. Agents given this rack can call 1 <span")
	require.Contains(t, body, `<form method="post" action="`+own+`/start" class="choice" role="group" aria-label="Starting mode">`)
	require.Contains(t, body, `<form method="post" action="`+own+`/tools/`+id+`/mode" class="choice" role="group" aria-label="Mode of fail" hx-target="#rack" hx-swap="outerHTML show:none">`)
	require.Contains(t, body, `hx-get="`+own+`/tools/`+id+`/rule" hx-target="#editor-body"`)
	require.Contains(t, body, `<a href="`+own+`">Open <code>notes</code> on a page of its own</a>`)
	require.Contains(t, body, `action="`+own+`/remove"`)
	require.Equal(t, 6, strings.Count(body, `<input type="hidden" name="return" value="`+open+`">`), "the starting mode, each of four tools, and the form that ends a raise")
	require.Contains(t, body, `<tr class="more">`)
	requireNothingInline(t, open, body)
	explanations(t, open, body)

	// Its filter and pager stay on the rack's page and keep the row open.
	require.Contains(t, body, `<form method="get" action="`+rack+`" class="filters" hx-get="`+rack+`"`)
	require.Contains(t, body, `<input type="hidden" name="open" value="notes">`)
	resp, part := b.htmx("tools-rows").get(open + "&state=direct")
	require.Equal(t, http.StatusOK, resp.code)
	require.True(t, strings.HasPrefix(strings.TrimSpace(part), `<div id="tools">`), part[:min(len(part), 120)])
	require.Contains(t, part, `<span class="count" id="tools-count">1</span>`)
	require.Contains(t, part, `<a href="`+open+`" hx-target="#tools" hx-select="unset" hx-select-oob="unset" hx-swap="outerHTML">Clear</a>`)
	require.Contains(t, part, `<input type="hidden" name="return" value="/@pat/racks/default?open=notes&amp;state=direct">`)
	require.NotContains(t, part, `class="fold"`)

	// A press on a tool's mode comes back to the rack's page, open, and
	// htmx is given everything a mode can change: the counts in the row
	// and what the rack offers with the list.
	resp, _ = b.post(own+"/tools/"+id+"/mode", "csrf", csrf, "hash", fail.Hash, "mode", gateway.ModeDraft, "return", open)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, open, resp.header.Get("Location"))
	resp, part = b.htmx("rack").get(open)
	require.Equal(t, http.StatusOK, resp.code)
	require.True(t, strings.HasPrefix(strings.TrimSpace(part), `<div id="rack">`), part[:min(len(part), 120)])
	require.NotContains(t, part, "<h1>")
	require.NotContains(t, part, "<dialog class=\"editor\"", "the dialogs stay as they are")
	require.Contains(t, part, `<td data-label="Draft" class="num">1</td>`)
	require.Contains(t, part, `value="draft" class="draft" aria-pressed="true"`)

	// A raise and its end, the starting mode, and a press that is refused
	// all come back to it too.
	resp, _ = b.post(own+"/raise", "csrf", csrf, "tool", "notes__fail", "for", "30", "return", open)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, open+"&notice=raised", resp.header.Get("Location"))
	_, body = b.get(open)
	require.Contains(t, body, `<button type="submit" form="f-lower" name="tool" value="notes__fail" class="button quiet">End</button>`)
	resp, _ = b.post(own+"/lower", "csrf", csrf, "tool", "notes__fail", "return", open)
	require.Equal(t, open+"&notice=lowered", resp.header.Get("Location"))
	resp, _ = b.post(own+"/start", "csrf", csrf, "mode", gateway.ModeOff, "return", open)
	require.Equal(t, open+"&notice=start-set", resp.header.Get("Location"))
	resp, body = b.post(own+"/tools/"+id+"/mode", "csrf", csrf, "hash", "stale", "mode", gateway.ModeDirect, "return", open)
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "The tool changed while you were looking")
	require.Contains(t, body, `<a href="`+rack+`" aria-expanded="true"`, "refused, the rack's page is shown again with the row open")

	// Rule: a return that is not this rack's page with this connection
	// open is not followed.
	for _, bad := range []string{"https://example.com/", "/@pat/racks/default?open=tracker", "/@pat/racks/other?open=notes", "/@pat/racks/default"} {
		resp, _ = b.post(own+"/start", "csrf", csrf, "mode", gateway.ModeOff, "return", bad)
		require.Equal(t, own+"?notice=start-set", resp.header.Get("Location"), bad)
	}

	// A connection the rack does not include, or that is not there, opens
	// nothing: the page is not found. Taken out of the rack from the open
	// row, the rack's page is where it leads.
	resp, _ = b.get("/@pat/racks/default?open=absent")
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, _ = b.post("/@pat/racks", "csrf", csrf, "name", "review")
	require.Equal(t, http.StatusSeeOther, resp.code)
	resp, _ = b.get("/@pat/racks/review?open=notes")
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, _ = b.post(own+"/remove", "csrf", csrf)
	require.Equal(t, rack+"?notice=excluded", resp.header.Get("Location"))
}
