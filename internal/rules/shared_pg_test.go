package rules_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// team is a world with a shared namespace, team, that an administrator of
// the server made for pat. sam is a person who is not in it, and ada the
// administrator, who is not in it either.
type team struct {
	*world
	pat, sam, ada asker
}

func newTeam(t *testing.T) *team {
	t.Helper()
	return newTeamIn(t, newWorld(t))
}

// newTeamIn is newTeam in a world that is already built.
func newTeamIn(t *testing.T, in *world) *team {
	t.Helper()
	w := &team{world: in}
	w.env.User(t, "pat", false)
	w.env.User(t, "sam", false)
	w.env.User(t, "ada", true)
	w.ada = w.browser(t, "an administrator of the server, who is not in it", "ada")
	made, err := w.core.AddNamespace(t.Context(), w.ada.actor, core.NewNamespace{Name: "team", Owner: "pat"})
	require.NoError(t, err)
	require.Equal(t, core.Namespace{ID: made.ID, Name: "team"}, made, "the administrator made it and has no role in it")
	// A person's namespaces come with them when they sign in.
	w.pat = w.browser(t, "the owner's browser", "pat")
	w.sam = w.browser(t, "a person who is not in it", "sam")
	return w
}

// Rule: a shared namespace is its members' alone. Its owner does there
// what a person does in their own namespace, through every door. To
// anybody else it is not there: an administrator of the server included,
// whose token that may manage gets the same answer, and the answer is the
// one a namespace nobody has gets.
func TestASharedNamespaceIsItsMembersAlone(t *testing.T) {
	w := newTeam(t)
	ctx := t.Context()
	adaCLI, _ := w.env.CLISignIn(t, w.ada.actor.Person.ID, "desktop")
	managing, _, err := w.core.CreateToken(ctx, w.program(t, "", adaCLI).actor, core.NewToken{Name: "manager", Manage: true})
	require.NoError(t, err)
	outside := []asker{w.sam, w.ada, w.program(t, "an administrator's token that may manage", managing)}

	asked := 0
	for _, wf := range workflows {
		rest, page := wf.rest.in(ownInREST, "/api/v1/namespaces/team"), wf.page.in(ownInPage, "/@team")
		if rest == nil && page == nil && wf.method != "Open" {
			// In no namespace.
			continue
		}
		asked++
		for _, who := range outside {
			what := who.name + " asks to " + wf.name
			require.ErrorIs(t, wf.core(ctx, w.core, who.actor, "team"), core.ErrNotFound, "the core: %s", what)
			if rest != nil {
				got := w.send(ctx, t, who, rest.method, rest.path, rest.json, nil)
				nobodys := wf.rest.in(ownInREST, "/api/v1/namespaces/nobodys")
				none := w.send(ctx, t, who, nobodys.method, nobodys.path, nobodys.json, nil)
				require.Equal(t, 404, got.code, "REST: %s: %s", what, got.body)
				require.Equal(t, none, got, "REST: %s is answered as a namespace nobody has is", what)
			}
			if page != nil && who.credential == "" {
				got := w.send(ctx, t, who, page.method, page.path, "", page.form)
				nobodys := wf.page.in(ownInPage, "/@nobodys")
				none := w.send(ctx, t, who, nobodys.method, nobodys.path, "", nobodys.form)
				require.Equal(t, 404, got.code, "the pages: %s", what)
				require.Equal(t, none, got, "the pages: %s is answered as a namespace nobody has is", what)
			}
		}
		if wf.once {
			continue
		}
		what := "its owner asks to " + wf.name
		require.Equal(t, yes, coreAnswer(wf.core(ctx, w.core, w.pat.actor, "team")), "the core: %s", what)
		if rest != nil {
			got := w.send(ctx, t, w.pat, rest.method, rest.path, rest.json, nil)
			require.Equal(t, yes, httpAnswer(t, got), "REST: %s: %d %s", what, got.code, got.body)
		}
		if page != nil {
			got := w.send(ctx, t, w.pat, page.method, page.path, "", page.form)
			require.Equal(t, yes, httpAnswer(t, got), "the pages: %s: %d", what, got.code)
		}
	}
	require.Greater(t, asked, 30, "the table's workflows that are in a namespace were asked")

	// The pages that only a shared namespace has are not there either.
	for _, path := range []string{"/@team/members", "/@team/groups", "/@team/policies"} {
		require.Equal(t, 200, w.send(ctx, t, w.pat, "GET", path, "", nil).code, path)
		for _, who := range []asker{w.sam, w.ada} {
			require.Equal(t, 404, w.send(ctx, t, who, "GET", path, "", nil).code, "%s asks for %s", who.name, path)
		}
	}
	// Through the agent endpoint its owner reads and calls, and no more.
	served, err := w.core.Serve(ctx, w.pat.actor, "@team/default")
	require.NoError(t, err)
	_, err = w.core.AddRack(ctx, served, "team", "more")
	require.ErrorIs(t, err, core.ErrRefused)
	for _, who := range outside {
		_, err := w.core.Serve(ctx, who.actor, "@team/default")
		require.ErrorIs(t, err, core.ErrNotFound, who.name)
	}
}

