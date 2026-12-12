package ui_test

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// Rule: everything a server says about a tool is on the tool's own page,
// and under the tool's row in every list of tools, where it is asked for
// when the row is opened. All of it is the server's text, and is shown as
// text.
func TestWhatAServerSaysAboutAToolIsShownAsText(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	env.User(t, "sam", false)
	svc := newGateway(t, env)
	base := siteWith(t, env, svc)

	yes := true
	upstream := mcptest.New(t)
	upstream.Describe(&mcp.Tool{
		Name: "wipe", Title: "Wipe <b>notes</b>", Description: "Removes notes. <script>alert(1)</script>",
		InputSchema: map[string]any{
			"type": "object", "required": []any{"where"},
			"properties": map[string]any{
				"where": map[string]any{"type": "string", "description": "Which <i>folder</i>.", "enum": []any{"inbox", "<img src=x>"}},
				"dry":   map[string]any{"type": []any{"boolean", "null"}, "default": false},
			},
		},
		OutputSchema: map[string]any{"type": "object", "required": []any{"removed"}, "properties": map[string]any{"removed": map[string]any{"type": "integer"}}},
		Annotations:  &mcp.ToolAnnotations{DestructiveHint: &yes, IdempotentHint: true, OpenWorldHint: &yes},
	})
	c := gatewaytest.Connect(t, svc, pat.NamespaceID, "notes", upstream)
	gatewaytest.SetMode(t, svc, c, gateway.ModeDirect, "echo")
	wipe, echo := gatewaytest.Tool(t, svc, c, "wipe"), gatewaytest.Tool(t, svc, c, "echo")
	at := "/@pat/connections/notes/tools/" + strconv.FormatInt(wipe.ID, 10)
	row := `<details hx-get="` + at + `" hx-trigger="toggle once" hx-target="#tool--` + strconv.FormatInt(wipe.ID, 10) + `" hx-swap="innerHTML">`

	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)

	// The page.
	resp, body := b.get(at)
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, `<a href="/@pat/connections" aria-current="true">Connections</a>`)
	require.Contains(t, body, `<p class="crumbs"><a href="/@pat/connections/notes">notes</a></p>`)
	require.Contains(t, body, `<h1>wipe</h1>`)
	require.Contains(t, body, `<p><strong>Wipe &lt;b&gt;notes&lt;/b&gt;</strong></p>`)
	require.Contains(t, body, `Removes notes. &lt;script&gt;alert(1)&lt;/script&gt;`)
	require.Contains(t, body, `<span class="state">says it may delete or overwrite</span>`)
	require.Contains(t, body, `<span class="state">says repeating a call changes nothing more</span>`)
	require.Contains(t, body, `<span class="state">says it reaches outside its own system</span>`)
	require.NotContains(t, body, "says it only reads")
	require.Contains(t, body, `<th scope="row" data-label="Field"><code>where</code></th>`)
	require.Contains(t, body, `<td data-label="Sent">required</td>`)
	require.Contains(t, body, `Which &lt;i&gt;folder&lt;/i&gt;. One of <code>&#34;inbox&#34;</code>, <code>&#34;&lt;img src=x&gt;&#34;</code>.`)
	require.Contains(t, body, `<td data-label="Kind">boolean | null</td>`)
	require.Contains(t, body, `Starts as <code>false</code>.`)
	require.Contains(t, body, `<th scope="row" data-label="Field"><code>removed</code></th>`)
	require.Contains(t, body, `<td data-label="Returned">always</td>`)
	require.Contains(t, body, `<summary>Raw schema</summary>`)
	require.NotContains(t, body, "<script>alert", "nothing a server sent is markup")
	require.NotContains(t, body, "<img src=x>")
	require.NotContains(t, body, "<b>notes</b>")
	requireNothingInline(t, at, body)
	explanations(t, at, body)

	// A tool whose server says nothing more says so.
	_, body = b.get("/@pat/connections/notes/tools/" + strconv.FormatInt(echo.ID, 10))
	require.Contains(t, body, "The server says nothing about what a call does.")
	require.Contains(t, body, "The server sent no schema of what it returns.")
	require.NotContains(t, body, `class="state"`)

	// Rule: asked for by a list, it is the details alone, whichever row
	// asks: the id of the element they go in names the part and the row.
	resp, part := b.htmx("tool--" + strconv.FormatInt(wipe.ID, 10)).get(at)
	require.Equal(t, http.StatusOK, resp.code)
	require.True(t, strings.HasPrefix(strings.TrimSpace(part), `<p><strong>Wipe`), part[:min(len(part), 200)])
	require.NotContains(t, part, "<h1>")
	require.NotContains(t, part, ` id="`, "a part a page has many times has no id of its own")
	require.Contains(t, part, `<summary>Raw schema</summary>`)

	// Every list of tools has the row that opens it, with a link for a
	// browser without scripts.
	_, body = b.get("/@pat/connections/notes")
	require.Contains(t, body, row)
	require.Contains(t, body, `<a href="`+at+`">Everything the server says about <code>wipe</code></a>`)
	require.Equal(t, 5, strings.Count(body, `<tr class="more">`))
	_, body = b.get("/@pat/racks/default/connections/notes")
	require.Contains(t, body, row)
	require.Equal(t, 5, strings.Count(body, `<tr class="more">`))

	// A tool that is not there, one of another connection, and another
	// person's are not found.
	for _, path := range []string{"/@pat/connections/notes/tools/0", "/@pat/connections/notes/tools/x", "/@pat/connections/notes/tools/999999", "/@pat/connections/absent/tools/" + strconv.FormatInt(wipe.ID, 10)} {
		resp, _ = b.get(path)
		require.Equal(t, http.StatusNotFound, resp.code, path)
	}
	other := newBrowser(t, base)
	other.signIn("sam", authtest.Password)
	resp, _ = other.get(at)
	require.Equal(t, http.StatusNotFound, resp.code)
}
