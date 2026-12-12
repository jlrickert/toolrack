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
	return restServerWith(t, gateway.Options{})
}

// restServerWith is restServer with a gateway built as opts say.
func restServerWith(t *testing.T, opts gateway.Options) (*authtest.Env, string) {
	t.Helper()
	env := authtest.New(t)
	opts.Guard = gatewaytest.Loopback
	gw := gatewaytest.New(t, env, opts)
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

// Rule: what the pages do with shared namespaces a program does over REST:
// an administrator decides who makes them and makes one for a person; its
// owner lists their namespaces, works in it by its name, makes a token for
// its rack, and removes it. Nobody else finds it.
func TestAProgramWorksWithSharedNamespacesOverREST(t *testing.T) {
	env, server := restServer(t)
	ctx := t.Context()
	pat, sam, root := env.User(t, "pat", false), env.User(t, "sam", false), env.User(t, "root", true)
	secret := func(id int64) string { s, _ := env.CLISignIn(t, id, "laptop"); return s }
	owner, outsider, admin := as(server, secret(pat.ID)), as(server, secret(sam.ID)), as(server, secret(root.ID))

	_, err := owner.AddNamespace(ctx, api.NewNamespace{Name: "team"})
	require.True(t, api.IsProblem(err, api.ProblemInvalid), "%v", err)
	require.True(t, api.IsProblem(owner.SetSharing(ctx, api.NewSharing{PeopleMayMake: true, MostPerPerson: 5}), api.ProblemRefused))
	made, err := admin.AddNamespace(ctx, api.NewNamespace{Name: "team", Owner: "pat"})
	require.NoError(t, err)
	require.Equal(t, api.NamespaceRef{Name: "team"}, made)
	sharing, err := admin.Sharing(ctx)
	require.NoError(t, err)
	require.Equal(t, api.Sharing{MostPerPerson: 10, Namespaces: 1}, sharing)

	list, err := owner.Namespaces(ctx)
	require.NoError(t, err)
	require.Equal(t, api.Namespaces{
		Namespaces:    []api.NamespaceRef{{Name: "pat", Personal: true}, {Name: "team", Role: "owner"}},
		MostPerPerson: 10,
	}, list)
	ns, err := owner.Namespace(ctx, "team")
	require.NoError(t, err)
	require.Equal(t, "owner", ns.Role)
	require.False(t, ns.Personal)
	_, err = owner.AddRack(ctx, "team", "review")
	require.NoError(t, err)
	token, err := owner.CreateToken(ctx, api.NewToken{Name: "agent", Rack: "@team/review"})
	require.NoError(t, err)
	require.Equal(t, "@team/review", token.Rack)

	for _, other := range []*api.Client{outsider, admin} {
		_, err = other.Namespace(ctx, "team")
		require.True(t, api.IsProblem(err, api.ProblemNotFound))
		require.True(t, api.IsProblem(other.RemoveNamespace(ctx, "team"), api.ProblemNotFound))
		_, err = other.CreateToken(ctx, api.NewToken{Name: "agent", Rack: "@team/review"})
		require.True(t, api.IsProblem(err, api.ProblemNotFound))
	}

	require.NoError(t, admin.SetSharing(ctx, api.NewSharing{PeopleMayMake: true, MostPerPerson: 5}))
	mine, err := outsider.AddNamespace(ctx, api.NewNamespace{Name: "crew"})
	require.NoError(t, err)
	require.Equal(t, api.NamespaceRef{Name: "crew", Role: "owner"}, mine)

	require.True(t, api.IsProblem(owner.RemoveNamespace(ctx, ""), api.ProblemInvalid), "a person's own namespace stays")
	require.NoError(t, owner.RemoveNamespace(ctx, "team"))
	_, err = as(server, token.Secret).Whoami(ctx)
	require.Error(t, err, "the token made for its rack stopped working")
	_, err = owner.Namespace(ctx, "team")
	require.True(t, api.IsProblem(err, api.ProblemNotFound))
}

// Rule: a program runs a shared namespace's members, groups and policies
// as the pages do. The
// CLI's sign-in invites, and the person invited lists what waits for them
// and answers; a member reads who is in the namespace and changes nobody;
// and a person leaves at the namespace's membership.
func TestAProgramRunsMembersOverREST(t *testing.T) {
	env, server := restServer(t)
	ctx := t.Context()
	pat, sam := env.User(t, "pat", false), env.User(t, "sam", false)
	_, err := env.Auth.MakeNamespace(ctx, "team", pat.ID, false)
	require.NoError(t, err)
	secret := func(id int64) string { s, _ := env.CLISignIn(t, id, "laptop"); return s }
	owner, invited := as(server, secret(pat.ID)), as(server, secret(sam.ID))

	require.True(t, api.IsProblem(owner.Invite(ctx, "team", api.NewInvitation{Username: "sam", Role: "owner"}), api.ProblemInvalid))
	require.NoError(t, owner.Invite(ctx, "team", api.NewInvitation{Username: "sam", Role: "member"}))
	require.NoError(t, owner.Invite(ctx, "team", api.NewInvitation{Username: "nobody", Role: "member"}), "a name nobody has is answered the same")
	require.True(t, api.IsProblem(owner.Invite(ctx, "", api.NewInvitation{Username: "sam", Role: "member"}), api.ProblemNotFound), "a person's own namespace has no members")
	members, err := owner.Members(ctx, "team")
	require.NoError(t, err)
	require.Len(t, members.Members, 1)
	require.Equal(t, "owner", members.Members[0].Role)
	require.Len(t, members.Invitations, 2)

	_, err = invited.Members(ctx, "team")
	require.True(t, api.IsProblem(err, api.ProblemNotFound), "invited is not in")
	waiting, err := invited.Invitations(ctx)
	require.NoError(t, err)
	require.Len(t, waiting.Invitations, 1)
	require.Equal(t, "team", waiting.Invitations[0].Namespace)
	require.Equal(t, "pat", waiting.Invitations[0].InvitedBy)
	_, err = owner.AnswerInvitation(ctx, waiting.Invitations[0].ID, true)
	require.True(t, api.IsProblem(err, api.ProblemNotFound), "nobody answers for another")
	joined, err := invited.AnswerInvitation(ctx, waiting.Invitations[0].ID, true)
	require.NoError(t, err)
	require.Equal(t, api.NamespaceRef{Name: "team", Role: "member"}, joined)

	// A member reads who is in it, and changes nobody.
	members, err = invited.Members(ctx, "team")
	require.NoError(t, err)
	require.Len(t, members.Members, 2)
	require.Empty(t, members.Invitations)
	require.True(t, api.IsProblem(invited.SetMemberRole(ctx, "team", "sam", "administrator"), api.ProblemRefused))
	require.True(t, api.IsProblem(invited.RemoveMember(ctx, "team", "pat"), api.ProblemRefused))
	_, err = invited.Namespace(ctx, "team")
	require.True(t, api.IsProblem(err, api.ProblemRefused), "what the namespace holds is for those who run it")
	token, err := invited.CreateToken(ctx, api.NewToken{Name: "agent", Rack: "@team/default"})
	require.NoError(t, err)

	// Groups are for those who run it.
	group, err := owner.AddGroup(ctx, "team", "reviewers")
	require.NoError(t, err)
	require.Equal(t, api.Group{Name: "reviewers", Members: []string{}}, group)
	_, err = owner.AddGroup(ctx, "team", "reviewers")
	require.True(t, api.IsProblem(err, api.ProblemInvalid))
	require.NoError(t, owner.AddGroupMember(ctx, "team", "reviewers", "sam"))
	require.True(t, api.IsProblem(owner.AddGroupMember(ctx, "team", "reviewers", "nobody"), api.ProblemInvalid))
	groups, err := owner.Groups(ctx, "team")
	require.NoError(t, err)
	require.Equal(t, api.Groups{Groups: []api.Group{{Name: "reviewers", Members: []string{"sam"}}}}, groups)
	_, err = invited.Groups(ctx, "team")
	require.True(t, api.IsProblem(err, api.ProblemRefused))
	require.True(t, api.IsProblem(invited.RemoveGroupMember(ctx, "team", "reviewers", "sam"), api.ProblemRefused))
	// Policies: who is given which rack. A member is given default with
	// everybody, and the new rack once its group is.
	_, err = owner.AddRack(ctx, "team", "review")
	require.NoError(t, err)
	_, err = invited.CreateToken(ctx, api.NewToken{Name: "reviewer", Rack: "@team/review"})
	require.True(t, api.IsProblem(err, api.ProblemNotFound), "a rack a member is not given is not there for them")
	require.NoError(t, owner.GiveRack(ctx, "team", "review", api.Grantee{Group: "reviewers"}))
	require.True(t, api.IsProblem(owner.GiveRack(ctx, "team", "review", api.Grantee{Member: "nobody"}), api.ProblemInvalid))
	require.True(t, api.IsProblem(owner.GiveRack(ctx, "team", "nothing", api.Grantee{Everyone: true}), api.ProblemNotFound))
	policies, err := owner.Policies(ctx, "team")
	require.NoError(t, err)
	require.Equal(t, api.Policies{Policies: []api.Policy{
		{Rack: "default", Everyone: true, Groups: []string{}, Members: []string{}},
		{Rack: "review", Groups: []string{"reviewers"}, Members: []string{}},
	}}, policies)
	_, err = invited.CreateToken(ctx, api.NewToken{Name: "reviewer", Rack: "@team/review"})
	require.NoError(t, err)
	_, err = invited.Policies(ctx, "team")
	require.True(t, api.IsProblem(err, api.ProblemRefused))
	require.True(t, api.IsProblem(invited.GiveRack(ctx, "team", "review", api.Grantee{Member: "sam"}), api.ProblemRefused))
	require.NoError(t, owner.TakeRack(ctx, "team", "review", api.Grantee{Group: "reviewers"}))
	require.True(t, api.IsProblem(owner.TakeRack(ctx, "team", "review", api.Grantee{Group: "reviewers"}), api.ProblemNotFound))

	require.NoError(t, owner.RemoveGroupMember(ctx, "team", "reviewers", "sam"))
	require.NoError(t, owner.RemoveGroup(ctx, "team", "reviewers"))
	require.True(t, api.IsProblem(owner.RemoveGroup(ctx, "team", "reviewers"), api.ProblemNotFound))

	// Roles, the invitation that never reached anyone, and leaving.
	require.NoError(t, owner.SetMemberRole(ctx, "team", "sam", "administrator"))
	require.True(t, api.IsProblem(owner.LeaveNamespace(ctx, "team"), api.ProblemInvalid), "the last owner stays")
	require.NoError(t, invited.WithdrawInvitation(ctx, "team", members0(t, owner).ID))
	require.NoError(t, invited.LeaveNamespace(ctx, "team"))
	_, err = as(server, token.Secret).Whoami(ctx)
	require.Error(t, err, "the token made for its rack stopped working")
	require.True(t, api.IsProblem(owner.RemoveMember(ctx, "team", "sam"), api.ProblemNotFound))
}

// members0 is the first invitation of the team that waits.
func members0(t *testing.T, c *api.Client) api.Invitation {
	t.Helper()
	v, err := c.Members(t.Context(), "team")
	require.NoError(t, err)
	require.NotEmpty(t, v.Invitations)
	return v.Invitations[0]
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
	require.Zero(t, added.Connection.Direct, "no rack includes a new connection")

	// A rack includes it with a starting mode, which every tool follows
	// until it has its own. A mode that is not one is refused in words, and
	// what a rack does not include is not found in it.
	_, err = cli.RackConnection(ctx, "", "default", "test", api.ToolFilter{})
	require.True(t, api.IsProblem(err, api.ProblemNotFound))
	err = cli.IncludeConnection(ctx, "", "default", "test", "everything")
	require.True(t, api.IsProblem(err, api.ProblemInvalid), "%v", err)
	require.True(t, api.IsProblem(cli.IncludeConnection(ctx, "", "absent", "test", "off"), api.ProblemNotFound))
	require.True(t, api.IsProblem(cli.IncludeConnection(ctx, "", "default", "absent", "off"), api.ProblemNotFound))
	require.NoError(t, cli.IncludeConnection(ctx, "", "default", "test", "direct"))
	in, err := cli.RackConnection(ctx, "pat", "default", "test", api.ToolFilter{Query: "Returns what"})
	require.NoError(t, err)
	require.Equal(t, "default", in.Rack)
	require.Equal(t, "direct", in.Connection.Start)
	require.Equal(t, in.Connection.Tools, in.Connection.Direct)
	require.Equal(t, 1, in.Total)
	require.Len(t, in.Tools, 1)
	require.Equal(t, "direct", in.Tools[0].Mode)
	require.Equal(t, "inherit", in.Tools[0].Setting)
	require.True(t, in.Tools[0].Offered)
	// Rule: a rack is read with one of its connections opened, in one
	// request: the same connection and tools, under the rack. A connection
	// the rack does not include opens nothing.
	with, err := cli.RackWith(ctx, "", "default", "test", api.ToolFilter{Query: "Returns what"})
	require.NoError(t, err)
	require.Equal(t, "default", with.Rack.Name)
	require.NotNil(t, with.Open)
	require.Equal(t, in, *with.Open)
	plain, err := cli.Rack(ctx, "", "default")
	require.NoError(t, err)
	require.Nil(t, plain.Open)
	require.Equal(t, plain.Connections, with.Connections)
	_, err = cli.RackWith(ctx, "", "default", "absent", api.ToolFilter{})
	require.True(t, api.IsProblem(err, api.ProblemNotFound))

	// Including again sets the starting mode again.
	require.NoError(t, cli.IncludeConnection(ctx, "", "default", "test", "off"))

	// One request shows the connection with its tools, and one decides.
	shown, err := cli.Connection(ctx, "pat", "test", api.ToolFilter{Query: "Returns what"})
	require.NoError(t, err)
	require.Len(t, shown.Tools, 1)
	echo := shown.Tools[0]
	require.Equal(t, "test__echo", echo.FullName)
	require.False(t, echo.Offered)
	require.Equal(t, []api.InRack{{Rack: "default", Start: "off"}}, shown.Racks)
	did, err := cli.ChangeTools(ctx, "", "test", api.ToolChanges{Modes: []api.ToolDecision{{Tool: echo.ID, Hash: echo.Hash, Mode: "direct"}}})
	require.NoError(t, err)
	require.Equal(t, api.ToolsChanged{Changed: 1}, did)

	// Rule: one tool is read by its id with everything its server says
	// about it, and its mode in the rack asked about. What the server left
	// unsaid is left out, and a tool that is not the connection's is not
	// found.
	yes := true
	upstream.Describe(&mcp.Tool{
		Name: "wipe", Description: "Removes a note.", OutputSchema: map[string]any{"type": "object"},
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &yes, IdempotentHint: true},
	})
	_, err = cli.RefreshConnection(ctx, "", "test")
	require.NoError(t, err)
	all, err := cli.Connection(ctx, "", "test", api.ToolFilter{Query: "Removes a note"})
	require.NoError(t, err)
	require.Len(t, all.Tools, 1)
	wipe, err := cli.Tool(ctx, "", "test", "default", all.Tools[0].ID)
	require.NoError(t, err)
	require.Equal(t, "test__wipe", wipe.FullName)
	require.Equal(t, &yes, wipe.Destructive)
	require.True(t, wipe.Idempotent)
	require.Nil(t, wipe.OpenWorld)
	require.JSONEq(t, `{"type":"object"}`, string(wipe.OutputSchema))
	require.Equal(t, "off", wipe.Mode)
	one, err := cli.Tool(ctx, "", "test", "", echo.ID)
	require.NoError(t, err)
	require.Equal(t, "direct", one.Mode)
	require.Nil(t, one.Destructive)
	require.Nil(t, one.OutputSchema)
	_, err = cli.Tool(ctx, "", "test", "", 999999)
	require.True(t, api.IsProblem(err, api.ProblemNotFound))
	_, err = cli.Tool(ctx, "", "test", "absent", echo.ID)
	require.True(t, api.IsProblem(err, api.ProblemNotFound))

	// A decision about a definition that is not the tool's is left alone.
	did, err = cli.ChangeTools(ctx, "", "test", api.ToolChanges{Modes: []api.ToolDecision{{Tool: echo.ID, Hash: "stale", Mode: "off"}}})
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

	// Taken out of the rack, its tools are not an agent's there, and a
	// tool's own setting is forgotten.
	require.NoError(t, cli.ExcludeConnection(ctx, "", "default", "test"))
	_, err = agent(t, server, token).CallTool(ctx, &mcp.CallToolParams{Name: "test__echo", Arguments: map[string]any{"text": "hi"}})
	require.ErrorContains(t, err, "unknown tool")
	require.NoError(t, cli.IncludeConnection(ctx, "", "default", "test", "off"))
	in, err = cli.RackConnection(ctx, "", "default", "test", api.ToolFilter{State: "direct"})
	require.NoError(t, err)
	require.Zero(t, in.Total)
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

// Rule: a program adds a hosted connection and sets its account up over
// REST, a step at a time, as a person does on the pages. Reading where the
// setup stands is a read; taking a step manages.
func TestAProgramSetsUpAHostedConnectionOverREST(t *testing.T) {
	service := mcptest.NewConnector(t)
	env, server := restServerWith(t, gateway.Options{Connectors: gatewaytest.Connectors(service)})
	ctx := t.Context()
	pat := env.User(t, "pat", false)
	secret, _ := env.CLISignIn(t, pat.ID, "laptop")
	cli := as(server, secret)

	ns, err := cli.Namespace(ctx, "")
	require.NoError(t, err)
	require.Len(t, ns.Connectors, 1)
	require.Equal(t, "test", ns.Connectors[0].Name)
	require.NotEmpty(t, ns.Connectors[0].Warning)
	require.Equal(t, []string{"send"}, ns.Connectors[0].Features[0].Tools)
	require.Empty(t, ns.Connectors[0].Connection)

	added, err := cli.AddConnection(ctx, "", api.NewConnection{Name: "phone", Connector: "test"})
	require.NoError(t, err)
	require.Equal(t, "hosted", added.Connection.Kind)
	require.Equal(t, "test", added.Connection.Connector)
	require.Empty(t, added.Connection.Address)

	setup, err := cli.ConnectionSetup(ctx, "", "phone")
	require.NoError(t, err)
	require.Equal(t, "needed", setup.State)
	require.Equal(t, "sign-in", setup.Form.Action)

	// A token reads where the setup stands, and takes a step only when it
	// was made to manage.
	plain, err := cli.CreateToken(ctx, api.NewToken{Name: "reader"})
	require.NoError(t, err)
	reader := as(server, plain.Secret)
	_, err = reader.ConnectionSetup(ctx, "", "phone")
	require.NoError(t, err)
	_, err = reader.SetUpConnection(ctx, "", "phone", api.SetupStep{Action: "sign-in"})
	var problem *api.Error
	require.ErrorAs(t, err, &problem)
	require.Equal(t, http.StatusForbidden, problem.Status)

	setup, err = cli.SetUpConnection(ctx, "", "phone", api.SetupStep{Action: "sign-in", Fields: map[string]string{"phone": "555 0100"}})
	require.NoError(t, err)
	require.Equal(t, "waiting", setup.State)
	require.Equal(t, mcptest.SetupCode, setup.Show[0].Text)
	require.True(t, strings.HasPrefix(string(setup.Show[1].Image), "\x89PNG"))
	setup, err = cli.SetUpConnection(ctx, "", "phone", api.SetupStep{Action: "finish"})
	require.NoError(t, err)
	require.Equal(t, "ready", setup.State)

	_, err = cli.RefreshConnection(ctx, "", "phone")
	require.NoError(t, err)
	detail, err := cli.Connection(ctx, "", "phone", api.ToolFilter{Query: "send"})
	require.NoError(t, err)
	require.Equal(t, "ready", detail.Setup.State)
	require.Len(t, detail.Tools, 1)
	require.Equal(t, "send", detail.Tools[0].Feature)
	require.True(t, detail.Tools[0].Allowed)

	// A credential is not this kind of connection's to have.
	err = cli.SetCredential(ctx, "", "phone", api.Credential{Kind: "bearer", Value: "a value made for this test"})
	require.ErrorAs(t, err, &problem)
	require.Equal(t, http.StatusUnprocessableEntity, problem.Status)

	// The setup of a connection that is not hosted is not there.
	_, err = cli.AddConnection(ctx, "", api.NewConnection{Name: "plain", Address: mcptest.New(t).URL})
	require.NoError(t, err)
	_, err = cli.ConnectionSetup(ctx, "", "plain")
	require.ErrorAs(t, err, &problem)
	require.Equal(t, http.StatusNotFound, problem.Status)

	require.NoError(t, cli.RemoveConnection(ctx, "", "phone"))
	require.Len(t, service.Erased(), 1)
}