// Rule: only an administrator of the server makes a shared namespace,
// naming its owner, until an administrator lets every person make their
// own. Then one person owns no more than the number set. A namespace's
// name comes from the pool usernames come from: neither takes the other's.
func TestWhoMakesASharedNamespace(t *testing.T) {
	w := newTeam(t)
	ctx := t.Context()

	list, err := w.core.Namespaces(ctx, w.pat.actor)
	require.NoError(t, err)
	require.False(t, list.MayMake, "people do not make their own until an administrator says so")
	require.Equal(t, []core.Namespace{{ID: list.Shared[0].ID, Name: "team", Role: core.RoleOwner}}, list.Shared)
	_, err = w.core.AddNamespace(ctx, w.pat.actor, core.NewNamespace{Name: "crew"})
	require.ErrorIs(t, err, core.ErrNamespacesClosed)
	// Naming yourself is no way round it, and naming another is refused.
	_, err = w.core.AddNamespace(ctx, w.pat.actor, core.NewNamespace{Name: "crew", Owner: "pat"})
	require.ErrorIs(t, err, core.ErrNamespacesClosed)
	_, err = w.core.AddNamespace(ctx, w.pat.actor, core.NewNamespace{Name: "crew", Owner: "sam"})
	require.ErrorIs(t, err, core.ErrRefused)

	// An administrator makes as many as they like, for themselves too.
	mine, err := w.core.AddNamespace(ctx, w.ada.actor, core.NewNamespace{Name: "ops"})
	require.NoError(t, err)
	require.Equal(t, core.RoleOwner, mine.Role)
	_, err = w.core.AddNamespace(ctx, w.ada.actor, core.NewNamespace{Name: "lab", Owner: "nobody"})
	require.NotEmpty(t, core.UserText(err), "an owner who is not an account is said")
	sharing, err := w.core.Sharing(ctx, w.ada.actor)
	require.NoError(t, err)
	require.Equal(t, core.SharingView{Sharing: core.Sharing{MostPerPerson: 10}, Namespaces: 2}, sharing)

	// One pool of names.
	for name, want := range map[string]error{
		"team": core.ErrNamespaceTaken, "sam": core.ErrNamespaceTaken, "Not A Name": core.ErrInvalidNamespace, "": core.ErrInvalidNamespace,
	} {
		_, err = w.core.AddNamespace(ctx, w.ada.actor, core.NewNamespace{Name: name})
		require.ErrorIs(t, err, want, name)
	}
	_, err = w.core.CreatePerson(ctx, w.ada.actor, core.NewPerson{Username: "team", Password: "a long enough password"})
	require.ErrorIs(t, err, core.ErrUsernameTaken, "a namespace's name is no longer a username to take")

	// The switch, and the number.
	require.NotEmpty(t, core.UserText(w.core.SetSharing(ctx, w.ada.actor, core.Sharing{PeopleMayMake: true})), "a number is needed")
	require.NoError(t, w.core.SetSharing(ctx, w.ada.actor, core.Sharing{PeopleMayMake: true, MostPerPerson: 2}))
	list, err = w.core.Namespaces(ctx, w.pat.actor)
	require.NoError(t, err)
	require.True(t, list.MayMake)
	crew, err := w.core.AddNamespace(ctx, w.pat.actor, core.NewNamespace{Name: "crew"})
	require.NoError(t, err)
	require.Equal(t, core.RoleOwner, crew.Role)
	// The one the administrator made for them counts.
	_, err = w.core.AddNamespace(ctx, w.pat.actor, core.NewNamespace{Name: "more"})
	require.ErrorIs(t, err, core.ErrTooManyNamespaces)
	// What a person holds an agent to, a token that cannot manage, makes
	// none; one that may manage does, as its person.
	samCLI, _ := w.env.CLISignIn(t, w.sam.actor.Person.ID, "laptop")
	plain, _, err := w.core.CreateToken(ctx, w.program(t, "", samCLI).actor, core.NewToken{Name: "agent"})
	require.NoError(t, err)
	_, err = w.core.AddNamespace(ctx, w.program(t, "", plain).actor, core.NewNamespace{Name: "sams"})
	require.ErrorIs(t, err, core.ErrRefused)

	// Turned off again, what was made stays.
	require.NoError(t, w.core.SetSharing(ctx, w.ada.actor, core.Sharing{MostPerPerson: 2}))
	_, err = w.core.AddNamespace(ctx, w.sam.actor, core.NewNamespace{Name: "sams"})
	require.ErrorIs(t, err, core.ErrNamespacesClosed)
	again := w.browser(t, "the owner's browser, signed in again", "pat")
	_, err = w.core.Open(ctx, again.actor, "crew")
	require.NoError(t, err)
}

