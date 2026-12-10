package api_test

import (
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
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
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
	svc := gatewaytest.New(t, env, gateway.Options{Guard: gatewaytest.Loopback})

	r := chi.NewRouter()
	lib, guard := env.Doors(t, svc)
	r.Use(guard.Middleware)
	api.MountGateway(api.GatewayOptions{Core: lib, Version: "test"})(r)
	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)

	pat, sam := env.User(t, "pat", false), env.User(t, "sam", true)
	ctx := t.Context()
	patToken, patTok, err := env.Auth.CreateToken(ctx, pat.ID, "agent", time.Hour)
	require.NoError(t, err)
	samToken, _, err := env.Auth.CreateToken(ctx, sam.ID, "agent", time.Hour)
	require.NoError(t, err)

	upstream := mcptest.New(t)
	c := gatewaytest.Connect(t, svc, pat.NamespaceID, "test", upstream)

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

	gatewaytest.SetMode(t, svc, c, gateway.ModeDirect, "echo", "fail")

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
	// It belongs to the namespace of the connection, and names who made it.
	var ns, who int64
	require.NoError(t, env.Pool.QueryRow(ctx, `SELECT namespace_id, user_id FROM toolrack.calls WHERE tool = 'echo'`).Scan(&ns, &who))
	require.Equal(t, pat.NamespaceID, ns)
	require.Equal(t, pat.ID, who)

	// Through `toolrack mcp` the agent presents the CLI's sign-in, and the
	// call is recorded against that.
	secret, signIn := env.CLISignIn(t, pat.ID, "laptop")
	_, err = agent(t, ts.URL, secret).CallTool(ctx, &mcp.CallToolParams{Name: "test__fail"})
	require.NoError(t, err)
	var byToken, byCLI *int64
	require.NoError(t, env.Pool.QueryRow(ctx, `SELECT token_id, cli_session_id FROM toolrack.calls WHERE tool = 'fail' ORDER BY id DESC LIMIT 1`).Scan(&byToken, &byCLI))
	require.Nil(t, byToken)
	require.NotNil(t, byCLI)
	require.Equal(t, signIn.ID, *byCLI)

	// Another person's agent, an administrator's included, has none of it.
	samAgent := agent(t, ts.URL, samToken)
	require.Empty(t, toolNames(t, samAgent))
	_, err = samAgent.CallTool(ctx, &mcp.CallToolParams{Name: "test__echo"})
	require.Error(t, err)
	require.Len(t, upstream.Calls(), 3)

	// A revoked token is refused on the very next request.
	require.NoError(t, env.Auth.RevokeToken(ctx, pat.ID, patTok.ID))
	_, err = patAgent.ListTools(ctx, nil)
	require.Error(t, err)
}

// A result is passed on as the server gave it, whatever kind of content it
// holds: an image reaches the agent byte for byte, beside the text it came
// with.
func TestAnImageResultReachesTheAgentAsItCame(t *testing.T) {
	env := authtest.New(t)
	svc := gatewaytest.New(t, env, gateway.Options{Guard: gatewaytest.Loopback})

	r := chi.NewRouter()
	lib, guard := env.Doors(t, svc)
	r.Use(guard.Middleware)
	api.MountGateway(api.GatewayOptions{Core: lib, Version: "test"})(r)
	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)

	pat := env.User(t, "pat", false)
	token, _, err := env.Auth.CreateToken(t.Context(), pat.ID, "agent", time.Hour)
	require.NoError(t, err)

	// Not text, and not valid UTF-8, so nothing can have read it as a string.
	picture := make([]byte, 64<<10)
	for i := range picture {
		picture[i] = byte(i * 31 % 251) //nolint:gosec // the remainder fits a byte
	}
	upstream := mcptest.New(t)
	upstream.SetImageTool("shot", "image/png", picture)
	c := gatewaytest.Connect(t, svc, pat.NamespaceID, "screen", upstream)
	gatewaytest.SetMode(t, svc, c, gateway.ModeDirect, "shot")

	out, err := agent(t, ts.URL, token).CallTool(t.Context(), &mcp.CallToolParams{Name: "screen__shot"})
	require.NoError(t, err)
	require.False(t, out.IsError)
	require.Len(t, out.Content, 2)
	require.Equal(t, "a picture", out.Content[0].(*mcp.TextContent).Text)
	image, ok := out.Content[1].(*mcp.ImageContent)
	require.True(t, ok, "the second part is still an image")
	require.Equal(t, "image/png", image.MIMEType)
	require.Equal(t, picture, image.Data)
}
