package api_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// restServer serves the REST API and the agent endpoint over one database.
func restServer(t *testing.T) (*authtest.Env, string) {
	t.Helper()
	env := authtest.New(t)
	gw := gatewaytest.New(t, env, gateway.Options{Guard: gatewaytest.Loopback})
	lib, guard := env.Doors(t, gw)
	r := chi.NewRouter()
	r.Use(guard.Middleware)
	api.MountAccount(api.AccountOptions{Core: lib, Guard: guard})(r)
	api.MountGateway(api.GatewayOptions{Core: lib, Version: "test"})(r)
	api.MountREST(api.RESTOptions{Core: lib})(r)
	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)
	return env, ts.URL
}

func as(server, credential string) *api.Client {
	return &api.Client{Server: server, Credential: credential}
}

// Rule: everything a person does to their namespace on the pages, a program
// does over REST, each in one request: add a connection and see its tools,
// decide which are offered, see the calls made, and remove it.
func TestAProgramManagesANamespaceOverREST(t *testing.T) {
	env, server := restServer(t)
	ctx := t.Context()
	pat := env.User(t, "pat", false)
	secret, _ := env.CLISignIn(t, pat.ID, "laptop")
	cli := as(server, secret)
	upstream := mcptest.New(t)
	upstream.RequireToken("upstream-secret")

	// Adding lists the tools at once: the answer already counts them.
	added, err := cli.AddConnection(ctx, "", api.NewConnection{
		Name: "test", Address: upstream.URL,
		Credential: &api.Credential{Kind: "bearer", Value: "upstream-secret"},
	})
	require.NoError(t, err)
	require.Empty(t, added.ListError)
	require.Equal(t, "test", added.Connection.Name)
	require.True(t, added.Connection.HasCredential)
	require.Positive(t, added.Connection.Tools)
	require.Zero(t, added.Connection.Direct, "every tool starts hidden")

	// One request shows the connection with its tools, and one decides.
	shown, err := cli.Connection(ctx, "pat", "test", api.ToolFilter{Query: "Returns what"})
	require.NoError(t, err)
	require.Len(t, shown.Tools, 1)
	echo := shown.Tools[0]
	require.Equal(t, "test__echo", echo.FullName)
	require.False(t, echo.Offered)
	did, err := cli.ChangeTools(ctx, "", "test", api.ToolChanges{Modes: []api.ToolDecision{{Tool: echo.ID, Hash: echo.Hash, Mode: "direct"}}})
	require.NoError(t, err)
	require.Equal(t, api.ToolsChanged{Changed: 1}, did)

	// A decision about a definition that is not the tool's is left alone.
	did, err = cli.ChangeTools(ctx, "", "test", api.ToolChanges{Modes: []api.ToolDecision{{Tool: echo.ID, Hash: "stale", Mode: "hidden"}}})
	require.NoError(t, err)
	require.Equal(t, api.ToolsChanged{Stale: 1}, did)

	// An agent calls the tool, and the call is listed with who made it.
	token, _, err := env.Auth.CreateToken(ctx, pat.ID, "agent", 0)
	require.NoError(t, err)
	res, err := agent(t, server, token).CallTool(ctx, &mcp.CallToolParams{Name: "test__echo", Arguments: map[string]any{"text": "hi"}})
	require.NoError(t, err)
	require.False(t, res.IsError)
	calls, err := cli.Calls(ctx, "", api.CallFilter{})
	require.NoError(t, err)
	require.Len(t, calls.Calls, 1)
	require.Empty(t, calls.Next)
	call := calls.Calls[0]
	require.Equal(t, "echo", call.Tool)
	require.Equal(t, "test", call.Connection)
	require.Equal(t, "pat", call.Username)
	require.Equal(t, "agent", call.Credential)
	require.Equal(t, "token", call.CredentialKind)
	require.Equal(t, "ok", call.Outcome)

	// The namespace at a glance, then the connection is removed.
	ns, err := cli.Namespace(ctx, "")
	require.NoError(t, err)
	require.Equal(t, "pat", ns.Name)
	require.Len(t, ns.Connections, 1)
	require.Equal(t, 1, ns.Connections[0].Direct)
	require.NoError(t, cli.RemoveConnection(ctx, "", "test"))
	_, err = cli.Connection(ctx, "", "test", api.ToolFilter{})
	require.True(t, api.IsProblem(err, api.ProblemNotFound))
}

