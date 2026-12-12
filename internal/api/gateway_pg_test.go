package api_test

import (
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

// toolNames lists the tools of a rack's connections an agent is offered.
// toolrack's own tools, which come with them, have their own tests.
func toolNames(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()
	res, err := session.ListTools(t.Context(), nil)
	require.NoError(t, err)
	names := []string{}
	for _, tool := range res.Tools {
		if !gateway.IsBuiltin(tool.Name) {
			names = append(names, tool.Name)
		}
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
	// An agent is told, when it connects, what a draft is and that the
	// toolrack command is the person's.
	told := patAgent.InitializeResult().Instructions
	require.Contains(t, told, "put it into a draft")
	require.Contains(t, told, "Do not run the `toolrack` command")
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

	// A tool that is off cannot be called by name.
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

// named sets the header that names a rack on every request.
type named struct {
	token string
	racks []string
}

func (n named) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+n.token)
	for _, rack := range n.racks {
		req.Header.Add(api.RackHeader, rack)
	}
	return http.DefaultTransport.RoundTrip(req)
}

// Rule: the request names the rack an agent is served, and nothing in an
// MCP message does. A token is served its own rack and is refused another;
// a CLI sign-in is served the rack the header names.
func TestTheRequestNamesTheRackAnAgentIsServed(t *testing.T) {
	env, server := restServer(t)
	ctx := t.Context()
	pat := env.User(t, "pat", false)
	env.User(t, "sam", false)
	secret, _ := env.CLISignIn(t, pat.ID, "laptop")
	cli := as(server, secret)

	_, err := cli.AddConnection(ctx, "", api.NewConnection{Name: "test", Address: mcptest.New(t).URL})
	require.NoError(t, err)
	review, err := cli.AddRack(ctx, "", "review")
	require.NoError(t, err)
	require.Equal(t, "@pat/review", review.Address)
	tool := func(name string) api.ToolDecision {
		t.Helper()
		shown, err := cli.Connection(ctx, "", "test", api.ToolFilter{})
		require.NoError(t, err)
		for _, tool := range shown.Tools {
			if tool.Name == name {
				return api.ToolDecision{Tool: tool.ID, Hash: tool.Hash, Mode: "direct"}
			}
		}
		t.Fatalf("no tool %q", name)
		return api.ToolDecision{}
	}
	_, err = cli.ChangeTools(ctx, "", "test", api.ToolChanges{Modes: []api.ToolDecision{tool("echo")}})
	require.NoError(t, err)
	_, err = cli.ChangeTools(ctx, "", "test", api.ToolChanges{Rack: "review", Modes: []api.ToolDecision{tool("fail")}})
	require.NoError(t, err)

	forReview, err := cli.CreateToken(ctx, api.NewToken{Name: "reviewer", Rack: "review"})
	require.NoError(t, err)
	require.Equal(t, "@pat/review", forReview.Rack)
	forDefault, err := cli.CreateToken(ctx, api.NewToken{Name: "agent"})
	require.NoError(t, err)
	require.Equal(t, "@pat/default", forDefault.Rack)
	who, err := as(server, forReview.Secret).Whoami(ctx)
	require.NoError(t, err)
	require.Equal(t, "@pat/review", who.Credential.Rack)

	connect := func(credential string, racks ...string) (*mcp.ClientSession, error) {
		client := mcp.NewClient(&mcp.Implementation{Name: "test-agent", Version: "0"}, nil)
		session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
			Endpoint: server + api.MCPPath, HTTPClient: &http.Client{Transport: named{credential, racks}}, MaxRetries: -1,
		}, nil)
		if err == nil {
			t.Cleanup(func() { _ = session.Close() })
		}
		return session, err
	}
	served := func(credential string, racks ...string) []string {
		t.Helper()
		session, err := connect(credential, racks...)
		require.NoError(t, err)
		return toolNames(t, session)
	}
	// status is what a plain request with that header is answered.
	status := func(credential string, racks ...string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, server+api.MCPPath, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		res, err := (&http.Client{Transport: named{credential, racks}}).Do(req)
		require.NoError(t, err)
		defer func() { _ = res.Body.Close() }()
		body, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		return res.StatusCode, string(body)
	}

	// A token is served the rack it was made for, named or not.
	require.Equal(t, []string{"test__fail"}, served(forReview.Secret))
	require.Equal(t, []string{"test__fail"}, served(forReview.Secret, "@pat/review"))
	require.Equal(t, []string{"test__echo"}, served(forDefault.Secret))
	// Naming another is refused, and the agent is offered nothing.
	code, body := status(forReview.Secret, "default")
	require.Equal(t, http.StatusForbidden, code, body)
	require.Contains(t, body, `"error":"refused"`)
	_, err = connect(forDefault.Secret, "@pat/review")
	require.Error(t, err)

	// A CLI sign-in is served what the request names.
	require.Equal(t, []string{"test__echo"}, served(secret))
	require.Equal(t, []string{"test__fail"}, served(secret, "review"))
	require.Equal(t, []string{"test__fail"}, served(secret, "@pat/review"))
	for _, rack := range []string{"absent", "@sam/default", "@nobody/default"} {
		code, body = status(secret, rack)
		require.Equal(t, http.StatusNotFound, code, rack)
		require.Contains(t, body, `"error":"not_found"`, rack)
	}
	// One rack is named, and by a name.
	code, _ = status(secret, "review", "default")
	require.Equal(t, http.StatusBadRequest, code)
	code, _ = status(secret, " ")
	require.Equal(t, http.StatusBadRequest, code)

	// A call through a rack reaches its tools only, whatever the message
	// asks for, and its record names the rack.
	session, err := connect(secret, "review")
	require.NoError(t, err)
	_, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "test__echo", Arguments: map[string]any{"rack": "default"}})
	require.Error(t, err)
	_, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "test__fail"})
	require.NoError(t, err)
	calls, err := cli.Calls(ctx, "", api.CallFilter{})
	require.NoError(t, err)
	require.Len(t, calls.Calls, 1)
	require.Equal(t, "review", calls.Calls[0].Rack)

	// The racks over REST: what each offers, and removing one ends its
	// token.
	list, err := cli.Racks(ctx, "")
	require.NoError(t, err)
	require.Len(t, list.Racks, 2)
	require.Equal(t, "default", list.Racks[0].Name)
	require.Equal(t, 1, list.Racks[1].Tools)
	require.Equal(t, 1, list.Racks[1].Tokens)
	detail, err := cli.Rack(ctx, "", "review")
	require.NoError(t, err)
	require.Len(t, detail.Connections, 1)
	require.Equal(t, 1, detail.Connections[0].Direct)
	shown, err := cli.Connection(ctx, "", "test", api.ToolFilter{Rack: "review", State: "direct"})
	require.NoError(t, err)
	require.Equal(t, "review", shown.Rack)
	require.Len(t, shown.Tools, 1)
	require.Equal(t, "fail", shown.Tools[0].Name)

	err = cli.RemoveRack(ctx, "", "default")
	require.True(t, api.IsProblem(err, api.ProblemInvalid), "%v", err)
	require.NoError(t, cli.RemoveRack(ctx, "", "review"))
	_, err = as(server, forReview.Secret).Whoami(ctx)
	require.Error(t, err)
	code, _ = status(secret, "review")
	require.Equal(t, http.StatusNotFound, code)
}
