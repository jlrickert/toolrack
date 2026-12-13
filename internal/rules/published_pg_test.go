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

// offeredNames lists the full names of the tools an actor's agent is
// offered through a rack.
func offeredNames(t *testing.T, w *team, a core.Actor, rack string) []string {
	t.Helper()
	served, err := w.core.Serve(t.Context(), a, rack)
	require.NoError(t, err)
	tools, err := w.core.OfferedTools(t.Context(), served)
	require.NoError(t, err)
	var out []string
	for _, tool := range tools {
		if tool.Connection != "toolrack" {
			out = append(out, tool.FullName)
		}
	}
	return out
}

// Rule: a person publishes a connection of their own namespace, and only
// while an administrator of the server lets anybody publish. Anybody,
// signed in or not, then reads its name, its publisher, what it is for and
// its tools, and never where its server is or how it signs in. Any person
// adds it to a namespace they run, where it is a connection of theirs: its
// racks and modes are theirs, and a call through it goes to the
// publisher's server with the publisher's credential. Both namespaces
// record the call, and the publisher reads who made it.
func TestAPublishedConnectionIsCalledAsItsPublisher(t *testing.T) {
	w := newTeam(t)
	ctx := t.Context()
	nobody := core.Actor{}
	upstream := mcptest.New(t)
	upstream.RequireToken("the publisher's own secret")
	notes := gatewaytest.Connect(t, w.gw, w.pat.actor.Person.NamespaceID, "notes", upstream)
	gatewaytest.SetMode(t, w.gw, notes, gateway.ModeDirect, "echo")

	// Off until an administrator turns it on, which only they do.
	err := w.core.Publish(ctx, w.pat.actor, core.Own, core.ByName("notes"), "Pat's notes.")
	require.Contains(t, core.UserText(err), "Publishing is turned off")
	_, err = w.core.PublishedConnections(ctx, nobody, core.PublishedFilter{})
	require.ErrorIs(t, err, core.ErrNotFound)
	require.ErrorIs(t, w.core.SetPublishing(ctx, w.pat.actor, true), core.ErrRefused)
	require.NoError(t, w.core.SetPublishing(ctx, w.ada.actor, true))

	// Only from a person's own namespace, by somebody who manages it.
	require.ErrorIs(t, w.core.Publish(ctx, w.throughRack(t, w.pat).actor, core.Own, core.ByName("notes"), "x"), core.ErrRefused)
	err = w.core.Publish(ctx, w.pat.actor, "team", core.ByName("notes"), "x")
	require.Contains(t, core.UserText(err), "A shared namespace publishes nothing")
	require.ErrorIs(t, w.core.Publish(ctx, w.sam.actor, "pat", core.ByName("notes"), "x"), core.ErrNotFound)
	err = w.core.Publish(ctx, w.pat.actor, core.Own, core.ByName("notes"), "  ")
	require.Contains(t, core.UserText(err), "Say what the connection is for")
	require.NoError(t, w.core.Publish(ctx, w.pat.actor, core.Own, core.ByName("notes"), "Pat's notes,\n  to read and add to."))

	// Anybody reads it, and nothing of where it is.
	list, err := w.core.PublishedConnections(ctx, nobody, core.PublishedFilter{})
	require.NoError(t, err)
	require.Equal(t, 1, list.Total)
	require.Equal(t, "pat", list.Connections[0].Publisher)
	require.Equal(t, "notes", list.Connections[0].Name)
	require.Equal(t, "Pat's notes, to read and add to.", list.Connections[0].Description)
	one, err := w.core.PublishedConnection(ctx, nobody, "pat", "notes", core.ToolFilter{})
	require.NoError(t, err)
	require.NotEmpty(t, one.Tools)
	require.Empty(t, one.Into, "nobody adds it")
	for _, path := range []string{"/api/v1/public/connections", "/api/v1/public/connections/pat/notes", "/public", "/public/@pat/notes"} {
		got := w.send(ctx, t, asker{name: "nobody"}, "GET", path, "", nil)
		require.Equal(t, 200, got.code, path)
		require.Contains(t, got.body, "notes", path)
		require.NotContains(t, got.body, upstream.URL, path)
		require.NotContains(t, got.body, "secret", path)
	}
	// Another connection of the publisher's is not there to anybody else,
	// as it was not before.
	gatewaytest.Connect(t, w.gw, w.pat.actor.Person.NamespaceID, "private", mcptest.New(t))
	for _, who := range []core.Actor{nobody, w.sam.actor} {
		_, err = w.core.PublishedConnection(ctx, who, "pat", "private", core.ToolFilter{})
		require.ErrorIs(t, err, core.ErrNotFound, "a connection that is not published is not there")
		_, err = w.core.AddPublished(ctx, w.sam.actor, core.Own, "pat", "private", "")
		require.ErrorIs(t, err, core.ErrNotFound)
	}
	for _, path := range []string{"/public/@pat/private", "/api/v1/public/connections/pat/private"} {
		require.Equal(t, 404, w.send(ctx, t, asker{name: "nobody"}, "GET", path, "", nil).code, path)
	}
	require.NotContains(t, w.send(ctx, t, asker{name: "nobody"}, "GET", "/public", "", nil).body, "private")

	// Sam adds it to his own namespace and to none he does not run.
	one, err = w.core.PublishedConnection(ctx, w.sam.actor, "pat", "notes", core.ToolFilter{})
	require.NoError(t, err)
	require.Equal(t, []string{"sam"}, one.Into)
	page := w.send(ctx, t, w.sam, "GET", "/public/@pat/notes", "", nil)
	require.Equal(t, 200, page.code)
	require.Contains(t, page.body, `formaction="/@sam/connections"`)
	require.NotContains(t, page.body, `formaction="/@team/connections"`)
	page = w.send(ctx, t, w.pat, "GET", "/public/@pat/notes", "", nil)
	require.Contains(t, page.body, "You published this")
	require.NotContains(t, page.body, `formaction="/@pat/connections"`, "not to the namespace it is in")
	require.Contains(t, page.body, `formaction="/@team/connections"`, "to one its publisher runs")
	_, err = w.core.AddPublished(ctx, w.sam.actor, "team", "pat", "notes", "")
	require.ErrorIs(t, err, core.ErrNotFound, "sam is not in the team")
	_, err = w.core.AddPublished(ctx, w.pat.actor, core.Own, "pat", "notes", "again")
	require.Contains(t, core.UserText(err), "own already")
	page = w.send(ctx, t, w.sam, "POST", "/@sam/connections", "", form("published", "@pat/notes", "name", "pats-notes"))
	require.Equal(t, 303, page.code, page.body)
	require.Equal(t, "/@sam/connections/pats-notes?notice=published-added", page.location)
	view, err := w.core.Connection(ctx, w.sam.actor, core.Own, core.ByName("pats-notes"), "", core.ToolFilter{})
	require.NoError(t, err)
	require.Equal(t, core.KindShared, view.Connection.Kind)
	require.False(t, view.Publishable, "what is added is not published again")
	page = w.send(ctx, t, w.sam, "POST", "/@sam/connections", "", form("published", "@pat/notes", "name", "twice"))
	require.Equal(t, 422, page.code)
	require.Contains(t, page.body, "already added")
	page = w.send(ctx, t, w.sam, "GET", "/@sam/connections/pats-notes", "", nil)
	require.Contains(t, page.body, `href="/public/@pat/notes"`)
	require.NotContains(t, page.body, "/refresh", "the publisher lists its tools again")
	require.NotContains(t, page.body, `id="credential"`)

	// It is in no rack of sam's until he puts it in one.
	require.Empty(t, offeredNames(t, w, w.sam.actor, ""))
	require.NoError(t, w.core.IncludeConnection(ctx, w.sam.actor, core.Own, "", core.ByName("pats-notes"), core.ModeDirect))
	all := []string{"pats-notes__change", "pats-notes__echo", "pats-notes__fail", "pats-notes__hang"}
	require.Equal(t, all, offeredNames(t, w, w.sam.actor, ""), "every tool of it")

	// What is the publisher's stays theirs.
	_, err = w.core.RefreshConnection(ctx, w.sam.actor, core.Own, core.ByName("pats-notes"))
	require.Contains(t, core.UserText(err), "Only they refresh it")
	err = w.core.SetCredential(ctx, w.sam.actor, core.Own, core.ByName("pats-notes"), core.Credential{Kind: gateway.AuthBearer, Value: "mine"})
	require.Contains(t, core.UserText(err), "Only they refresh it")

	// A call goes to the publisher's server with the publisher's
	// credential.
	served, err := w.core.Serve(ctx, w.sam.actor, "")
	require.NoError(t, err)
	res, err := w.core.CallTool(ctx, served, "pats-notes__echo", json.RawMessage(`{"text":"hi"}`))
	require.NoError(t, err)
	require.False(t, res.IsError, gatewaytest.Text(t, res))
	require.Len(t, upstream.Calls(), 1)

	// Both record it. The publisher reads who.
	mine, err := w.core.Calls(ctx, w.sam.actor, core.Own, core.CallFilter{})
	require.NoError(t, err)
	require.Len(t, mine.Calls, 1)
	require.Equal(t, "pats-notes", mine.Calls[0].Connection)
	require.False(t, mine.Calls[0].Lent)
	theirs, err := w.core.Calls(ctx, w.pat.actor, core.Own, core.CallFilter{})
	require.NoError(t, err)
	require.Len(t, theirs.Calls, 1)
	require.Equal(t, "sam", theirs.Calls[0].Username)
	require.Equal(t, "notes", theirs.Calls[0].Connection)
	require.True(t, theirs.Calls[0].Lent)
	require.Empty(t, theirs.Calls[0].Rack, "the caller's rack is not the publisher's to read")

	// A changed tool waits for the publisher, whoever is shown it.
	upstream.SetTool("echo", "Says it back, now differently.")
	_, err = w.core.RefreshConnection(ctx, w.pat.actor, core.Own, core.ByName("notes"))
	require.NoError(t, err)
	require.NotContains(t, offeredNames(t, w, w.sam.actor, ""), "pats-notes__echo")
	held := gatewaytest.Tool(t, w.gw, notes, "echo")
	require.True(t, held.Changed())
	_, err = w.core.ChangeTools(ctx, w.sam.actor, core.Own, core.ByName("pats-notes"), core.ToolChanges{
		Accept: []core.Seen{{ToolID: held.ID, Hash: held.Hash}},
	})
	require.Error(t, err, "only the publisher accepts it")
	_, err = w.core.ChangeTools(ctx, w.pat.actor, core.Own, core.ByName("notes"), core.ToolChanges{
		Accept: []core.Seen{{ToolID: held.ID, Hash: held.Hash}},
	})
	require.NoError(t, err)
	require.Equal(t, all, offeredNames(t, w, w.sam.actor, ""))

	// Turned off, nothing is listed or served, and nothing is lost.
	require.NoError(t, w.core.SetPublishing(ctx, w.ada.actor, false))
	_, err = w.core.PublishedConnections(ctx, nobody, core.PublishedFilter{})
	require.ErrorIs(t, err, core.ErrNotFound)
	require.Equal(t, 404, w.send(ctx, t, asker{name: "nobody"}, "GET", "/public", "", nil).code)
	require.Empty(t, offeredNames(t, w, w.sam.actor, ""))
	require.NoError(t, w.core.SetPublishing(ctx, w.ada.actor, true))
	require.Equal(t, all, offeredNames(t, w, w.sam.actor, ""))

	// Stopping takes it from everybody who added it.
	removed, err := w.core.Unpublish(ctx, w.pat.actor, core.Own, core.ByName("notes"))
	require.NoError(t, err)
	require.Equal(t, 1, removed)
	ns, err := w.core.Namespace(ctx, w.sam.actor, core.Own)
	require.NoError(t, err)
	require.Empty(t, ns.Connections)
	require.Empty(t, offeredNames(t, w, w.sam.actor, ""))

	// So does removing it.
	require.NoError(t, w.core.Publish(ctx, w.pat.actor, core.Own, core.ByName("notes"), "Again."))
	_, err = w.core.AddPublished(ctx, w.sam.actor, core.Own, "pat", "notes", "")
	require.NoError(t, err)
	require.NoError(t, w.core.RemoveConnection(ctx, w.pat.actor, core.Own, core.ByName("notes")))
	ns, err = w.core.Namespace(ctx, w.sam.actor, core.Own)
	require.NoError(t, err)
	require.Empty(t, ns.Connections)
}
