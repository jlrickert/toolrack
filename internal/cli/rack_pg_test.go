package cli_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/cli"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
	"github.com/jlrickert/toolrack/internal/server"
)

// agentOver starts `toolrack mcp` with args and returns an agent connected
// to it over its standard input and output.
func agentOver(t *testing.T, h *harness, args ...string) *mcp.ClientSession {
	t.Helper()
	session, err := startAgent(t, h, args...)
	require.NoError(t, err)
	return session
}

// startAgent is agentOver for an agent that may be told no at its first
// message.
func startAgent(t *testing.T, h *harness, args ...string) (*mcp.ClientSession, error) {
	t.Helper()
	return connectAgent(t, h, nil, args...)
}

// connectAgent is startAgent for an agent with options of its own.
func connectAgent(t *testing.T, h *harness, opts *mcp.ClientOptions, args ...string) (*mcp.ClientSession, error) {
	t.Helper()
	ctx := t.Context()
	fromAgent, toCommand := io.Pipe()
	fromCommand, toAgent := io.Pipe()
	// The command is a process of its own: it has the files, and the
	// environment and directory it was started with.
	root := cli.NewRootCmd(h.rt.Clone(), h.version, h.opts)
	root.SetIn(fromAgent)
	root.SetOut(toAgent)
	root.SetErr(io.Discard)
	root.SetArgs(append([]string{"mcp"}, args...))
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()
	t.Cleanup(func() {
		_ = toCommand.Close()
		select {
		case err := <-done:
			// A command that was refused at its start has already said so.
			_ = err
		case <-time.After(5 * time.Second):
			t.Error("the command did not exit when its input ended")
		}
	})
	return mcp.NewClient(&mcp.Implementation{Name: "test-agent", Version: "0"}, opts).
		Connect(ctx, &mcp.IOTransport{Reader: fromCommand, Writer: toCommand}, nil)
}

func offered(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()
	list, err := session.ListTools(t.Context(), nil)
	require.NoError(t, err)
	names := []string{}
	for _, tool := range list.Tools {
		// toolrack's own tools come with a rack's, and have their own tests.
		if !gateway.IsBuiltin(tool.Name) {
			names = append(names, tool.Name)
		}
	}
	return names
}

// site is a toolrack server for a test's commands to talk to, and what the
// test sets it up through.
type site struct {
	env *authtest.Env
	gw  *gateway.Service
	lib *core.Service
	srv *httptest.Server
}

// newSite starts a server with the account's requests and the agent's
// endpoint, and with the REST API when the test's commands use it.
func newSite(t *testing.T, rest bool) site {
	t.Helper()
	env := authtest.New(t)
	gw := gatewaytest.New(t, env, gateway.Options{Guard: gatewaytest.Loopback})
	lib, guard := env.Doors(t, gw)
	mounts := []func(chi.Router){
		api.Mount(api.ServerInfo{Name: "toolrack", Version: "9.9.9", Capabilities: api.Core}),
		api.MountAccount(api.AccountOptions{Core: lib, Guard: guard}),
		api.MountGateway(api.GatewayOptions{Core: lib, Version: "9.9.9"}),
	}
	if rest {
		mounts = append(mounts, api.MountREST(api.RESTOptions{Core: lib}))
	}
	srv := httptest.NewServer(server.New(server.Options{
		Middleware: []func(http.Handler) http.Handler{guard.Middleware},
		Mounts:     mounts,
	}))
	t.Cleanup(srv.Close)
	return site{env: env, gw: gw, lib: lib, srv: srv}
}

