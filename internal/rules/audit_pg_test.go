package rules_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// Rule: those who run a shared namespace see every call made through it:
// who it was made for, with which credential, through which rack, which
// tool and how it ended. They can read one person's calls alone, and the
// record keeps naming somebody who has left. A member is shown none of
// it, their own calls included. Nothing a person does in their own
// namespace is in a shared namespace's record, and nobody else reads it.
func TestThoseWhoRunANamespaceSeeWhoMadeEachCall(t *testing.T) {
	w := newTeam(t)
	ctx := t.Context()
	w.env.User(t, "mel", false)
	sam := w.joins(t, "sam", core.RoleAdministrator)
	mel := w.joins(t, "mel", core.RoleMember)
	opened, err := w.core.Open(ctx, w.pat.actor, "team")
	require.NoError(t, err)
	c := gatewaytest.Connect(t, w.gw, opened.ID, "test", mcptest.New(t))
	gatewaytest.SetMode(t, w.gw, c, gateway.ModeDirect, "echo")
	own := gatewaytest.Connect(t, w.gw, mel.actor.Person.NamespaceID, "mine", mcptest.New(t))
	gatewaytest.SetMode(t, w.gw, own, gateway.ModeDirect, "echo")

	call := func(a core.Actor, rack, tool string) {
		t.Helper()
		served, err := w.core.Serve(ctx, a, rack)
		require.NoError(t, err)
		res, err := w.core.CallTool(ctx, served, tool, json.RawMessage(`{"text":"hi"}`))
		require.NoError(t, err)
		require.False(t, res.IsError, gatewaytest.Text(t, res))
	}
	secret, _, err := w.core.CreateToken(ctx, mel.actor, core.NewToken{Name: "mel's agent", Rack: "@team/default"})
	require.NoError(t, err)
	call(w.program(t, "a member's agent", secret).actor, "", "test__echo")
	call(w.pat.actor, "@team/default", "test__echo")
	// In their own namespace, which is nobody else's to read.
	call(mel.actor, "", "mine__echo")

	type made struct{ by, credential, kind, rack, tool, outcome string }
	list := func(a core.Actor, f core.CallFilter) []made {
		t.Helper()
		view, err := w.core.Calls(ctx, a, "team", f)
		require.NoError(t, err)
		var out []made
		for _, c := range view.Calls {
			out = append(out, made{c.Username, c.Credential, c.CredentialKind, c.Rack, c.Tool, c.Outcome})
		}
		return out
	}
	all := []made{
		{"pat", "", "", "default", "echo", core.OutcomeOK},
		{"mel", "mel's agent", core.CredentialToken, "default", "echo", core.OutcomeOK},
	}
	require.Equal(t, all, list(w.pat.actor, core.CallFilter{}))
	require.Equal(t, all, list(sam.actor, core.CallFilter{}), "an administrator reads it as an owner does")
	require.Equal(t, all[1:], list(w.pat.actor, core.CallFilter{By: "mel"}))
	require.Equal(t, all[1:], list(w.pat.actor, core.CallFilter{By: " Mel "}), "a name is folded as a username is")
	require.Equal(t, all[:1], list(w.pat.actor, core.CallFilter{By: "pat"}))
	require.Empty(t, list(w.pat.actor, core.CallFilter{By: "sam"}), "somebody who made none")
	require.Empty(t, list(w.pat.actor, core.CallFilter{By: "nobody"}), "a name nobody has")

	// The page names each person, with the way to their calls alone.
	page := w.send(ctx, t, w.pat, "GET", "/@team/calls", "", nil)
	require.Equal(t, 200, page.code)
	require.Contains(t, page.body, `<a href="/@team/calls?by=mel" hx-target="#calls" hx-swap="outerHTML"><code>mel</code></a>`)
	require.Contains(t, page.body, "the token mel&#39;s agent")

	// A member is shown none of it, through any door.
	_, err = w.core.Calls(ctx, mel.actor, "team", core.CallFilter{By: "mel"})
	require.ErrorIs(t, err, core.ErrRefused)
	require.Equal(t, 403, w.send(ctx, t, mel, "GET", "/api/v1/namespaces/team/calls?by=mel", "", nil).code)
	require.Equal(t, 403, w.send(ctx, t, mel, "GET", "/@team/calls", "", nil).code)

	// What a person does in their own namespace is theirs alone.
	theirs, err := w.core.Calls(ctx, mel.actor, core.Own, core.CallFilter{})
	require.NoError(t, err)
	require.Len(t, theirs.Calls, 1)
	require.Equal(t, "mine", theirs.Calls[0].Connection)
	_, err = w.core.Calls(ctx, w.pat.actor, "mel", core.CallFilter{})
	require.ErrorIs(t, err, core.ErrNotFound)

	// The record keeps naming somebody who has left.
	require.NoError(t, w.core.RemoveMember(ctx, w.pat.actor, "team", "mel"))
	require.Equal(t, all, list(w.pat.actor, core.CallFilter{}))
	require.Equal(t, all[1:], list(w.pat.actor, core.CallFilter{By: "mel"}))

	// Over REST, by the same name.
	got := w.send(ctx, t, w.pat, "GET", "/api/v1/namespaces/team/calls?by=mel", "", nil)
	require.Equal(t, 200, got.code, got.body)
	require.Contains(t, got.body, `"username":"mel"`)
	require.NotContains(t, got.body, `"username":"pat"`)
}
