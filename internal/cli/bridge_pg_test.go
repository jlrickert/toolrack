package cli_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/cli"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
	"github.com/jlrickert/toolrack/internal/netguard"
	"github.com/jlrickert/toolrack/internal/server"
)

// An agent that starts `toolrack mcp` as a program reaches the same tools
// as one that speaks HTTP.
func TestMCPBridgesAnAgentToTheServer(t *testing.T) {
	env := authtest.New(t)
	guard := netguard.Guard{Allow: []netip.Prefix{netip.PrefixFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), 8)}}
	gw := gateway.New(env.Pool, gateway.Options{Guard: guard})
	t.Cleanup(gw.Close)
	srv := httptest.NewServer(server.New(server.Options{
		Middleware: []func(http.Handler) http.Handler{env.Auth.Middleware},
		Mounts: []func(chi.Router){
			api.Mount(api.ServerInfo{Name: "toolrack", Version: "9.9.9", Capabilities: api.Core}),
			api.MountGateway(api.GatewayOptions{Gateway: gw, Version: "9.9.9"}),
		},
	}))
	t.Cleanup(srv.Close)

	ctx := t.Context()
	pat := env.User(t, "pat", false)
	token, tok, err := env.Auth.CreateToken(ctx, pat.ID, "agent", auth.KindPersonal, time.Hour)
	require.NoError(t, err)
	upstream := mcptest.New(t)
	c, err := gw.CreateConnection(ctx, pat.ID, gateway.NewConnection{Name: "test", Address: upstream.URL, AuthKind: gateway.AuthNone})
	require.NoError(t, err)
	_, err = gw.Refresh(ctx, pat.ID, c.ID)
	require.NoError(t, err)
	tools, _, err := gw.Tools(ctx, pat.ID, c.ID, gateway.ToolFilter{Query: "echo"})
	require.NoError(t, err)
	require.Len(t, tools, 2) // echo, and change, whose description names it
	for _, tool := range tools {
		if tool.Name == "echo" {
			_, _, err = gw.SetModes(ctx, pat.ID, c.ID, []gateway.Seen{{ToolID: tool.ID, Hash: tool.Hash, Mode: gateway.ModeDirect}})
			require.NoError(t, err)
		}
	}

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
	require.Len(t, list.Tools, 1)
	require.Equal(t, "test__echo", list.Tools[0].Name)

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
