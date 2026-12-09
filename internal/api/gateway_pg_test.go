package api_test

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
	"github.com/jlrickert/toolrack/internal/netguard"
)

type bearer struct{ token string }

func (b bearer) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(req)
}

// agent connects an MCP client to the endpoint with an access token.
func agent(t *testing.T, url, token string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-agent", Version: "0"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: url + api.MCPPath, HTTPClient: &http.Client{Transport: bearer{token}}, MaxRetries: -1,
	}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func toolNames(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()
	res, err := session.ListTools(t.Context(), nil)
	require.NoError(t, err)
	names := []string{}
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func TestAgentSeesAndCallsOnlyItsOwnersDirectTools(t *testing.T) {
	env := authtest.New(t)
	guard := netguard.Guard{Allow: []netip.Prefix{netip.PrefixFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), 8)}}
	svc := gateway.New(env.Pool, gateway.Options{Guard: guard, Clock: env.Clock})
	t.Cleanup(svc.Close)

	r := chi.NewRouter()
	r.Use(env.Auth.Middleware)
	api.MountGateway(api.GatewayOptions{Gateway: svc, Version: "test"})(r)
	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)

	pat, sam := env.User(t, "pat", false), env.User(t, "sam", true)
	ctx := t.Context()
	patToken, patTok, err := env.Auth.CreateToken(ctx, pat.ID, "agent", auth.KindPersonal, time.Hour)
	require.NoError(t, err)
	samToken, _, err := env.Auth.CreateToken(ctx, sam.ID, "agent", auth.KindPersonal, time.Hour)
	require.NoError(t, err)

	upstream := mcptest.New(t)
	c, err := svc.CreateConnection(ctx, pat.ID, gateway.NewConnection{Name: "test", Address: upstream.URL, AuthKind: gateway.AuthNone})
	require.NoError(t, err)
	_, err = svc.Refresh(ctx, pat.ID, c.ID)
	require.NoError(t, err)

	// Nobody signed in: nothing.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+api.MCPPath, strings.NewReader(`{}`))
	require.NoError(t, err)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	require.Equal(t, http.StatusUnauthorized, res.StatusCode)

	// Signed in, and nothing turned on yet: an empty list.
	patAgent := agent(t, ts.URL, patToken)
	require.Empty(t, toolNames(t, patAgent))
	_, err = patAgent.CallTool(ctx, &mcp.CallToolParams{Name: "test__echo", Arguments: map[string]any{"text": "hi"}})
	require.Error(t, err)
	require.Empty(t, upstream.Calls())

	tools, _, err := svc.Tools(ctx, pat.ID, c.ID, gateway.ToolFilter{})
	require.NoError(t, err)
	var seen []gateway.Seen
	for _, tool := range tools {
		if tool.Name == "echo" || tool.Name == "fail" {
			seen = append(seen, gateway.Seen{ToolID: tool.ID, Hash: tool.Hash, Mode: gateway.ModeDirect})
		}
	}
	_, _, err = svc.SetModes(ctx, pat.ID, c.ID, seen)
	require.NoError(t, err)

	// The same agent, no reconnecting: the list is read on every request,
	// and nothing in between is told it may keep a copy.
	require.Equal(t, []string{"test__echo", "test__fail"}, toolNames(t, patAgent))
	list, err := patAgent.ListTools(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, "private", list.CacheScope)
	require.Zero(t, list.TTLMs)
	out, err := patAgent.CallTool(ctx, &mcp.CallToolParams{Name: "test__echo", Arguments: map[string]any{"text": "hi"}})
	require.NoError(t, err)
	require.False(t, out.IsError)
	require.JSONEq(t, `{"text":"hi"}`, out.Content[0].(*mcp.TextContent).Text)

	out, err = patAgent.CallTool(ctx, &mcp.CallToolParams{Name: "test__fail"})
	require.NoError(t, err)
	require.True(t, out.IsError)

	// A hidden tool cannot be called by name.
	_, err = patAgent.CallTool(ctx, &mcp.CallToolParams{Name: "test__change", Arguments: map[string]any{"text": "x"}})
	require.Error(t, err)

	// The call is recorded against the token that made it.
	var token *int64
	require.NoError(t, env.Pool.QueryRow(ctx, `SELECT token_id FROM toolrack.calls WHERE tool = 'echo'`).Scan(&token))
	require.NotNil(t, token)
	require.Equal(t, patTok.ID, *token)

	// Another person's agent, an administrator's included, has none of it.
	samAgent := agent(t, ts.URL, samToken)
	require.Empty(t, toolNames(t, samAgent))
	_, err = samAgent.CallTool(ctx, &mcp.CallToolParams{Name: "test__echo"})
	require.Error(t, err)
	require.Len(t, upstream.Calls(), 2)

	// A revoked token is refused on the very next request.
	require.NoError(t, env.Auth.RevokeToken(ctx, pat.ID, patTok.ID))
	_, err = patAgent.ListTools(ctx, nil)
	require.Error(t, err)
}
