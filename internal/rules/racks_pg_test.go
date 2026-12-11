package rules_test

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// racked is a person with two racks that offer different tools: echo in
// the default rack and fail in the one named review.
type racked struct {
	*world
	person asker
	secret string
}

func newRacked(t *testing.T) *racked {
	t.Helper()
	r := &racked{world: newWorld(t)}
	pat := r.env.User(t, "pat", false)
	r.secret, _ = r.env.CLISignIn(t, pat.ID, "laptop")
	r.person = r.program(t, "a person's CLI sign-in", r.secret)
	c := gatewaytest.Connect(t, r.gw, pat.NamespaceID, "test", mcptest.New(t))
	review, err := r.core.AddRack(t.Context(), r.person.actor, core.Own, "review")
	require.NoError(t, err)
	gatewaytest.SetMode(t, r.gw, c, gateway.ModeDirect, "echo")
	gatewaytest.SetModeIn(t, r.gw, c, review.ID, gateway.ModeDirect, "fail")
	return r
}

// token makes an access token for a rack and returns it with its actor.
func (r *racked) token(t *testing.T, name, rack string) (string, core.Actor) {
	t.Helper()
	secret, _, err := r.core.CreateToken(t.Context(), r.person.actor, core.NewToken{Name: name, Rack: rack})
	require.NoError(t, err)
	a, err := r.core.Authenticate(t.Context(), secret)
	require.NoError(t, err)
	return secret, a
}

// offered lists what an actor that has been served a rack is offered of
// its connections' tools. toolrack's own, which come with them, have their
// own tests.
func (r *racked) offered(t *testing.T, a core.Actor) []string {
	t.Helper()
	tools, err := r.core.OfferedTools(t.Context(), a)
	require.NoError(t, err)
	out := []string{}
	for _, tool := range tools {
		if !gateway.IsBuiltin(tool.FullName) {
			out = append(out, tool.FullName)
		}
	}
	return out
}

