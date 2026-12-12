package ui_test

import (
	"encoding/json"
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

// Rule: a tool's rule is written in the editor of its connection's page in
// a rack. What is typed is kept as the person's working copy, with why it
// cannot be submitted yet, and is there in another browser. Submitting a
// rule that can be used makes the tool's next version and changes nothing a
// call meets; a rule that cannot be used is refused in words with what was
// typed. Using a version sets the tool to custom at once, and pressing
// Custom afterwards returns to the newest. A rule is shown as text.
func TestARuleIsWrittenSubmittedAndPutToUseInTheEditor(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	svc := newGateway(t, env)
	base := siteWith(t, env, svc)
	ctx := t.Context()
	upstream := mcptest.New(t)
	c := gatewaytest.Connect(t, svc, pat.NamespaceID, "notes", upstream)
	gatewaytest.Include(t, svc, c, 0, gateway.ModeOff)
	echo := gatewaytest.Tool(t, svc, c, "echo")
	id := strconv.FormatInt(echo.ID, 10)
	page := "/@pat/racks/default/connections/notes"
	at := page + "/tools/" + id

	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)
	resp, body := b.get(page)
	require.Equal(t, http.StatusOK, resp.code)
	requireNothingInline(t, page, body)
	// The buttons only set a mode. With no rule to be set to, Custom cannot
	// be pressed and says why, and Rule is what opens the editor.
	require.Contains(t, body, `<button type="button" id="mode-`+id+`-custom" name="mode" value="custom" aria-pressed="false" aria-disabled="true" title="Custom: write a rule first, with Rule">`)
	require.Contains(t, body, `<button type="button" class="button quiet" command="show-modal" commandfor="editor" hx-get="`+at+`/rule" hx-target="#editor-body" hx-swap="innerHTML">Rule<span class="visually-hidden"> of echo</span></button>`)
	require.NotContains(t, body, "Edit the rule")
	require.Contains(t, body, `<dialog class="editor" id="editor"`)
	// A connection does not start at custom.
	resp, _ = b.post(page+"/start", "csrf", b.csrf(page), "mode", "custom")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	csrf := b.csrf(page)
	// Nor is a tool set to custom before a rule was submitted for it.
	resp, body = b.post(at+"/mode", "csrf", csrf, "mode", "custom", "hash", echo.Hash)
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "That version of the rule is not there.")

	// The editor, as the dialog loads it and as a page of its own.
	resp, part := b.htmx("editor-body").get(at + "/rule")
	require.Equal(t, http.StatusOK, resp.code)
	require.NotContains(t, part, "<h1>")
	require.Contains(t, part, "Rule of <code>echo</code>")
	require.Contains(t, part, "No rule was submitted for this tool yet.")
	require.Contains(t, part, "How to write a rule")
	require.Contains(t, part, "<code>args.text</code>", "the tool's own arguments are listed")
	// The tool's reference is under the box: what the server says of it,
	// and its whole schema to open.
	require.Contains(t, part, "What <code>echo</code> takes")
	require.Contains(t, part, "<p>Returns what it is given.</p>")
	require.Contains(t, part, `<summary>Full schema</summary>`)
	require.Contains(t, part, "&#34;properties&#34;: {\n")
	require.Less(t, strings.Index(part, "What <code>echo</code> takes"), strings.Index(part, "How to write a rule"), "the tool's reference is beside the box, before the help")
	require.Contains(t, part, `id="rule-submit" disabled title="Write a rule first.">Submit as a version</button>`, "an empty box cannot be submitted")
	resp, body = b.get(at + "/rule")
	require.Equal(t, http.StatusOK, resp.code)
	requireNothingInline(t, at+"/rule", body)
	require.Contains(t, body, "<h1>Rule of echo</h1>")

	// What is typed is kept, with how it stands, and nothing is in use.
	typed := `string("<b>")`
	resp, part = b.htmx("rule-check").post(at+"/rule/edit", "csrf", csrf, "rule", typed)
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, part, `<span class="state warn">Kept as your working copy. It cannot be submitted yet: A rule has to be true or false`)
	require.NotContains(t, part, "<textarea")
	require.Contains(t, part, `id="rule-submit" hx-swap-oob="true" disabled title="The rule cannot be used as it is.`, "the button comes with the line, and cannot be pressed")
	other := newBrowser(t, base)
	other.signIn("pat", authtest.Password)
	_, body = other.get(at + "/rule")
	require.Contains(t, body, `string(&#34;&lt;b&gt;&#34;)</textarea>`, "the working copy is there in another browser")
	require.NotContains(t, body, `"<b>"`)
	require.Contains(t, body, "Discard the working copy")
	require.Equal(t, gateway.ModeOff, gatewaytest.Tool(t, svc, c, "echo").Mode)

	// Submitting what cannot be used is refused, as it was typed.
	resp, body = b.post(at+"/rule/submit", "csrf", csrf, "rule", typed)
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, `role="alert"`)
	require.Contains(t, body, `string(&#34;&lt;b&gt;&#34;)</textarea>`)
	resp, body = b.post(at+"/rule/submit", "csrf", csrf, "rule", "")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "Write a rule")

	// Tidy writes a rule in the standard layout and keeps that. What
	// cannot be tidied stays in the box as it was typed, with why: a rule
	// that cannot be used, and one whose comment would be lost.
	resp, _ = b.post(at+"/rule/tidy", "csrf", csrf, "rule", `args.text=="a"&&true`)
	require.Equal(t, http.StatusSeeOther, resp.code)
	_, body = b.get(at + "/rule")
	require.Contains(t, body, `args.text == &#34;a&#34; &amp;&amp; true</textarea>`)
	require.Contains(t, body, `id="rule-submit">Submit as a version</button>`)
	require.Contains(t, body, `formaction="`+at+`/rule/tidy" hx-post="`+at+`/rule/tidy"`)
	resp, body = b.post(at+"/rule/tidy", "csrf", csrf, "rule", "args.text==\"a\" // first")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "Tidying would drop the comment")
	require.Contains(t, body, `args.text==&#34;a&#34; // first</textarea>`)
	resp, body = b.post(at+"/rule/tidy", "csrf", csrf, "rule", `args.text ==`)
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, `args.text ==</textarea>`)
	resp, _ = b.post(at+"/rule/tidy", "rule", `true`)
	require.Equal(t, http.StatusForbidden, resp.code)

	// A rule that can be used can be submitted, and the button says so. One
	// that reads an argument the tool does not list is warned about and
	// not stopped.
	_, part = b.htmx("rule-check").post(at+"/rule/edit", "csrf", csrf, "rule", `args.text == "a"`)
	require.Contains(t, part, `id="rule-submit" hx-swap-oob="true">Submit as a version</button>`)
	require.NotContains(t, part, "does not list")
	// It becomes version 1. No call reads it yet.
	rule := `args.environment == "devel"`
	_, part = b.htmx("rule-check").post(at+"/rule/edit", "csrf", csrf, "rule", rule)
	require.Contains(t, part, `<span class="state ok">Kept as your working copy. This rule can be submitted.</span>`)
	require.Contains(t, part, `<span class="state warn">The tool does not list an argument named environment.`)
	require.Contains(t, part, `id="rule-submit" hx-swap-oob="true">Submit as a version</button>`)
	resp, _ = b.post(at+"/rule/submit", "csrf", csrf, "rule", rule)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, at+"/rule", resp.header.Get("Location"))
	_, body = b.get(at + "/rule")
	require.Contains(t, body, `<th scope="row">1</th>`)
	require.Contains(t, body, "by pat")
	require.Contains(t, body, "The tool is not custom now, so no call reads any of these.")
	require.NotContains(t, body, "Discard the working copy", "submitting takes the working copy away")
	require.Equal(t, gateway.ModeOff, gatewaytest.Tool(t, svc, c, "echo").Mode)

	// Using it sets the tool to custom at once, and the list behind the
	// editor is told to read itself again.
	resp, _ = b.post(at+"/mode", "csrf", csrf, "mode", "custom", "version", "1", "after", "rule", "hash", echo.Hash)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, at+"/rule?changed=1", resp.header.Get("Location"))
	resp, part = b.htmx("editor-body").get(at + "/rule?changed=1")
	require.Equal(t, "tools-changed", resp.header.Get("HX-Trigger"))
	require.Contains(t, part, `<span class="state ok">in use</span>`)
	saved := gatewaytest.Tool(t, svc, c, "echo")
	require.Equal(t, gateway.ModeCustom, saved.Mode)
	require.Equal(t, rule, saved.Rule)
	require.Equal(t, 1, saved.RuleN)
	_, body = b.get(page)
	require.Contains(t, body, `<button type="submit" id="mode-`+id+`-custom" name="mode" value="custom" aria-pressed="true" title="Custom: its rule decides call by call">`)
	require.Contains(t, body, `<p class="rule" title="args.environment == &#34;devel&#34;"><code>args.environment == &#34;devel&#34;</code>`)
	require.Contains(t, body, "For 1 custom, a rule decides call by call.")
	_, body = b.get(page + "?state=custom")
	require.Contains(t, body, `<code>echo</code>`)
	require.NotContains(t, body, `<code>fail</code>`)
	_, body = b.get("/@pat/racks/default")
	require.Contains(t, body, `<td data-label="Custom" class="num">1</td>`)

	// The rule decides, call by call.
	by := gateway.Caller{UserID: pat.ID}
	res, err := svc.Call(ctx, pat.NamespaceID, 0, by, "notes__echo", json.RawMessage(`{"environment":"devel"}`))
	require.NoError(t, err)
	require.False(t, res.IsError)
	res, err = svc.Call(ctx, pat.NamespaceID, 0, by, "notes__echo", json.RawMessage(`{"environment":"production"}`))
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Len(t, upstream.Calls(), 1)
	_, body = b.get("/@pat/calls?outcome=drafted")
	require.Contains(t, body, "not run: it needs a draft")

	// A second version is submitted and the first stays in use until the
	// second is used.
	resp, _ = b.post(at+"/rule/submit", "csrf", csrf, "rule", `args.environment == "test"`)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, rule, gatewaytest.Tool(t, svc, c, "echo").Rule)
	_, body = b.get(at + "/rule")
	require.Contains(t, body, `id="use-2" name="version" value="2"`)
	require.NotContains(t, body, `id="use-1"`)

	// Another mode forgets which rule a call reads and keeps the versions:
	// pressing Custom returns to the newest.
	resp, _ = b.post(at+"/mode", "csrf", csrf, "mode", "direct", "hash", echo.Hash)
	require.Equal(t, http.StatusSeeOther, resp.code)
	saved = gatewaytest.Tool(t, svc, c, "echo")
	require.Equal(t, gateway.ModeDirect, saved.Mode)
	require.Empty(t, saved.Rule)
	resp, _ = b.post(at+"/mode", "csrf", csrf, "mode", "custom", "hash", echo.Hash)
	require.Equal(t, http.StatusSeeOther, resp.code)
	saved = gatewaytest.Tool(t, svc, c, "echo")
	require.Equal(t, gateway.ModeCustom, saved.Mode)
	require.Equal(t, `args.environment == "test"`, saved.Rule)
	require.Equal(t, 2, saved.RuleN)

	// A version that is not there is refused in the editor.
	resp, body = b.post(at+"/mode", "csrf", csrf, "mode", "custom", "version", "9", "after", "rule", "hash", echo.Hash)
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "That version of the rule is not there.")
}

// Rule: what a server says of its tool is shown in the editor as text. A
// description with markup in it stays what was written, and runs nothing.
func TestTheEditorShowsAToolsOwnWordsAsText(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	svc := newGateway(t, env)
	base := siteWith(t, env, svc)
	upstream := mcptest.New(t)
	upstream.SetTool("mark", `<script>alert(1)</script> and <b>bold</b>`)
	c := gatewaytest.Connect(t, svc, pat.NamespaceID, "notes", upstream)
	gatewaytest.Include(t, svc, c, 0, gateway.ModeOff)
	mark := gatewaytest.Tool(t, svc, c, "mark")
	at := "/@pat/racks/default/connections/notes/tools/" + strconv.FormatInt(mark.ID, 10) + "/rule"

	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)
	resp, body := b.get(at)
	require.Equal(t, http.StatusOK, resp.code)
	requireNothingInline(t, at, body)
	require.Contains(t, body, "<p>&lt;script&gt;alert(1)&lt;/script&gt; and &lt;b&gt;bold&lt;/b&gt;</p>")
	require.NotContains(t, body, "<script>alert(1)")
	require.Contains(t, body, `<summary>Full schema</summary>`)
}
