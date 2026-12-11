package cli_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/cli"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// watchedAgent is agentOver for an agent that says when it is told its
// tools changed.
func watchedAgent(t *testing.T, h *harness) (*mcp.ClientSession, <-chan struct{}) {
	t.Helper()
	changed := make(chan struct{}, 64)
	session, err := connectAgent(t, h, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { changed <- struct{}{} },
	})
	require.NoError(t, err)
	return session, changed
}

// Rule: `toolrack use`, run by a person, writes the rack into the project
// file of the directory it is run in, and makes nothing on the server.
// `toolrack mcp` there and below follows the file, a running agent is told
// when it changes, and what the person says for themselves outranks it. An
// access token made to manage does all of it as a sign-in does. One that
// cannot manage may write the file and is still held to its own rack.
func TestUseWritesTheProjectFile(t *testing.T) {
	site := newSite(t, true)
	env, gw, lib, srv := site.env, site.gw, site.lib, site.srv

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
	signIn := func(secret string) {
		t.Helper()
		saved, err := json.Marshal(map[string]any{"server": srv.URL, "servers": map[string]any{srv.URL: map[string]string{"secret": secret, "username": "pat"}}})
		require.NoError(t, err)
		require.NoError(t, h.rt.Mkdir(state, 0o700, true))
		require.NoError(t, h.rt.WriteFile(state+"/credentials.json", saved, 0o600))
	}
	signIn(secret)
	const project = "/home/tester/work/app"
	const file = project + "/" + cli.ProjectFile
	require.NoError(t, h.rt.Mkdir(project+"/cmd", 0o755, true))
	require.NoError(t, h.rt.Setwd(project))
	written := func() string {
		t.Helper()
		data, err := h.rt.ReadFile(file)
		if err != nil {
			return ""
		}
		return string(data)
	}
	told := func(changed <-chan struct{}) {
		t.Helper()
		select {
		case <-changed:
		case <-time.After(5 * time.Second):
			t.Fatal("the agent was not told its tools changed")
		}
	}

	// Nothing names a rack: the person's default.
	out, _, err := h.run("use")
	require.NoError(t, err)
	require.Contains(t, out, "Nothing names a rack here.")
	session, changed := watchedAgent(t, h)
	require.True(t, session.InitializeResult().Capabilities.Tools.ListChanged, "the agent is told it will hear of changes")
	require.Equal(t, []string{"test__echo"}, offered(t, session))

	// Choosing is a person's, and of a rack that is there.
	agent := *h
	_, _, err = agent.unattended().run("use", "review")
	require.ErrorContains(t, err, "a person at a terminal")
	_, _, err = h.run("use", "absent")
	require.ErrorContains(t, err, "toolrack racks")
	_, _, err = h.run("use", "Not A Rack")
	require.ErrorContains(t, err, "cannot name a rack")
	_, _, err = h.run("use", "review", "--none")
	require.Error(t, err)
	require.Empty(t, written(), "nothing was written by a choice that was refused")

	// The person chooses a rack. The agent that was running is told, and
	// is given that rack with no restart.
	out, _, err = h.run("use", "review")
	require.NoError(t, err)
	require.Contains(t, out, "Wrote "+file)
	require.NotContains(t, out, "outranks")
	require.Equal(t, "rack: review\n", written())
	told(changed)
	require.Equal(t, []string{"test__fail"}, offered(t, session))
	have, err := env.Auth.Tokens(ctx, pat.ID)
	require.NoError(t, err)
	require.Empty(t, have, "nothing is made on the server")

	// It holds below the directory too, and the CLI says where it is from.
	require.NoError(t, h.rt.Setwd(project+"/cmd"))
	out, _, err = h.run("whoami")
	require.NoError(t, err)
	require.Contains(t, out, "rack:     review (from "+file+")")
	out, _, err = h.run("use")
	require.NoError(t, err)
	require.Equal(t, "An agent started here is given the rack review (from "+file+").\n", out)
	out, _, err = h.run("use", "--none")
	require.NoError(t, err)
	require.Contains(t, out, "The one at "+file+" applies here")
	require.Equal(t, "rack: review\n", written())
	require.NoError(t, h.rt.Setwd(project))

	// The list marks the rack an agent here is given.
	out, _, err = h.run("racks")
	require.NoError(t, err)
	require.Regexp(t, `(?m)^\s+default\s+1\s+@pat/default$`, out)
	require.Regexp(t, `(?m)^\*\s+review\s+1\s+@pat/review$`, out)
	require.Contains(t, out, "(from "+file+")")

	// A shell completes a rack's name, after `use` and after --rack.
	for _, line := range [][]string{{"use", ""}, {"mcp", "--rack", ""}, {"raise", "--rack", ""}} {
		out, _, err = h.run(append([]string{"__complete"}, line...)...)
		require.NoError(t, err)
		require.Contains(t, out, "default\nreview\n:4\n", "toolrack %v", line)
	}
	out, _, err = h.run("__complete", "use", "review", "")
	require.NoError(t, err)
	require.Equal(t, ":4\n", out, "one rack is named")

	// What the person says for themselves outranks the file, and `use`
	// says so.
	require.NoError(t, h.rt.Set(cli.EnvRack, "default"))
	out, _, err = h.run("use", "review")
	require.NoError(t, err)
	require.Contains(t, out, "the rack is default (from "+cli.EnvRack+"), which outranks the file")
	require.Equal(t, []string{"test__echo"}, offered(t, agentOver(t, h)))
	h.rt.Unset(cli.EnvRack)
	require.Equal(t, []string{"test__fail"}, offered(t, session), "an agent keeps the environment it was started in")

	// A token made to manage does what the sign-in does, saved by `toolrack
	// login --with-token` or given in the environment.
	person, err := lib.Authenticate(ctx, secret)
	require.NoError(t, err)
	managing, _, err := lib.CreateToken(ctx, person, core.NewToken{Name: "automation", Manage: true})
	require.NoError(t, err)
	for _, give := range []func(){
		func() { signIn(managing) },
		func() { signIn(""); require.NoError(t, h.rt.Set(cli.EnvToken, managing)) },
	} {
		give()
		_, _, err = h.run("use", "default")
		require.NoError(t, err)
		require.Equal(t, []string{"test__echo"}, offered(t, agentOver(t, h)))
		_, _, err = h.run("use", "review")
		require.NoError(t, err)
		require.Equal(t, []string{"test__fail"}, offered(t, agentOver(t, h)))
		out, _, err = h.run("racks")
		require.NoError(t, err)
		require.Regexp(t, `(?m)^\*\s+review\s`, out)
	}

	// A token that cannot manage may write the file, and the server still
	// gives it its own rack and no other: the file does not widen it.
	held, _, err := lib.CreateToken(ctx, person, core.NewToken{Name: "agent", Rack: "default"})
	require.NoError(t, err)
	require.NoError(t, h.rt.Set(cli.EnvToken, held))
	_, _, err = h.run("use", "review")
	require.NoError(t, err)
	_, err = startAgent(t, h)
	require.ErrorContains(t, err, "made for another rack")
	_, _, err = h.run("use", "default")
	require.NoError(t, err)
	require.Equal(t, []string{"test__echo"}, offered(t, agentOver(t, h)))
	h.rt.Unset(cli.EnvToken)

	// Nobody signed in: the file is written unchecked, and a shell is
	// offered nothing and told nothing.
	out, _, err = h.run("__complete", "use", "")
	require.NoError(t, err)
	require.Equal(t, ":4\n", out)
	_, _, err = h.run("racks")
	require.ErrorContains(t, err, "toolrack login")
	_, _, err = h.run("use", "review")
	require.NoError(t, err)
	require.Equal(t, "rack: review\n", written())
	signIn(secret)

	// Removing the file puts the agent back on the person's default.
	require.Eventually(t, func() bool {
		tools, err := session.ListTools(ctx, nil)
		return err == nil && len(tools.Tools) > 0 && tools.Tools[0].Name == "test__fail"
	}, 5*time.Second, 20*time.Millisecond, "the agent that was running follows the sign-in and the file again")
	time.Sleep(100 * time.Millisecond)
	for len(changed) > 0 {
		<-changed
	}
	out, _, err = h.run("use", "--none")
	require.NoError(t, err)
	require.Contains(t, out, "Removed "+file)
	require.Contains(t, out, "Nothing names a rack here.")
	told(changed)
	require.Equal(t, []string{"test__echo"}, offered(t, session))
	out, _, err = h.run("use", "--none")
	require.NoError(t, err)
	require.Contains(t, out, "There is no "+cli.ProjectFile+" here.")
}