// Rule: an agent is served exactly one rack. An access token that cannot
// manage is served the rack it was made for, and naming another is
// refused, not ignored. A CLI sign-in, a browser, or a token made to
// manage is served the rack it names, and the default when it names none. A rack that does not exist and one in a namespace the
// asker is not in get the same answer.
func TestAnAgentIsServedOneRack(t *testing.T) {
	r := newRacked(t)
	ctx := t.Context()
	r.env.User(t, "sam", false)
	_, forDefault := r.token(t, "for default", "")
	_, forReview := r.token(t, "for review", "review")

	serve := func(a core.Actor, address string) core.Actor {
		t.Helper()
		served, err := r.core.Serve(ctx, a, address)
		require.NoError(t, err, address)
		return served
	}

	// A token is served its own rack, named or not.
	for _, address := range []string{"", "review", "@pat/review"} {
		served := serve(forReview, address)
		rack, ok := served.Rack()
		require.True(t, ok)
		require.Equal(t, "@pat/review", rack.Address())
		require.Equal(t, []string{"test__fail"}, r.offered(t, served))
	}
	for _, address := range []string{"", "default", "@pat/default"} {
		require.Equal(t, []string{"test__echo"}, r.offered(t, serve(forDefault, address)))
	}
	// Naming another is refused, whichever way round.
	for _, address := range []string{"default", "@pat/default", "absent"} {
		_, err := r.core.Serve(ctx, forReview, address)
		require.ErrorIs(t, err, core.ErrRefused, address)
	}
	_, err := r.core.Serve(ctx, forDefault, "review")
	require.ErrorIs(t, err, core.ErrRefused)

	// A person's own sign-in is served what it names, and so is a token
	// made to manage. Such a token is made for no rack: one cannot be
	// made that names a rack it would not be held to.
	browser := r.browser(t, "a person's browser", "pat")
	managing := func(name, rack string) core.Actor {
		secret, _, err := r.core.CreateToken(ctx, r.person.actor, core.NewToken{Name: name, Manage: true, Rack: rack})
		require.NoError(t, err)
		a, err := r.core.Authenticate(ctx, secret)
		require.NoError(t, err)
		return a
	}
	_, _, err = r.core.CreateToken(ctx, r.person.actor, core.NewToken{Name: "manages from review", Manage: true, Rack: "review"})
	require.Contains(t, core.UserText(err), "not held to one rack")
	for _, who := range []core.Actor{r.person.actor, browser.actor, managing("manages", ""), managing("manages by name", "default")} {
		require.Equal(t, []string{"test__echo"}, r.offered(t, serve(who, "")))
		require.Equal(t, []string{"test__echo"}, r.offered(t, serve(who, "default")))
		require.Equal(t, []string{"test__fail"}, r.offered(t, serve(who, "review")))
		require.Equal(t, []string{"test__fail"}, r.offered(t, serve(who, "@pat/review")))

		// No rack, no namespace, another's namespace, and what is not an
		// address at all: one answer.
		for _, address := range []string{"absent", "@pat/absent", "@sam/default", "@nobody/default", "@pat", "@/review", "pat/review", "@pat/review/more", "@pat/"} {
			_, err := r.core.Serve(ctx, who, address)
			require.ErrorIs(t, err, core.ErrNotFound, address)
		}
	}
	// Served a rack, a token made to manage is an agent like any other:
	// it manages nothing through the agent endpoint.
	through := serve(managing("manages and serves", ""), "review")
	require.False(t, through.May(core.Manage))
	_, err = r.core.AddRack(ctx, through, core.Own, "another")
	require.ErrorIs(t, err, core.ErrRefused)

	// A token learns no more than a person does about another's racks.
	_, err = r.core.Serve(ctx, forReview, "@sam/default")
	require.ErrorIs(t, err, core.ErrNotFound)

	// Nobody is served nothing.
	_, err = r.core.Serve(ctx, core.Actor{}, "")
	require.ErrorIs(t, err, core.ErrNotSignedIn)
	_, err = r.core.Serve(ctx, core.Actor{}, "@pat/")
	require.ErrorIs(t, err, core.ErrNotSignedIn)

	// Only Serve gives a rack: an actor that was not served one is offered
	// nothing and calls nothing.
	_, err = r.core.OfferedTools(ctx, forReview)
	require.ErrorIs(t, err, core.ErrNoRack)
	_, err = r.core.CallTool(ctx, r.person.actor, "test__echo", nil)
	require.ErrorIs(t, err, core.ErrNoRack)

	// A call reaches the rack's tools and no others, and its record names
	// the rack.
	_, err = r.core.CallTool(ctx, serve(forReview, ""), "test__echo", nil)
	require.ErrorIs(t, err, core.ErrNoSuchTool)
	_, err = r.core.CallTool(ctx, serve(forReview, ""), "test__fail", nil)
	require.NoError(t, err)
	calls, err := r.core.Calls(ctx, r.person.actor, core.Own, core.CallFilter{})
	require.NoError(t, err)
	require.Len(t, calls.Calls, 1)
	require.Equal(t, "review", calls.Calls[0].Rack)
	require.Equal(t, "for review", calls.Calls[0].Credential)
}

// Rule: removing a rack ends the access tokens made for it, and no others.
// The default rack cannot be removed. A token is made for a rack that
// exists.
func TestRemovingARackEndsItsTokens(t *testing.T) {
	r := newRacked(t)
	ctx := t.Context()
	keep, _ := r.token(t, "for default", "")
	gone, _ := r.token(t, "for review", "review")

	view, err := r.core.Racks(ctx, r.person.actor, core.Own)
	require.NoError(t, err)
	require.Len(t, view.Racks, 2)
	require.Equal(t, core.DefaultRack, view.Racks[0].Name)
	require.Equal(t, 1, view.Racks[0].Tokens)
	require.Equal(t, 1, view.Racks[1].Tokens)

	_, _, err = r.core.CreateToken(ctx, r.person.actor, core.NewToken{Name: "for nothing", Rack: "absent"})
	require.ErrorIs(t, err, core.ErrNotFound)

	err = r.core.RemoveRack(ctx, r.person.actor, core.Own, core.DefaultRack)
	require.NotEmpty(t, core.UserText(err), "refused in words for a person: %v", err)
	require.ErrorIs(t, r.core.RemoveRack(ctx, r.person.actor, core.Own, "absent"), core.ErrNotFound)

	require.NoError(t, r.core.RemoveRack(ctx, r.person.actor, core.Own, "review"))
	_, err = r.core.Authenticate(ctx, gone)
	require.ErrorIs(t, err, core.ErrInvalidCredential)
	_, err = r.core.Authenticate(ctx, keep)
	require.NoError(t, err)
	account, err := r.core.Account(ctx, r.person.actor)
	require.NoError(t, err)
	require.Len(t, account.Tokens, 1)
	require.Equal(t, core.DefaultRack, account.Tokens[0].Rack)

	// The tools stay with their connection.
	conn, err := r.core.Connection(ctx, r.person.actor, core.Own, core.ByName("test"), "", core.ToolFilter{})
	require.NoError(t, err)
	require.Equal(t, 4, conn.Total)
	_, err = r.core.Connection(ctx, r.person.actor, core.Own, core.ByName("test"), "review", core.ToolFilter{})
	require.ErrorIs(t, err, core.ErrNotFound)
}

