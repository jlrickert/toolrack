package cli_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/cli"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// watchedAgent is agentOver for an agent that says when it is told its
// tools changed.
func watchedAgent(t *testing.T, h *harness) (*mcp.ClientSession, <-chan struct{}) {
	t.Helper()
	changed := make(chan struct{}, 8)
	session, err := connectAgent(t, h, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { changed <- struct{}{} },
	})
	require.NoError(t, err)
	return session, changed
}

// Rule: `toolrack use`, run by a person, pins a rack for a directory on an
// access token the server made for that rack, and `toolrack mcp` there runs
// on it. A running agent is told when the pin changes and is given the new
// rack. A pin whose token has ended serves nothing and never falls back to
// the sign-in. One pin holds one token.
func TestUsePinsARackOnATokenOfItsOwn(t *testing.T) {
	site := newSite(t, true)
	env, gw, srv := site.env, site.gw, site.srv

	ctx := t.Context()
	pat := env.User(t, "pat", false)
	secret, _ := env.CLISignIn(t, pat.ID, "laptop")
	c := gatewaytest.Connect(t, gw, pat.NamespaceID, "test", mcptest.New(t))
	review, err := gw.CreateRack(ctx, pat.NamespaceID, "review")
	require.NoError(t, err)
	gatewaytest.SetMode(t, gw, c, gateway.ModeDirect, "echo")
	gatewaytest.SetModeIn(t, gw, c, review.ID, gateway.ModeDirect, "fail")

	h := newHarness(t, "1.0.0")
	h.opts.WatchInterval = 20 * time.Millisecond
	require.NoError(t, h.rt.Set(cli.EnvServer, srv.URL))
	// The person is signed in on this machine, as `toolrack login` leaves it.
	const state = "/home/tester/.local/state/foldwise/toolrack"
	saved, err := json.Marshal(map[string]any{"server": srv.URL, "servers": map[string]any{srv.URL: map[string]string{"secret": secret, "username": "pat"}}})
	require.NoError(t, err)
	require.NoError(t, h.rt.Mkdir(state, 0o700, true))
	require.NoError(t, h.rt.WriteFile(state+"/credentials.json", saved, 0o600))
	const project = "/home/tester/work/app"
	require.NoError(t, h.rt.Mkdir(project+"/cmd", 0o755, true))
	require.NoError(t, h.rt.Setwd(project))
	tokens := func() []string {
		t.Helper()
		have, err := env.Auth.Tokens(ctx, pat.ID)
		require.NoError(t, err)
		names := []string{}
		for _, token := range have {
			require.False(t, token.Manage, "a pin's token cannot manage")
			names = append(names, token.Name)
		}
		return names
	}

	// Nothing is pinned: the sign-in, and the person's default rack.
	out, _, err := h.run("use")
	require.NoError(t, err)
	require.Contains(t, out, "Nothing is pinned here.")
	session, changed := watchedAgent(t, h)
	require.True(t, session.InitializeResult().Capabilities.Tools.ListChanged, "the agent is told it will hear of changes")
	require.Equal(t, []string{"test__echo"}, offered(t, session))

	// Pinning is a person's, and of one of their own racks that is there.
	agent := *h
	_, _, err = agent.unattended().run("use", "review")
	require.ErrorContains(t, err, "a person at a terminal")
	_, _, err = h.run("use", "@pat/review")
	require.ErrorContains(t, err, "by its name alone")
	_, _, err = h.run("use", "absent")
	require.Error(t, err)
	_, _, err = h.run("use", "review", "--none")
	require.Error(t, err)
	require.Empty(t, tokens(), "nothing was made by a pin that was refused")

	// The person pins a rack. The agent that was running is told, and is
	// given that rack with no restart.
	out, _, err = h.run("use", "review")
	require.NoError(t, err)
	require.Contains(t, out, "Pinned.")
	require.Equal(t, []string{"use: app"}, tokens())
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("the agent was not told its tools changed")
	}
	require.Equal(t, []string{"test__fail"}, offered(t, session))
	// The rack is the token's: nothing the agent sends is served another.
	_, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "test__echo", Arguments: map[string]any{"text": "x"}})
	require.Error(t, err)

	// It holds below the directory too, and the CLI says where it is from.
	require.NoError(t, h.rt.Setwd(project+"/cmd"))
	out, _, err = h.run("whoami")
	require.NoError(t, err)
	require.Contains(t, out, "rack:     review (pinned with `toolrack use`, for "+project+")")
	out, _, err = h.run("use")
	require.NoError(t, err)
	require.Contains(t, out, project+" is pinned to the rack review.")
	require.Equal(t, []string{"test__fail"}, offered(t, agentOver(t, h)))
	require.NoError(t, h.rt.Setwd(project))

	// Pinning again replaces the pin and ends the token before it.
	_, _, err = h.run("use", "default")
	require.NoError(t, err)
	require.Equal(t, []string{"use: app"}, tokens())
	<-changed
	require.Equal(t, []string{"test__echo"}, offered(t, session))
	_, _, err = h.run("use", "review")
	require.NoError(t, err)
	<-changed
	require.Equal(t, []string{"test__fail"}, offered(t, session))

	// The pin's token ends, on the account page or with its rack: nothing
	// is served, the agent is told what to run, and the sign-in is not used
	// in its place.
	have, err := env.Auth.Tokens(ctx, pat.ID)
	require.NoError(t, err)
	require.Len(t, have, 1)
	require.NoError(t, env.Auth.RevokeToken(ctx, pat.ID, have[0].ID))
	_, err = session.ListTools(ctx, nil)
	require.ErrorContains(t, err, "toolrack use")
	_, err = startAgent(t, h)
	require.ErrorContains(t, err, "toolrack use")

	// A token in the environment is the credential, and pins nothing.
	require.NoError(t, h.rt.Set(cli.EnvToken, secret))
	_, _, err = h.run("use", "review")
	require.ErrorContains(t, err, cli.EnvToken)
	require.Equal(t, []string{"test__echo"}, offered(t, agentOver(t, h)))
	h.rt.Unset(cli.EnvToken)

	// Removing the pin revokes its token, and the agent is back on the
	// sign-in and the person's default.
	_, _, err = h.run("use", "review")
	require.NoError(t, err)
	require.Len(t, tokens(), 1)
	out, _, err = h.run("use", "--none")
	require.NoError(t, err)
	require.Contains(t, out, "no longer pinned")
	require.Empty(t, tokens())
	require.Equal(t, []string{"test__echo"}, offered(t, session))
	out, _, err = h.run("use", "--none")
	require.NoError(t, err)
	require.Contains(t, out, "Nothing is pinned here.")
}
