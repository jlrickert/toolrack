package api_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// Rule: over MCP an agent is offered toolrack's own tools beside its
// rack's, each with a schema, and writes a draft with them. A draft tool is
// listed and is not run by a call. Over REST a program reads the draft,
// sends it back and applies it, and the agent reads how it went. The
// agent's own token, which was not let manage, applies nothing.
func TestAnAgentDraftsOverMCPAndAProgramAppliesOverREST(t *testing.T) {
	env, server := restServer(t)
	ctx := t.Context()
	pat := env.User(t, "pat", false)
	secret, _ := env.CLISignIn(t, pat.ID, "laptop")
	cli := as(server, secret)
	token, _, err := env.Auth.CreateToken(ctx, pat.ID, "agent", time.Hour)
	require.NoError(t, err)

	upstream := mcptest.New(t)
	_, err = cli.AddConnection(ctx, "", api.NewConnection{Name: "test", Address: upstream.URL})
	require.NoError(t, err)
	require.NoError(t, cli.IncludeConnection(ctx, "", "", "test", "draft"))

	session := agent(t, server, token)
	list, err := session.ListTools(ctx, nil)
	require.NoError(t, err)
	own := map[string]bool{}
	for _, tool := range list.Tools {
		if gateway.IsBuiltin(tool.Name) {
			own[tool.Name] = true
			require.NotEmpty(t, tool.Description, tool.Name)
			schema, err := json.Marshal(tool.InputSchema)
			require.NoError(t, err)
			require.Contains(t, string(schema), `"type":"object"`, tool.Name)
		}
	}
	require.Len(t, own, len(gateway.Builtins()))
	require.Contains(t, toolNames(t, session), "test__echo")

	call := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		out, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		require.NoError(t, err, name)
		return gatewaytest.Text(t, out), out.IsError
	}
	text, failed := call("test__echo", map[string]any{"text": "hi"})
	require.True(t, failed)
	require.Contains(t, text, "toolrack__draft_add_step")
	require.Empty(t, upstream.Calls())

	text, failed = call("toolrack__draft_open", map[string]any{"title": "Say hi", "summary": "One call."})
	require.False(t, failed, text)
	var made struct {
		Draft int64 `json:"draft"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &made))
	for _, word := range []string{"hi", "there"} {
		text, failed = call("toolrack__draft_add_step", map[string]any{"draft": made.Draft, "tool": "test__echo", "arguments": map[string]any{"text": word}})
		require.False(t, failed, text)
	}
	_, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "toolrack__draft_apply", Arguments: map[string]any{"draft": made.Draft}})
	require.Error(t, err, "there is no such tool")

	// The person's program sees it, among the namespace's drafts.
	drafts, err := cli.Drafts(ctx, "", api.DraftFilter{State: "open"})
	require.NoError(t, err)
	require.Equal(t, 1, drafts.Total)
	require.Equal(t, "Say hi", drafts.Drafts[0].Title)
	require.Equal(t, "agent", drafts.Drafts[0].Credential)
	detail, err := cli.Draft(ctx, "", made.Draft)
	require.NoError(t, err)
	require.Len(t, detail.Steps, 2)
	require.Equal(t, "test__echo", detail.Steps[0].Tool)
	require.JSONEq(t, `{"text":"hi"}`, string(detail.Steps[0].Arguments))
	require.Equal(t, "draft", detail.Steps[0].Mode)

	// The agent's token reads, and decides nothing.
	asAgent := as(server, token)
	_, err = asAgent.Draft(ctx, "", made.Draft)
	require.NoError(t, err)
	require.Error(t, asAgent.ApplyDraft(ctx, "", made.Draft, detail.Draft.Version, []int64{detail.Steps[0].ID}))
	require.Error(t, asAgent.NoteDraft(ctx, "", made.Draft, "run it"))
	require.Error(t, asAgent.DiscardDraft(ctx, "", made.Draft))

	require.NoError(t, cli.NoteDraft(ctx, "", made.Draft, "Only the first."))
	text, failed = call("toolrack__draft_read", map[string]any{"draft": made.Draft})
	require.False(t, failed)
	require.Contains(t, text, "Only the first.")

	// A version that was not the one read is refused, and nothing runs.
	require.Error(t, cli.ApplyDraft(ctx, "", made.Draft, detail.Draft.Version+1, []int64{detail.Steps[0].ID}))
	require.Error(t, cli.ApplyDraft(ctx, "", made.Draft, detail.Draft.Version, nil), "no step named")
	require.Empty(t, upstream.Calls())
	require.NoError(t, cli.ApplyDraft(ctx, "", made.Draft, detail.Draft.Version, []int64{detail.Steps[0].ID}))
	require.Eventually(t, func() bool {
		detail, err = cli.Draft(ctx, "", made.Draft)
		require.NoError(t, err)
		return detail.Draft.State == "applied"
	}, 10*time.Second, 5*time.Millisecond)
	require.Equal(t, "ok", detail.Steps[0].State)
	require.Contains(t, string(detail.Steps[0].Result), "hi")
	require.Equal(t, "skipped", detail.Steps[1].State)
	require.Len(t, upstream.Calls(), 1)

	calls, err := cli.Calls(ctx, "", api.CallFilter{})
	require.NoError(t, err)
	require.Equal(t, made.Draft, calls.Calls[0].Draft)
	require.Equal(t, "ok", calls.Calls[0].Outcome)
	require.Equal(t, "drafted", calls.Calls[1].Outcome)

	text, failed = call("toolrack__draft_read", map[string]any{"draft": made.Draft})
	require.False(t, failed)
	require.Contains(t, text, `"state":"applied"`)
	require.Error(t, cli.DiscardDraft(ctx, "", made.Draft), "what is applied stays")
}