// Rule: a connection's tools are decided for one rack at a time, and a
// decision for a rack that is not the namespace's is not found.
func TestToolsAreDecidedForOneRack(t *testing.T) {
	r := newRacked(t)
	ctx := t.Context()

	in := func(rack string) core.ConnectionView {
		t.Helper()
		v, err := r.core.Connection(ctx, r.person.actor, core.Own, core.ByName("test"), rack, core.ToolFilter{State: core.StateDirect})
		require.NoError(t, err)
		return v
	}
	require.Equal(t, core.DefaultRack, in("").Rack.Name)
	require.Len(t, in("").Racks, 2)
	require.Equal(t, "echo", in("").Tools[0].Name)
	require.Equal(t, "fail", in("review").Tools[0].Name)
	require.Equal(t, 1, in("review").Connection.Direct)

	echo := in("").Tools[0]
	decide := func(rack, mode string) (core.ToolsChanged, error) {
		return r.core.ChangeTools(ctx, r.person.actor, core.Own, core.ByName("test"), core.ToolChanges{
			Rack: rack, Modes: []core.ModeChange{{Seen: core.Seen{ToolID: echo.ID, Hash: echo.Hash}, Mode: mode}},
		})
	}
	did, err := decide("review", core.ModeDirect)
	require.NoError(t, err)
	require.Equal(t, 1, did.Changed)
	require.Len(t, in("review").Tools, 2)
	require.Len(t, in("").Tools, 1, "the default rack is as it was")

	_, err = decide("absent", core.ModeDirect)
	require.ErrorIs(t, err, core.ErrNotFound)
}

// Rule: a rack is its namespace's, and so is its name. An administrator of
// the service sees that a person has a token, and through no door which
// rack it was made for.
func TestAnAdministratorIsNotShownAPersonsRacks(t *testing.T) {
	r := newRacked(t)
	ctx := t.Context()
	r.token(t, "for the reviewer", "review")
	pat := r.person.actor.Person.ID
	r.env.User(t, "root", true)
	admin := r.browser(t, "an administrator", "root")

	// The person's own account names the rack.
	own, err := r.core.Account(ctx, r.person.actor)
	require.NoError(t, err)
	require.Len(t, own.Tokens, 1)
	require.Equal(t, "review", own.Tokens[0].Rack)

	seen, err := r.core.Person(ctx, admin.actor, pat)
	require.NoError(t, err)
	require.Len(t, seen.Tokens, 1)
	require.Equal(t, "for the reviewer", seen.Tokens[0].Name)
	require.Empty(t, seen.Tokens[0].Rack)
	require.Empty(t, seen.Tokens[0].RackNamespace)
	require.Zero(t, seen.Tokens[0].RackID)

	id := strconv.FormatInt(pat, 10)
	for _, path := range []string{"/admin/users/" + id, "/api/v1/admin/users/" + id} {
		got := r.send(ctx, t, admin, "GET", path, "", nil)
		require.Equal(t, 200, got.code, path)
		require.Contains(t, got.body, "for the reviewer", path)
		require.NotContains(t, got.body, "@pat/", path)
		require.NotContains(t, got.body, "Rack", path)
		require.NotContains(t, got.body, `"rack"`, path)
	}
}

