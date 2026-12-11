package cli_test

import (
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/cli"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// Rule: a person raises a draft tool from the terminal, for the rack an
// agent started there is given or the one they name, lists what is raised,
// and ends it. The agent's next call runs, with nothing restarted. A token
// made for an agent raises nothing.
func TestRaiseListAndLowerFromTheTerminal(t *testing.T) {
	site := newSite(t, true)
	env, gw, lib, srv := site.env, site.gw, site.lib, site.srv

	ctx := t.Context()
	pat := env.User(t, "pat", false)
	secret, _ := env.CLISignIn(t, pat.ID, "laptop")
	c := gatewaytest.Connect(t, gw, pat.NamespaceID, "test", mcptest.New(t))
	review, err := gw.CreateRack(ctx, pat.NamespaceID, "review")
	require.NoError(t, err)
	gatewaytest.SetMode(t, gw, c, gateway.ModeDirect, "echo")
	gatewaytest.SetModeIn(t, gw, c, review.ID, gateway.ModeDraft, "echo")

	h := newHarness(t, "1.0.0")
	require.NoError(t, h.rt.Set(cli.EnvServer, srv.URL))
	require.NoError(t, h.rt.Set(cli.EnvToken, secret))
	require.NoError(t, h.rt.Set(cli.EnvRack, "review"))
	session := agentOver(t, h)
	call := func() string {
		t.Helper()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "test__echo", Arguments: map[string]any{"text": "hi"}})
		require.NoError(t, err)
		return res.Content[0].(*mcp.TextContent).Text
	}
	require.Contains(t, call(), "needs a draft")

	out, _, err := h.run("raises")
	require.NoError(t, err)
	require.Equal(t, "Nothing is raised in the rack review.\n", out)

	// What cannot be raised is said in the server's words.
	_, _, err = h.run("raise", "test__echo", "--for", "9h")
	require.ErrorContains(t, err, "from one minute to 8 hours")
	_, _, err = h.run("raise", "test__hang")
	require.ErrorContains(t, err, "test__hang is not offered in this rack")
	_, _, err = h.run("raise", "test__echo", "--rack", "@pat/review")
	require.ErrorContains(t, err, "name the rack alone")
	_, _, err = h.run("raise")
	require.Error(t, err)

	// Raised, in the rack the agent here is given: its next call runs.
	out, _, err = h.run("raise", "test__echo", "--for", "10m")
	require.NoError(t, err)
	require.Contains(t, out, "Raised in the rack review:\n  test__echo  until ")
	require.JSONEq(t, `{"text":"hi"}`, call(), "the call ran")
	out, _, err = h.run("raises", "--rack", "review")
	require.NoError(t, err)
	require.Contains(t, out, "test__echo  until ")
	out, _, err = h.run("raises", "--rack", "default")
	require.NoError(t, err)
	require.Equal(t, "Nothing is raised in the rack default.\n", out)

	// Lowered by name, and then there is nothing to end.
	_, _, err = h.run("lower")
	require.ErrorContains(t, err, "--all")
	_, _, err = h.run("lower", "test__echo", "--all")
	require.ErrorContains(t, err, "--all")
	out, _, err = h.run("lower", "test__echo")
	require.NoError(t, err)
	require.Equal(t, "Ended 1 raise in the rack review.\n", out)
	require.Contains(t, call(), "needs a draft")
	out, _, err = h.run("lower", "--all")
	require.NoError(t, err)
	require.Equal(t, "Ended 0 raises in the rack review.\n", out)

	// With a token made for an agent, nothing is raised.
	person, err := lib.Authenticate(ctx, secret)
	require.NoError(t, err)
	token, _, err := lib.CreateToken(ctx, person, core.NewToken{Name: "agent", Rack: "review"})
	require.NoError(t, err)
	require.NoError(t, h.rt.Set(cli.EnvToken, token))
	_, _, err = h.run("raise", "test__echo")
	require.Error(t, err)
	_, _, err = h.run("lower", "--all")
	require.Error(t, err)
	require.NoError(t, h.rt.Set(cli.EnvToken, secret))
	out, _, err = h.run("raises")
	require.NoError(t, err)
	require.Equal(t, "Nothing is raised in the rack review.\n", out)
}

// Rule: a server that knows no raises is told so by name, not by a bare
// refusal.
func TestRaiseNeedsAServerThatOffersIt(t *testing.T) {
	r := chi.NewRouter()
	api.Mount(api.ServerInfo{Name: "toolrack", Version: "0.2.0", Capabilities: []string{api.CapTokens, api.CapGateway, api.CapRacks}})(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	h := newHarness(t, "1.0.0")
	require.NoError(t, h.rt.Set(cli.EnvServer, srv.URL))
	require.NoError(t, h.rt.Set(cli.EnvToken, "trc_anything"))
	_, _, err := h.run("raise", "notes__write")
	require.ErrorContains(t, err, `does not offer "raises"`)
}
