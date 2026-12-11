package cli_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/cli"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
	"github.com/jlrickert/toolrack/internal/server"
)

// An agent that starts `toolrack mcp` as a program reaches the same tools
// as one that speaks HTTP.
func TestMCPBridgesAnAgentToTheServer(t *testing.T) {
	env := authtest.New(t)
	gw := gatewaytest.New(t, env, gateway.Options{Guard: gatewaytest.Loopback})
	lib, guard := env.Doors(t, gw)
	srv := httptest.NewServer(server.New(server.Options{
		Middleware: []func(http.Handler) http.Handler{guard.Middleware},
		Mounts: []func(chi.Router){
			api.Mount(api.ServerInfo{Name: "toolrack", Version: "9.9.9", Capabilities: api.Core}),
			api.MountGateway(api.GatewayOptions{Core: lib, Version: "9.9.9"}),
		},
	}))
	t.Cleanup(srv.Close)

	ctx := t.Context()
	pat := env.User(t, "pat", false)
	token, tok, err := env.Auth.CreateToken(ctx, pat.ID, "agent", time.Hour)
	require.NoError(t, err)
	upstream := mcptest.New(t)
	c := gatewaytest.Connect(t, gw, pat.NamespaceID, "test", upstream)
	gatewaytest.SetMode(t, gw, c, gateway.ModeDirect, "echo")

	h := newHarness(t, "1.0.0")
	require.NoError(t, h.rt.Set(cli.EnvServer, srv.URL))
	require.NoError(t, h.rt.Set(cli.EnvToken, token))

	// The agent's side of standard input and output.
	fromAgent, toCommand := io.Pipe()
	fromCommand, toAgent := io.Pipe()
	root := cli.NewRootCmd(h.rt, h.version, h.opts)
	root.SetIn(fromAgent)
	root.SetOut(toAgent)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"mcp"})
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()

	session, err := mcp.NewClient(&mcp.Implementation{Name: "test-agent", Version: "0"}, nil).
		Connect(ctx, &mcp.IOTransport{Reader: fromCommand, Writer: toCommand}, nil)
	require.NoError(t, err)
	require.Equal(t, "toolrack", session.InitializeResult().ServerInfo.Name)

	list, err := session.ListTools(ctx, nil)
	require.NoError(t, err)
	// The one tool that is on, and toolrack's own after it.
	require.Equal(t, "test__echo", list.Tools[0].Name)
	for _, tool := range list.Tools[1:] {
		require.True(t, gateway.IsBuiltin(tool.Name), tool.Name)
	}

	out, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "test__echo", Arguments: map[string]any{"text": "over stdio"}})
	require.NoError(t, err)
	require.JSONEq(t, `{"text":"over stdio"}`, out.Content[0].(*mcp.TextContent).Text)

	// The token ends: the agent is told what to do about it.
	require.NoError(t, env.Auth.RevokeToken(ctx, pat.ID, tok.ID))
	_, err = session.ListTools(ctx, nil)
	require.ErrorContains(t, err, "toolrack login")

	// The agent closes its end, and the command exits.
	require.NoError(t, toCommand.Close())
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the command did not exit when its input ended")
	}
}