// Rule: a rack offers a connection's tools only once a person has included
// the connection in it, with the mode its tools start at. An agent served
// the rack, by name or as the default, gets what that rack includes and
// nothing of what another does, and cannot include anything itself.
func TestARackIncludesAConnectionForItsAgents(t *testing.T) {
	r := newRacked(t)
	ctx := t.Context()
	gatewaytest.Connect(t, r.gw, r.person.actor.Person.NamespaceID, "mail", mcptest.New(t))
	_, forDefault := r.token(t, "for default", "")
	_, forReview := r.token(t, "for review", "review")
	served := func(a core.Actor, address string) core.Actor {
		t.Helper()
		out, err := r.core.Serve(ctx, a, address)
		require.NoError(t, err)
		return out
	}
	agents := map[string][]core.Actor{
		"default": {served(forDefault, ""), served(r.person.actor, ""), served(r.person.actor, "@pat/default")},
		"review":  {served(forReview, ""), served(r.person.actor, "review")},
	}

	// A connection no rack includes does not exist for any agent.
	for _, list := range agents {
		for _, a := range list {
			require.NotContains(t, r.offered(t, a), "mail__echo")
			_, err := r.core.CallTool(ctx, a, "mail__echo", nil)
			require.ErrorIs(t, err, core.ErrNoSuchTool)
		}
	}
	_, err := r.core.RackConnection(ctx, r.person.actor, core.Own, "review", core.ByName("mail"), core.ToolFilter{})
	require.ErrorIs(t, err, core.ErrNotFound, "a rack has no page for what it does not include")

	// An agent cannot include it, whatever signed it in.
	for _, list := range agents {
		for _, a := range list {
			err := r.core.IncludeConnection(ctx, a, core.Own, "review", core.ByName("mail"), core.ModeDirect)
			require.ErrorIs(t, err, core.ErrRefused)
			require.ErrorIs(t, r.core.ExcludeConnection(ctx, a, core.Own, "review", core.ByName("test")), core.ErrRefused)
		}
	}

	// Its person includes it in one rack, every tool direct.
	require.NoError(t, r.core.IncludeConnection(ctx, r.person.actor, core.Own, "review", core.ByName("mail"), core.ModeDirect))
	for _, a := range agents["review"] {
		require.Equal(t, []string{"mail__change", "mail__echo", "mail__fail", "mail__hang", "test__fail"}, r.offered(t, a))
		_, err := r.core.CallTool(ctx, a, "mail__echo", nil)
		require.NoError(t, err)
	}
	for _, a := range agents["default"] {
		require.Equal(t, []string{"test__echo"}, r.offered(t, a))
		_, err := r.core.CallTool(ctx, a, "mail__echo", nil)
		require.ErrorIs(t, err, core.ErrNoSuchTool)
	}
	view, err := r.core.RackConnection(ctx, r.person.actor, core.Own, "review", core.ByName("mail"), core.ToolFilter{Query: "Returns what"})
	require.NoError(t, err)
	require.Equal(t, "review", view.Rack.Name)
	require.Equal(t, core.ModeDirect, view.Connection.Start)
	require.Equal(t, 4, view.Connection.Direct)
	require.Len(t, view.Tools, 1)
	require.Equal(t, core.ModeDirect, view.Tools[0].Mode)
	require.Equal(t, core.ModeInherit, view.Tools[0].Own)
	shown, err := r.core.Connection(ctx, r.person.actor, core.Own, core.ByName("mail"), "", core.ToolFilter{})
	require.NoError(t, err)
	require.Len(t, shown.In, 1, "a connection says which racks include it")

	// What is not a starting mode is refused in words, and a rack or a
	// connection that is not there is not found.
	err = r.core.IncludeConnection(ctx, r.person.actor, core.Own, "review", core.ByName("mail"), core.ModeInherit)
	require.Equal(t, "Choose a starting mode for the connection.", core.UserText(err))
	require.ErrorIs(t, r.core.IncludeConnection(ctx, r.person.actor, core.Own, "absent", core.ByName("mail"), core.ModeOff), core.ErrNotFound)
	require.ErrorIs(t, r.core.IncludeConnection(ctx, r.person.actor, core.Own, "review", core.ByName("absent"), core.ModeOff), core.ErrNotFound)

	// Taken out, it is gone for the agents of that rack at the next request.
	require.NoError(t, r.core.ExcludeConnection(ctx, r.person.actor, core.Own, "review", core.ByName("mail")))
	for _, a := range agents["review"] {
		require.Equal(t, []string{"test__fail"}, r.offered(t, a))
		_, err := r.core.CallTool(ctx, a, "mail__echo", nil)
		require.ErrorIs(t, err, core.ErrNoSuchTool)
	}
	require.ErrorIs(t, r.core.ExcludeConnection(ctx, r.person.actor, core.Own, "review", core.ByName("mail")), core.ErrNotFound)
}
