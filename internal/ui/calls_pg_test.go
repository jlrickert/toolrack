package ui_test

import (
	"encoding/json"
	"html"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

var olderLink = regexp.MustCompile(`<a href="([^"]+)" rel="next">Older</a>`)

// Rule: a namespace's calls are listed for whoever may read it, and for
// nobody else: newest first, narrowed by how a call ended and by its tool,
// and paged by where the page before ended. What an agent sent and what a
// tool answered are not kept, so no page shows them.
func TestCallsAreListedForTheirNamespaceFilteredAndPagedByPosition(t *testing.T) {
	env := authtest.New(t)
	pat, sam := env.User(t, "pat", false), env.User(t, "sam", false)
	svc := newGateway(t, env)
	base := siteWith(t, env, svc)
	ctx := t.Context()
	upstream := mcptest.New(t)

	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)
	_, body := b.get("/@pat/calls")
	require.Contains(t, body, "No calls yet.")

	// Pat's agent, with a token, calls echo 52 times and a tool that fails
	// once. Sam's agent calls once, in Sam's own namespace.
	notes := gatewaytest.Connect(t, svc, pat.NamespaceID, "notes", upstream)
	gatewaytest.SetMode(t, svc, notes, gateway.ModeDirect, "echo", "fail")
	_, token, err := env.Auth.CreateToken(ctx, pat.ID, "agent", 0)
	require.NoError(t, err)
	by := gateway.Caller{UserID: pat.ID, TokenID: token.ID}
	for range 52 {
		_, err = svc.Call(ctx, pat.NamespaceID, 0, by, "notes__echo", json.RawMessage(`{"text":"what the agent sent"}`))
		require.NoError(t, err)
	}
	_, err = svc.Call(ctx, pat.NamespaceID, 0, by, "notes__fail", nil)
	require.NoError(t, err)
	theirs := gatewaytest.Connect(t, svc, sam.NamespaceID, "theirs", upstream)
	gatewaytest.SetMode(t, svc, theirs, gateway.ModeDirect, "echo")
	_, err = svc.Call(ctx, sam.NamespaceID, 0, gateway.Caller{UserID: sam.ID}, "theirs__echo", nil)
	require.NoError(t, err)

	// The newest fifty, and the way to the rest.
	resp, body := b.get("/@pat/calls")
	require.Equal(t, http.StatusOK, resp.code)
	require.Equal(t, 50, strings.Count(body, `data-label="Tool"`))
	require.Contains(t, body, `<a href="/@pat/calls" aria-current="page">Calls</a>`)
	require.Contains(t, body, `<a href="/@pat/connections/notes"><code>notes</code></a>`)
	require.Contains(t, body, "the token agent")
	require.Contains(t, body, `<span class="state warn">the tool said it failed</span>`, "the newest call is the one that failed")
	require.NotContains(t, body, "what the agent sent")
	require.NotContains(t, body, "theirs")
	require.NotContains(t, body, ">Newest<")
	requireNothingInline(t, "/@pat/calls", body)
	older := olderLink.FindStringSubmatch(body)
	require.NotNil(t, older)

	// The page after it holds the three that are left, and ends the list.
	rest := html.UnescapeString(older[1])
	require.True(t, strings.HasPrefix(rest, "/@pat/calls?after="), rest)
	_, body = b.get(rest)
	require.Equal(t, 3, strings.Count(body, `data-label="Tool"`))
	require.Contains(t, body, `<a href="/@pat/calls">Newest</a>`)
	require.Contains(t, body, `<span aria-disabled="true">Older</span>`)

	// Narrowed by how a call ended, and by its tool.
	_, body = b.get("/@pat/calls?outcome=tool_error")
	require.Equal(t, 1, strings.Count(body, `data-label="Tool"`))
	require.Contains(t, body, "<code>fail</code>")
	_, body = b.get("/@pat/calls?q=fai")
	require.Equal(t, 1, strings.Count(body, `data-label="Tool"`))
	_, body = b.get("/@pat/calls?q=nothing")
	require.Contains(t, body, "No call matches.")
	// A place that is not one is the newest page.
	_, body = b.get("/@pat/calls?after=nonsense")
	require.Equal(t, 50, strings.Count(body, `data-label="Tool"`))

	// The filter and "Older" replace the list and nothing else.
	_, list := b.htmx("calls").get(rest)
	require.True(t, strings.HasPrefix(strings.TrimSpace(list), `<section class="unit" id="calls">`), "%.80s", list)
	require.Equal(t, 3, strings.Count(list, `data-label="Tool"`))
	require.NotContains(t, list, "<h1>")

	// Once its connection is removed, a call is still listed.
	require.NoError(t, svc.RemoveConnection(ctx, pat.NamespaceID, notes.ID))
	_, body = b.get("/@pat/calls")
	require.Equal(t, 50, strings.Count(body, `data-label="Tool"`))
	require.Contains(t, body, `<span class="state">removed</span>`)
	require.NotContains(t, body, "/@pat/connections/notes")

	// Sam sees Sam's call and none of Pat's, and cannot open Pat's list.
	other := newBrowser(t, base)
	other.signIn("sam", authtest.Password)
	_, body = other.get("/@sam/calls")
	require.Equal(t, 1, strings.Count(body, `data-label="Tool"`))
	require.NotContains(t, body, "notes")
	require.Contains(t, body, `<span class="state">gone</span>`, "Sam's call named no credential")
	resp, _ = other.get("/@pat/calls")
	require.Equal(t, http.StatusNotFound, resp.code)
}
