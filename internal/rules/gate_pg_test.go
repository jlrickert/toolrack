package rules_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// Rule: a server may be given a gate, which is asked before a shared
// namespace is made and before somebody is invited to one. It is asked
// only about what the actor may do anyway, and is told how many the
// namespace holds, never who. Its no is shown in its own words and nothing
// is made. A gate that fails lets nothing through.
func TestAGateIsAskedBeforeASharedNamespaceGrows(t *testing.T) {
	const full = "This namespace has as many members as it may. Take somebody out first."
	const closed = "No namespace is made with that name here."
	var made []core.GateNamespace
	var invited []core.GateInvitation
	w := newGatedWorld(t, gateway.Options{}, core.Gate{
		Namespace: func(_ context.Context, n core.GateNamespace) error {
			made = append(made, n)
			switch n.Name {
			case "closed":
				return core.Refuse(closed)
			case "broken":
				return errors.New("the gate's own store is down")
			}
			return nil
		},
		Invitation: func(_ context.Context, n core.GateInvitation) error {
			invited = append(invited, n)
			if n.Members+n.Invitations >= 2 {
				return core.Refuse(full)
			}
			return nil
		},
	})
	ctx := t.Context()
	team := newTeamIn(t, w)
	pat, err := w.env.Auth.UserByUsername(ctx, "pat")
	require.NoError(t, err)
	require.Equal(t, []core.GateNamespace{{Name: "team", OwnerID: pat.ID, MakerID: team.ada.actor.Person.ID}}, made,
		"it is told who will own the namespace and who asks")

	// A no, through each door, in the gate's words. Nothing is made.
	_, err = w.core.AddNamespace(ctx, team.ada.actor, core.NewNamespace{Name: "closed"})
	require.Equal(t, closed, core.UserText(err))
	got := w.send(ctx, t, team.ada, "POST", "/api/v1/namespaces", `{"name":"closed"}`, nil)
	require.Equal(t, 422, got.code, got.body)
	require.Contains(t, got.body, closed)
	got = w.send(ctx, t, team.ada, "POST", "/namespaces", "", form("name", "closed"))
	require.Equal(t, 422, got.code)
	require.Contains(t, got.body, closed)

	// A gate that fails is no answer: the request fails, and says nothing
	// of why.
	_, err = w.core.AddNamespace(ctx, team.ada.actor, core.NewNamespace{Name: "broken"})
	require.Error(t, err)
	require.Empty(t, core.UserText(err))
	got = w.send(ctx, t, team.ada, "POST", "/api/v1/namespaces", `{"name":"broken"}`, nil)
	require.Equal(t, 500, got.code)
	require.NotContains(t, got.body, "store is down")
	sharing, err := w.core.Sharing(ctx, team.ada.actor)
	require.NoError(t, err)
	require.Equal(t, 1, sharing.Namespaces, "only the team was made")

	// An invitation: the gate is told how many the namespace holds and how
	// many are invited, and whose invitation it is. One that waits holds a
	// place.
	w.env.User(t, "mel", false)
	require.NoError(t, w.core.Invite(ctx, team.pat.actor, "team", "sam", core.RoleMember))
	opened, err := w.core.Open(ctx, team.pat.actor, "team")
	require.NoError(t, err)
	require.Equal(t, []core.GateInvitation{{NamespaceID: opened.ID, Name: "team", Members: 1, InviterID: pat.ID}}, invited)
	err = w.core.Invite(ctx, team.pat.actor, "team", "mel", core.RoleMember)
	require.Equal(t, full, core.UserText(err))
	require.Equal(t, 1, invited[1].Invitations)
	got = w.send(ctx, t, team.pat, "POST", "/@team/members/invite", "", form("username", "mel", "role", "member"))
	require.Equal(t, 422, got.code)
	require.Contains(t, got.body, "Take somebody out first.")
	got = w.send(ctx, t, team.pat, "POST", "/api/v1/namespaces/team/invitations", `{"username":"mel","role":"member"}`, nil)
	require.Equal(t, 422, got.code, got.body)
	view, err := w.core.Members(ctx, team.pat.actor, "team")
	require.NoError(t, err)
	require.Len(t, view.Invitations, 1, "nobody was invited past the gate")

	// Somebody who may not invite is refused before the gate is asked, as
	// is something that came through a rack.
	asked, askedToMake := len(invited), len(made)
	require.ErrorIs(t, w.core.Invite(ctx, team.sam.actor, "team", "mel", core.RoleMember), core.ErrNotFound)
	require.ErrorIs(t, w.core.Invite(ctx, w.throughRack(t, team.pat).actor, "team", "mel", core.RoleMember), core.ErrRefused)
	require.Len(t, invited, asked)
	_, err = w.core.AddNamespace(ctx, w.throughRack(t, team.ada).actor, core.NewNamespace{Name: "agents"})
	require.ErrorIs(t, err, core.ErrRefused)
	require.Len(t, made, askedToMake)
}