// Rule: `toolrack mcp` gives the agent the rack chosen where it was
// started. An unapproved project file stops it, and `toolrack trust`, run
// by a person, approves one. A token is given its own
// rack and told when it asks for another.
func TestMCPServesTheRackChosenWhereItStarts(t *testing.T) {
	site := newSite(t, false)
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
	require.NoError(t, h.rt.Set(cli.EnvServer, srv.URL))
	require.NoError(t, h.rt.Set(cli.EnvToken, secret))
	const project = "/home/tester/work/app"
	require.NoError(t, h.rt.Mkdir(project, 0o755, true))
	require.NoError(t, h.rt.Setwd(project))

	// Nothing names a rack: the person's default.
	require.Equal(t, []string{"test__echo"}, offered(t, agentOver(t, h)))
	// The flag, and the environment.
	require.Equal(t, []string{"test__fail"}, offered(t, agentOver(t, h, "--rack", "review")))
	require.NoError(t, h.rt.Set(cli.EnvRack, "@pat/review"))
	require.Equal(t, []string{"test__fail"}, offered(t, agentOver(t, h)))
	h.rt.Unset(cli.EnvRack)

	// The rack is fixed for the session: what the agent sends cannot change
	// it, and a tool outside it does not exist.
	session := agentOver(t, h, "--rack", "review")
	_, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "test__echo", Arguments: map[string]any{"rack": "default"}})
	require.Error(t, err)
	require.Equal(t, []string{"test__fail"}, offered(t, session))

	// A rack that is not there: the agent is told at its first message,
	// and offered nothing.
	_, err = startAgent(t, h, "--rack", "absent")
	require.ErrorContains(t, err, "There is no such rack here.")

	// A project file that nobody approved stops the command before it
	// serves anything, and says what to do. It does not fall back.
	file := project + "/" + cli.ProjectFile
	require.NoError(t, h.rt.WriteFile(file, []byte("rack: review\n"), 0o644))
	out, _, err := h.run("mcp")
	require.ErrorContains(t, err, file)
	require.ErrorContains(t, err, "toolrack trust")
	require.Empty(t, out, "nothing but MCP goes to standard output")

	// Approving is for a person at a terminal, who says yes.
	agent := *h
	_, _, err = agent.unattended().run("trust")
	require.ErrorContains(t, err, "a person at a terminal")
	trust := func(answer string) (string, string, error) {
		t.Helper()
		root := cli.NewRootCmd(h.rt, h.version, h.opts)
		var stdout, stderr bytes.Buffer
		root.SetIn(strings.NewReader(answer))
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs([]string{"trust"})
		err := root.ExecuteContext(ctx)
		return stdout.String(), stderr.String(), err
	}
	_, shown, err := trust("\n")
	require.ErrorContains(t, err, "not approved")
	require.Contains(t, shown, file)
	require.Contains(t, shown, "names the rack review")
	_, _, err = h.run("mcp")
	require.ErrorContains(t, err, "toolrack trust")
	out, _, err = trust("y\n")
	require.NoError(t, err)
	require.Contains(t, out, "Approved.")
	out, _, err = trust("")
	require.NoError(t, err)
	require.Contains(t, out, "already approved")
	require.Equal(t, []string{"test__fail"}, offered(t, agentOver(t, h)))

	// whoami says which rack an agent started here is given, and why.
	out, _, err = h.run("whoami")
	require.NoError(t, err)
	require.Contains(t, out, "rack:     review (from "+file+")")

	// The file changes, by a pull or an agent's edit: nothing is served
	// until its person reads it again.
	require.NoError(t, h.rt.WriteFile(file, []byte("rack: default\n"), 0o644))
	_, _, err = h.run("mcp")
	require.ErrorContains(t, err, "has changed since you approved it")
	out, _, err = h.run("whoami")
	require.NoError(t, err)
	require.Contains(t, out, "rack:     none: ")
	require.NoError(t, h.rt.Remove(file, false))

	// An access token is given the rack it was made for, and is told when
	// what started it asks for another.
	person, err := lib.Authenticate(ctx, secret)
	require.NoError(t, err)
	token, _, err := lib.CreateToken(ctx, person, core.NewToken{Name: "reviewer", Rack: "review"})
	require.NoError(t, err)
	require.NoError(t, h.rt.Set(cli.EnvToken, token))
	require.Equal(t, []string{"test__fail"}, offered(t, agentOver(t, h)))
	out, _, err = h.run("whoami")
	require.NoError(t, err)
	require.Contains(t, out, "rack:     @pat/review (the rack this token was made for)")
	_, err = startAgent(t, h, "--rack", "default")
	require.ErrorContains(t, err, "made for another rack")
}

// Rule: a server that knows no racks is not asked for one. It would serve
// every tool, which is not what was asked for.
func TestMCPNeedsAServerWithRacksToServeOne(t *testing.T) {
	r := chi.NewRouter()
	api.Mount(api.ServerInfo{Name: "toolrack", Version: "0.2.0", Capabilities: []string{api.CapTokens, api.CapGateway}})(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	h := newHarness(t, "1.0.0")
	require.NoError(t, h.rt.Set(cli.EnvServer, srv.URL))
	require.NoError(t, h.rt.Set(cli.EnvToken, "trk_anything"))

	out, _, err := h.run("mcp", "--rack", "review")
	require.ErrorContains(t, err, `does not offer "racks"`)
	require.Empty(t, out)
}