// Rule: what is added to a shared namespace is the namespace's. It has its
// own connections and racks, an access token is made for one of its racks
// by somebody who runs it, and an agent given that token is served that
// rack and no other. Removing the namespace takes all of it, and the
// tokens stop working. A person's own namespace is never removed, and what
// is a person's, a relay or a connector, is not added to a shared one.
func TestASharedNamespaceHoldsItsOwn(t *testing.T) {
	w := newTeam(t)
	ctx := t.Context()
	opened, err := w.core.Open(ctx, w.pat.actor, "team")
	require.NoError(t, err)
	require.Equal(t, core.Namespace{ID: opened.ID, Name: "team", Role: core.RoleOwner}, opened)

	c := gatewaytest.Connect(t, w.gw, opened.ID, "test", mcptest.New(t))
	gatewaytest.SetMode(t, w.gw, c, gateway.ModeDirect, "echo")
	theirs, err := w.core.Namespace(ctx, w.pat.actor, "team")
	require.NoError(t, err)
	require.Len(t, theirs.Connections, 1)
	own, err := w.core.Namespace(ctx, w.pat.actor, core.Own)
	require.NoError(t, err)
	require.Empty(t, own.Connections, "the person's own namespace holds nothing of it")

	// The racks a token can be made for: their own, then the team's.
	account, err := w.core.Account(ctx, w.pat.actor)
	require.NoError(t, err)
	require.Equal(t, []core.TokenRack{{Namespace: "pat", Own: true, Name: "default"}, {Namespace: "team", Name: "default"}}, account.Racks)

	_, _, err = w.core.CreateToken(ctx, w.pat.actor, core.NewToken{Name: "manager", Manage: true, Rack: "@team/default"})
	require.NotEmpty(t, core.UserText(err), "a token that manages is held to no rack")
	_, _, err = w.core.CreateToken(ctx, w.sam.actor, core.NewToken{Name: "agent", Rack: "@team/default"})
	require.ErrorIs(t, err, core.ErrNotFound)
	secret, made, err := w.core.CreateToken(ctx, w.pat.actor, core.NewToken{Name: "agent", Rack: "@team/default"})
	require.NoError(t, err)
	require.Equal(t, "team", made.RackNamespace)

	agent := w.program(t, "an agent", secret)
	served, err := w.core.Serve(ctx, agent.actor, "")
	require.NoError(t, err)
	rack, _ := served.Rack()
	require.Equal(t, "@team/default", rack.Address())
	_, err = w.core.Serve(ctx, agent.actor, "@pat/default")
	require.ErrorIs(t, err, core.ErrRefused)
	res, err := w.core.CallTool(ctx, served, "test__echo", json.RawMessage(`{"text":"hi"}`))
	require.NoError(t, err)
	require.False(t, res.IsError, gatewaytest.Text(t, res))
	calls, err := w.core.Calls(ctx, w.pat.actor, "team", core.CallFilter{})
	require.NoError(t, err)
	require.Len(t, calls.Calls, 1, "the call is in the namespace's record")
	// A project is a person's: a rack of a shared namespace comes without.
	_, err = w.core.ServeProject(ctx, w.pat.actor, "@team/default", "site-1a2b3c4d")
	require.NoError(t, err)

	// What is a person's stays in their own namespace.
	_, err = w.core.AddRelayConnection(ctx, w.pat.actor, "team", "files", "laptop", "files")
	require.NotEmpty(t, core.UserText(err))
	_, err = w.core.AddHostedConnection(ctx, w.pat.actor, "team", "mail", "mail")
	require.NotEmpty(t, core.UserText(err))

	// Removing.
	require.NotEmpty(t, core.UserText(w.core.RemoveNamespace(ctx, w.pat.actor, core.Own)), "a person's own namespace stays")
	require.ErrorIs(t, w.core.RemoveNamespace(ctx, served, "team"), core.ErrRefused, "nothing through the agent endpoint removes it")
	require.ErrorIs(t, w.core.RemoveNamespace(ctx, w.sam.actor, "team"), core.ErrNotFound)
	require.NoError(t, w.core.RemoveNamespace(ctx, w.pat.actor, "team"))

	_, err = w.core.Authenticate(ctx, secret)
	require.ErrorIs(t, err, core.ErrInvalidCredential, "the token made for its rack stopped working")
	after := w.browser(t, "the owner's browser, signed in again", "pat")
	_, err = w.core.Open(ctx, after.actor, "team")
	require.ErrorIs(t, err, core.ErrNotFound)
	sharing, err := w.core.Sharing(ctx, w.ada.actor)
	require.NoError(t, err)
	require.Zero(t, sharing.Namespaces)
	// And the name is free again.
	_, err = w.core.AddNamespace(ctx, w.ada.actor, core.NewNamespace{Name: "team", Owner: "sam"})
	require.NoError(t, err)
}