// Rule: a shared namespace that is frozen is read as before, and that is
// all. Nothing in it is changed, no credential is made for it, nobody
// joins it, and no agent is served from it, whoever asks. Its members may
// leave it and an owner may remove it. A person's own namespace is never
// frozen, and thawing ends it at once.
func TestAFrozenNamespaceIsReadAndNotChanged(t *testing.T) {
	w := newTeam(t)
	ctx := t.Context()
	w.env.User(t, "mel", false)
	w.env.User(t, "kim", false)
	w.joins(t, "sam", core.RoleAdministrator)
	mel := w.joins(t, "mel", core.RoleMember)
	require.NoError(t, w.core.Invite(ctx, w.pat.actor, "team", "kim", core.RoleMember))
	opened, err := w.core.Open(ctx, w.pat.actor, "team")
	require.NoError(t, err)
	require.False(t, opened.Frozen)
	c := gatewaytest.Connect(t, w.gw, opened.ID, "test", mcptest.New(t))
	gatewaytest.SetMode(t, w.gw, c, gateway.ModeDirect, "echo")
	secret, _, err := w.core.CreateToken(ctx, mel.actor, core.NewToken{Name: "an agent", Rack: "@team/default"})
	require.NoError(t, err)
	_, err = w.core.Serve(ctx, w.program(t, "a member's token", secret).actor, "")
	require.NoError(t, err)

	require.NoError(t, w.env.Auth.SetFrozen(ctx, opened.ID, true))
	require.ErrorIs(t, w.env.Auth.SetFrozen(ctx, w.pat.actor.Person.NamespaceID, true), auth.ErrNotFound,
		"a person's own namespace is never frozen")

	// Whether a namespace is frozen comes with the person, so it holds
	// from their next request.
	pat, sam := w.as(t, "pat"), w.as(t, "sam")
	mel = w.as(t, "mel")
	token := w.program(t, "a member's token", secret)

	// It is read as before.
	opened, err = w.core.Open(ctx, pat.actor, "team")
	require.NoError(t, err)
	require.True(t, opened.Frozen)
	_, err = w.core.Namespace(ctx, pat.actor, "team")
	require.NoError(t, err)
	members, err := w.core.Members(ctx, mel.actor, "team")
	require.NoError(t, err)
	require.Len(t, members.Members, 3)
	_, err = w.core.Racks(ctx, mel.actor, "team")
	require.NoError(t, err)
	_, err = w.core.Policies(ctx, sam.actor, "team")
	require.NoError(t, err)
	got := w.send(ctx, t, pat, "GET", "/@team", "", nil)
	require.Equal(t, 200, got.code)
	require.Contains(t, got.body, "This namespace is frozen.")
	got = w.send(ctx, t, pat, "GET", "/api/v1/namespaces", "", nil)
	require.Contains(t, got.body, `"frozen":true`)

	// Nothing in it is changed, by an owner or an administrator of it.
	for name, change := range map[string]func(core.Actor) error{
		"add a rack": func(a core.Actor) error { _, err := w.core.AddRack(ctx, a, "team", "review"); return err },
		"invite":     func(a core.Actor) error { return w.core.Invite(ctx, a, "team", "ghost", core.RoleMember) },
		"add a group": func(a core.Actor) error {
			_, err := w.core.AddGroup(ctx, a, "team", "reviewers")
			return err
		},
		"give a rack": func(a core.Actor) error {
			return w.core.GiveRack(ctx, a, "team", "default", core.Grantee{Member: "mel"})
		},
		"change a role": func(a core.Actor) error {
			return w.core.SetMemberRole(ctx, a, "team", "mel", core.RoleAdministrator)
		},
		"remove a member": func(a core.Actor) error { return w.core.RemoveMember(ctx, a, "team", "mel") },
		"remove the connection": func(a core.Actor) error {
			return w.core.RemoveConnection(ctx, a, "team", core.ConnectionRef{Name: "test"})
		},
		"make a token": func(a core.Actor) error {
			_, _, err := w.core.CreateToken(ctx, a, core.NewToken{Name: "another", Rack: "@team/default"})
			return err
		},
	} {
		require.ErrorIs(t, change(pat.actor), core.ErrFrozen, "the owner: %s", name)
		require.ErrorIs(t, change(sam.actor), core.ErrFrozen, "an administrator: %s", name)
	}
	_, _, err = w.core.CreateToken(ctx, mel.actor, core.NewToken{Name: "another", Rack: "@team/default"})
	require.ErrorIs(t, err, core.ErrFrozen, "a member makes no token for it either")
	got = w.send(ctx, t, pat, "POST", "/@team/members/invite", "", form("username", "ghost", "role", "member"))
	require.Equal(t, 422, got.code)
	require.Contains(t, got.body, core.ErrFrozen.Error())
	got = w.send(ctx, t, pat, "POST", "/api/v1/namespaces/team/invitations", `{"username":"ghost","role":"member"}`, nil)
	require.Equal(t, 422, got.code, got.body)

	// No agent is served from it: not its owner's, and not a token made
	// while it was not frozen.
	_, err = w.core.Serve(ctx, pat.actor, "@team/default")
	require.ErrorIs(t, err, core.ErrFrozen)
	_, err = w.core.Serve(ctx, token.actor, "")
	require.ErrorIs(t, err, core.ErrFrozen)
	got = w.send(ctx, t, token, "POST", api.MCPPath, `{}`, nil)
	require.Equal(t, 403, got.code, got.body)
	require.Contains(t, got.body, "frozen")

	// Nobody joins it. The invitation waits for when it is thawed.
	kim := w.as(t, "kim")
	waiting, err := w.core.Invitations(ctx, kim.actor)
	require.NoError(t, err)
	require.Len(t, waiting, 1)
	_, err = w.core.AnswerInvitation(ctx, kim.actor, waiting[0].ID, true)
	require.ErrorIs(t, err, core.ErrNamespaceFrozen)
	waiting, err = w.core.Invitations(ctx, kim.actor)
	require.NoError(t, err)
	require.Len(t, waiting, 1, "the invitation is kept")

	// A person's own namespace is as it was.
	_, err = w.core.AddRack(ctx, pat.actor, core.Own, "mine")
	require.NoError(t, err)
	_, err = w.core.Serve(ctx, pat.actor, "")
	require.NoError(t, err)

	// Thawed, it is as it was, and who waited joins.
	require.NoError(t, w.env.Auth.SetFrozen(ctx, opened.ID, false))
	_, err = w.core.Serve(ctx, w.program(t, "a member's token", secret).actor, "")
	require.NoError(t, err)
	_, err = w.core.AddRack(ctx, w.as(t, "sam").actor, "team", "review")
	require.NoError(t, err)
	_, err = w.core.AnswerInvitation(ctx, kim.actor, waiting[0].ID, true)
	require.NoError(t, err)

	// Frozen again: a member leaves, and the owner removes it.
	require.NoError(t, w.env.Auth.SetFrozen(ctx, opened.ID, true))
	require.NoError(t, w.core.LeaveNamespace(ctx, w.as(t, "mel").actor, "team"))
	require.ErrorIs(t, w.core.RemoveNamespace(ctx, w.as(t, "sam").actor, "team"), core.ErrRefused, "only an owner removes it")
	require.NoError(t, w.core.RemoveNamespace(ctx, w.as(t, "pat").actor, "team"))
	_, err = w.core.Open(ctx, w.as(t, "pat").actor, "team")
	require.ErrorIs(t, err, core.ErrNotFound)
}
