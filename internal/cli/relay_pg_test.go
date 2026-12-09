package cli_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/cli"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
	"github.com/jlrickert/toolrack/internal/server"
)

// asServer makes this test binary the test MCP server on its standard
// input and output: the program a relay starts in the tests below.
const asServer = "TOOLRACK_CLI_TEST_SERVER"

func TestMain(m *testing.M) {
	if os.Getenv(asServer) != "" {
		_ = mcptest.NewServer().ServeStdio(context.Background())
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type bearer struct{ token string }

func (b bearer) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(req)
}

// The whole path: a program on a person's machine, the relay that starts
// it, the server, and an agent that calls its tool.
func TestRelayOffersALocalServerToAnAgent(t *testing.T) {
	env := authtest.New(t)
	gw := gatewaytest.New(t, env, gateway.Options{})
	srv := httptest.NewServer(server.New(server.Options{
		Middleware: []func(http.Handler) http.Handler{env.Auth.Middleware},
		Mounts: []func(chi.Router){
			api.Mount(api.ServerInfo{Name: "toolrack", Version: "9.9.9", Capabilities: api.Core}),
			api.MountGateway(api.GatewayOptions{Gateway: gw, Version: "9.9.9"}),
			api.MountRelay(api.RelayOptions{Gateway: gw, Tokens: env.Auth}),
		},
		LongLived: []string{api.RelayPath},
	}))
	t.Cleanup(srv.Close)

	ctx := t.Context()
	pat := env.User(t, "pat", false)
	signIn, _, err := env.Auth.CreateToken(ctx, pat.ID, "laptop", auth.KindCLI, time.Hour)
	require.NoError(t, err)
	agentToken, _, err := env.Auth.CreateToken(ctx, pat.ID, "agent", auth.KindPersonal, time.Hour)
	require.NoError(t, err)

	exe, err := os.Executable()
	require.NoError(t, err)
	h := newHarness(t, "1.0.0")
	require.NoError(t, h.rt.Set(cli.EnvServer, srv.URL))
	require.NoError(t, h.rt.Set(asServer, "1"))
	dir, err := toolkit.UserConfigPath(h.rt.Env())
	require.NoError(t, err)
	require.NoError(t, h.rt.Mkdir(filepath.Join(dir, "toolrack"), 0o700, true))
	file := "name: laptop\nservers:\n  local:\n    command: " + exe + "\n    env_from: [" + asServer + "]\n    tools: {deny: [hang]}\n"
	require.NoError(t, h.rt.WriteFile(filepath.Join(dir, "toolrack", "relay.yaml"), []byte(file), 0o600))

	// The file can be tried without a server or a sign-in.
	out, _, err := h.run("relay", "check")
	require.NoError(t, err)
	require.Contains(t, out, "relay laptop\nlocal: 3 tools\n")
	require.Contains(t, out, "  echo\n")
	require.NotContains(t, out, "  hang\n", "a denied tool is not offered")

	// Not signed in, and signed in with a token made for an agent.
	_, _, err = h.run("relay")
	require.ErrorContains(t, err, "toolrack login")
	require.NoError(t, h.rt.Set(cli.EnvToken, agentToken))
	_, _, err = h.run("relay")
	require.ErrorContains(t, err, "not with another kind of token")

	// Signed in as the CLI is: it runs until it is stopped.
	require.NoError(t, h.rt.Set(cli.EnvToken, signIn))
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	root := cli.NewRootCmd(h.rt, h.version, h.opts)
	var logs bytes.Buffer
	root.SetOut(&logs)
	root.SetErr(&lockedBuffer{})
	root.SetArgs([]string{"relay"})
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(runCtx) }()

	require.Eventually(t, func() bool {
		relays, err := gw.Relays(ctx, pat.ID)
		return err == nil && len(relays) == 1 && len(relays[0].Offers) == 1
	}, 20*time.Second, 20*time.Millisecond)

	// Its owner adds the server and turns a tool on, as on the page.
	c, err := gw.AddRelayConnection(ctx, pat.ID, "mine", "laptop", "local")
	require.NoError(t, err)
	listed, err := gw.Refresh(ctx, pat.ID, c.ID)
	require.NoError(t, err)
	require.Equal(t, 3, listed.Tools)
	gatewaytest.SetMode(t, gw, c, gateway.ModeDirect, "echo")

	agent, err := mcp.NewClient(&mcp.Implementation{Name: "test-agent", Version: "0"}, nil).
		Connect(ctx, &mcp.StreamableClientTransport{
			Endpoint: srv.URL + api.MCPPath, HTTPClient: &http.Client{Transport: bearer{agentToken}}, MaxRetries: -1,
		}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = agent.Close() })
	res, err := agent.CallTool(ctx, &mcp.CallToolParams{Name: "mine__echo", Arguments: map[string]any{"text": "from an agent"}})
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.JSONEq(t, `{"text":"from an agent"}`, gatewaytest.Text(t, res))

	// The relay stops: the command returns, and the agent is told where
	// the tool went.
	stop()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(20 * time.Second):
		t.Fatal("the relay did not stop")
	}
	require.Eventually(t, func() bool {
		relays, err := gw.Relays(ctx, pat.ID)
		return err == nil && len(relays) == 0
	}, 10*time.Second, 20*time.Millisecond)
	res, err = agent.CallTool(ctx, &mcp.CallToolParams{Name: "mine__echo", Arguments: map[string]any{"text": "again"}})
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Contains(t, gatewaytest.Text(t, res), "the relay there is not connected")
}

func TestRelayNeedsItsFile(t *testing.T) {
	h := newHarness(t, "1.0.0")
	_, _, err := h.run("relay", "check")
	require.ErrorContains(t, err, "relay.yaml")
	require.ErrorContains(t, err, "toolrack relay --help")

	require.NoError(t, h.rt.WriteFile("/home/tester/bad.yaml", []byte("servers:\n  a: {command: x, shell: true}\n"), 0o600))
	_, _, err = h.run("relay", "check", "--config", "/home/tester/bad.yaml")
	require.ErrorContains(t, err, "bad.yaml")
	require.ErrorContains(t, err, "shell")

	require.NoError(t, h.rt.WriteFile("/home/tester/ok.yaml", []byte("servers:\n  a: {command: x}\n"), 0o600))
	_, _, err = h.run("relay", "check", "--config", "/home/tester/ok.yaml", "--name", "Not A Name")
	require.ErrorContains(t, err, "cannot be a relay's name")
}