// Rule: an access token reads and calls. It manages only when its maker
// let it, and no token changes its owner's account or administers.
func TestATokenManagesOnlyWhenItWasMadeTo(t *testing.T) {
	env, server := restServer(t)
	ctx := t.Context()
	ada := env.User(t, "ada", true)
	secret, _ := env.CLISignIn(t, ada.ID, "laptop")
	cli := as(server, secret)
	upstream := mcptest.New(t)

	plain, err := cli.CreateToken(ctx, api.NewToken{Name: "reader"})
	require.NoError(t, err)
	require.False(t, plain.Manage)
	managing, err := cli.CreateToken(ctx, api.NewToken{Name: "manager", Manage: true, ExpiresIn: 3600})
	require.NoError(t, err)
	require.True(t, managing.Manage)
	require.NotNil(t, managing.ExpiresAt)

	// The plain token reads, and is refused every change.
	reader := as(server, plain.Secret)
	_, err = reader.Namespace(ctx, "")
	require.NoError(t, err)
	who, err := reader.Whoami(ctx)
	require.NoError(t, err)
	require.False(t, who.Manage)
	_, err = reader.AddConnection(ctx, "", api.NewConnection{Name: "test", Address: upstream.URL})
	require.True(t, api.IsProblem(err, api.ProblemRefused), "%v", err)
	_, err = reader.CreateToken(ctx, api.NewToken{Name: "more"})
	require.True(t, api.IsProblem(err, api.ProblemRefused), "%v", err)

	// The managing token changes the namespace, and still not the account
	// or anyone else's.
	manager := as(server, managing.Secret)
	who, err = manager.Whoami(ctx)
	require.NoError(t, err)
	require.True(t, who.Manage)
	_, err = manager.AddConnection(ctx, "", api.NewConnection{Name: "test", Address: upstream.URL})
	require.NoError(t, err)
	_, err = manager.Account(ctx)
	require.True(t, api.IsProblem(err, api.ProblemRefused), "%v", err)
	err = manager.ChangePassword(ctx, api.NewPassword{New: "a new password for ada"})
	require.True(t, api.IsProblem(err, api.ProblemRefused), "%v", err)
	_, err = manager.People(ctx, api.PersonFilter{})
	require.True(t, api.IsProblem(err, api.ProblemRefused), "%v", err)

	// The CLI's sign-in is the person: it sees the account and administers.
	account, err := cli.Account(ctx)
	require.NoError(t, err)
	require.Len(t, account.Tokens, 2)
	people, err := cli.People(ctx, api.PersonFilter{})
	require.NoError(t, err)
	require.Equal(t, 1, people.Total)
	bo, err := cli.CreatePerson(ctx, api.NewPerson{Username: "bo", Password: "a password for bo to change", MustChangePassword: true})
	require.NoError(t, err)
	disabled := true
	changed, err := cli.ChangePerson(ctx, bo.ID, api.PersonChanges{Disabled: &disabled})
	require.NoError(t, err)
	require.True(t, changed.Person.Disabled)

	// Revoked, a token is nobody.
	require.NoError(t, cli.RevokeToken(ctx, managing.ID))
	_, err = manager.Namespace(ctx, "")
	require.ErrorIs(t, err, api.ErrNotSignedIn)
}

// Rule: nobody outside a namespace can tell it is there. Another person's
// namespace and one that does not exist get the same answer.
func TestAnotherNamespaceIsNotFound(t *testing.T) {
	env, server := restServer(t)
	ctx := t.Context()
	pat := env.User(t, "pat", false)
	ada := env.User(t, "ada", true)
	upstream := mcptest.New(t)
	patSecret, _ := env.CLISignIn(t, pat.ID, "laptop")
	adaSecret, _ := env.CLISignIn(t, ada.ID, "desktop")
	_, err := as(server, patSecret).AddConnection(ctx, "", api.NewConnection{Name: "test", Address: upstream.URL})
	require.NoError(t, err)

	// An administrator is outside it as much as anyone.
	outsider := as(server, adaSecret)
	for _, name := range []string{"pat", "nobody"} {
		_, err = outsider.Namespace(ctx, name)
		require.True(t, api.IsProblem(err, api.ProblemNotFound), "%s: %v", name, err)
		_, err = outsider.Connection(ctx, name, "test", api.ToolFilter{})
		require.True(t, api.IsProblem(err, api.ProblemNotFound), "%s: %v", name, err)
		_, err = outsider.Calls(ctx, name, api.CallFilter{})
		require.True(t, api.IsProblem(err, api.ProblemNotFound), "%s: %v", name, err)
		require.True(t, api.IsProblem(outsider.RemoveConnection(ctx, name, "test"), api.ProblemNotFound), name)
	}
}

// Rule: a request says what is wrong with it in JSON, and a secret that was
// sent is never sent back.
func TestRESTAnswersInJSONAndReturnsNoSecret(t *testing.T) {
	env, server := restServer(t)
	pat := env.User(t, "pat", false)
	secret, _ := env.CLISignIn(t, pat.ID, "laptop")
	upstream := mcptest.New(t)
	upstream.RequireToken("upstream-secret")

	do := func(method, path, body, credential string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, server+path, strings.NewReader(body))
		require.NoError(t, err)
		if credential != "" {
			req.Header.Set("Authorization", "Bearer "+credential)
		}
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = res.Body.Close() }()
		text, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		return res.StatusCode, string(text)
	}

	code, body := do(http.MethodGet, api.NamespacesPath+"/~", "", "")
	require.Equal(t, http.StatusUnauthorized, code)
	require.Contains(t, body, `"error":"not_signed_in"`)

	code, body = do(http.MethodPost, api.NamespacesPath+"/~/connections", `{"name":"test","where":"x"}`, secret)
	require.Equal(t, http.StatusUnprocessableEntity, code)
	require.Contains(t, body, `"error":"invalid"`)
	require.Contains(t, body, "where")

	code, body = do(http.MethodPost, api.NamespacesPath+"/~/connections",
		`{"name":"test","address":"`+upstream.URL+`","credential":{"kind":"bearer","value":"upstream-secret"}}`, secret)
	require.Equal(t, http.StatusCreated, code, body)
	require.NotContains(t, body, "upstream-secret")
	for _, path := range []string{"/~", "/~/connections/test"} {
		code, body = do(http.MethodGet, api.NamespacesPath+path, "", secret)
		require.Equal(t, http.StatusOK, code)
		require.NotContains(t, body, "upstream-secret")
	}

	code, body = do(http.MethodGet, api.NamespacesPath+"/~/calls?after=nonsense", "", secret)
	require.Equal(t, http.StatusUnprocessableEntity, code)
	require.Contains(t, body, `"error":"invalid"`)
}
