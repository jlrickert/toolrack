package rules_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// as signs a person in afresh: who is in which namespace, and as what,
// comes with a person when they are found.
func (w *world) as(t *testing.T, username string) asker {
	t.Helper()
	return w.browser(t, username+"'s browser", username)
}

// joins puts a person in the team by the only way in: the owner invites
// them and they accept. It returns them signed in afresh.
func (w *team) joins(t *testing.T, username, role string) asker {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, w.core.Invite(ctx, w.pat.actor, "team", username, role))
	them := w.as(t, username)
	waiting, err := w.core.Invitations(ctx, them.actor)
	require.NoError(t, err)
	require.Len(t, waiting, 1)
	ns, err := w.core.AnswerInvitation(ctx, them.actor, waiting[0].ID, true)
	require.NoError(t, err)
	require.Equal(t, role, ns.Role)
	return w.as(t, username)
}

func usernames(list []core.Member) []string {
	var out []string
	for _, m := range list {
		out = append(out, m.Username+" "+m.Role)
	}
	return out
}

// Rule: a person is in a shared namespace because they accepted an
// invitation to it, and for no other reason. Those who run a namespace
// invite a username, as a member or an administrator, and are answered the
// same whether or not anybody has it. An invitation waits for the person
// who had that username when it was sent, and for nobody who takes the
// name later. Only that person answers it, themselves and with no token,
// and until they accept they are shown nothing of the namespace.
func TestAPersonJoinsByAnInvitationTheyAccept(t *testing.T) {
	w := newTeam(t)
	ctx := t.Context()

	// The same answer for a person and for a name nobody has, through
	// each door.
	require.NoError(t, w.core.Invite(ctx, w.pat.actor, "team", "sam", core.RoleMember))
	require.NoError(t, w.core.Invite(ctx, w.pat.actor, "team", "ghost", core.RoleMember))
	real := w.send(ctx, t, w.pat, "POST", "/api/v1/namespaces/team/invitations", `{"username":"sam","role":"member"}`, nil)
	unreal := w.send(ctx, t, w.pat, "POST", "/api/v1/namespaces/team/invitations", `{"username":"ghost","role":"member"}`, nil)
	require.Less(t, real.code, 300, real.body)
	require.Equal(t, real, unreal, "REST")
	real = w.send(ctx, t, w.pat, "POST", "/@team/members/invite", "", form("username", "sam", "role", "member"))
	unreal = w.send(ctx, t, w.pat, "POST", "/@team/members/invite", "", form("username", "ghost", "role", "member"))
	require.Equal(t, 303, real.code)
	require.Equal(t, real, unreal, "the pages")
	view, err := w.core.Members(ctx, w.pat.actor, "team")
	require.NoError(t, err)
	require.Equal(t, []string{"pat owner"}, usernames(view.Members), "an invitation makes nobody a member")
	require.Len(t, view.Invitations, 2, "inviting a name again keeps one invitation, and both wait alike")

	// What cannot be an invitation.
	for name, c := range map[string]struct {
		username, role string
		want           error
	}{
		"somebody in it":     {"pat", core.RoleMember, auth.ErrAlreadyMember},
		"as an owner":        {"sam", core.RoleOwner, auth.ErrInvitationRole},
		"as nothing":         {"sam", "", auth.ErrInvitationRole},
		"what is not a name": {"Not A Name", core.RoleMember, auth.ErrInvalidInvitee},
	} {
		require.ErrorIs(t, w.core.Invite(ctx, w.pat.actor, "team", c.username, c.role), c.want, name)
	}

	// It waits for sam, who is shown nothing of the namespace yet.
	sam := w.as(t, "sam")
	require.Equal(t, 1, sam.actor.Person.Invited)
	_, err = w.core.Open(ctx, sam.actor, "team")
	require.ErrorIs(t, err, core.ErrNotFound)
	list, err := w.core.Namespaces(ctx, sam.actor)
	require.NoError(t, err)
	require.Empty(t, list.Shared)
	require.Len(t, list.Invitations, 1)
	invitation := list.Invitations[0]
	require.Equal(t, "team", invitation.Namespace)
	require.Equal(t, "pat", invitation.InvitedBy)
	require.Equal(t, core.RoleMember, invitation.Role)

	// Nobody else answers it: not another person, not the administrator
	// of the server, and not a token of sam's, whatever it may do.
	_, err = w.core.AnswerInvitation(ctx, w.ada.actor, invitation.ID, true)
	require.ErrorIs(t, err, core.ErrNotFound)
	_, err = w.core.AnswerInvitation(ctx, w.pat.actor, invitation.ID, true)
	require.ErrorIs(t, err, core.ErrNotFound)
	samCLI, _ := w.env.CLISignIn(t, sam.actor.Person.ID, "laptop")
	managing, _, err := w.core.CreateToken(ctx, w.program(t, "", samCLI).actor, core.NewToken{Name: "manager", Manage: true})
	require.NoError(t, err)
	_, err = w.core.AnswerInvitation(ctx, w.program(t, "", managing).actor, invitation.ID, true)
	require.ErrorIs(t, err, core.ErrRefused)
	_, err = w.core.Invitations(ctx, w.program(t, "", managing).actor)
	require.ErrorIs(t, err, core.ErrRefused)

	// Declined, it is gone and nothing changed.
	declined, err := w.core.AnswerInvitation(ctx, sam.actor, invitation.ID, false)
	require.NoError(t, err)
	require.Equal(t, core.Namespace{ID: declined.ID, Name: "team"}, declined)
	_, err = w.core.AnswerInvitation(ctx, sam.actor, invitation.ID, true)
	require.ErrorIs(t, err, core.ErrNotFound)
	_, err = w.core.Open(ctx, w.as(t, "sam").actor, "team")
	require.ErrorIs(t, err, core.ErrNotFound)

	// Invited again, as an administrator, and accepted.
	sam = w.joins(t, "sam", core.RoleAdministrator)
	opened, err := w.core.Open(ctx, sam.actor, "team")
	require.NoError(t, err)
	require.Equal(t, core.RoleAdministrator, opened.Role)
	require.Zero(t, sam.actor.Person.Invited)
	view, err = w.core.Members(ctx, sam.actor, "team")
	require.NoError(t, err)
	require.Equal(t, []string{"pat owner", "sam administrator"}, usernames(view.Members))
	require.Len(t, view.Invitations, 1, "the one to a name nobody has still waits")

	// Somebody who takes that name later is not who was invited.
	w.env.User(t, "ghost", false)
	ghost := w.as(t, "ghost")
	require.Zero(t, ghost.actor.Person.Invited)
	theirs, err := w.core.Invitations(ctx, ghost.actor)
	require.NoError(t, err)
	require.Empty(t, theirs)
	_, err = w.core.AnswerInvitation(ctx, ghost.actor, view.Invitations[0].ID, true)
	require.ErrorIs(t, err, core.ErrNotFound)

	// Withdrawn, an invitation cannot be accepted.
	w.env.User(t, "mel", false)
	require.NoError(t, w.core.Invite(ctx, sam.actor, "team", "mel", core.RoleMember))
	mel := w.as(t, "mel")
	waiting, err := w.core.Invitations(ctx, mel.actor)
	require.NoError(t, err)
	require.Len(t, waiting, 1)
	require.ErrorIs(t, w.core.WithdrawInvitation(ctx, sam.actor, core.Own, waiting[0].ID), core.ErrNotFound, "a person's own namespace has no invitations")
	require.NoError(t, w.core.WithdrawInvitation(ctx, sam.actor, "team", waiting[0].ID))
	_, err = w.core.AnswerInvitation(ctx, mel.actor, waiting[0].ID, true)
	require.ErrorIs(t, err, core.ErrNotFound)
}

// Rule: a member of a shared namespace uses it and runs none of it. They
// open it, see the names of its racks and who is in it, make an access
// token for one of its racks and are served it. Everything else there is
// refused them through every door: what it holds, its drafts, its record
// of calls, its racks' contents, and its members.
func TestAMemberUsesANamespaceAndRunsNoneOfIt(t *testing.T) {
	w := newTeam(t)
	ctx := t.Context()
	w.env.User(t, "mel", false)
	mel := w.joins(t, "mel", core.RoleMember)
	opened, err := w.core.Open(ctx, w.pat.actor, "team")
	require.NoError(t, err)
	c := gatewaytest.Connect(t, w.gw, opened.ID, "test", mcptest.New(t))
	gatewaytest.SetMode(t, w.gw, c, gateway.ModeDirect, "echo")

	uses := []string{"Open", "Racks", "Members"}
	asked := 0
	for _, wf := range workflows {
		rest, page := wf.rest.in(ownInREST, "/api/v1/namespaces/team"), wf.page.in(ownInPage, "/@team")
		if rest == nil && page == nil && wf.method != "Open" || wf.once {
			continue
		}
		asked++
		want := refused
		if slices.Contains(uses, wf.method) {
			want = yes
		}
		what := "a member asks to " + wf.name
		require.Equal(t, want, coreAnswer(wf.core(ctx, w.core, mel.actor, "team")), "the core: %s", what)
		if rest != nil {
			got := w.send(ctx, t, mel, rest.method, rest.path, rest.json, nil)
			require.Equal(t, want, httpAnswer(t, got), "REST: %s: %d %s", what, got.code, got.body)
		}
		if page != nil {
			got := w.send(ctx, t, mel, page.method, page.path, "", page.form)
			require.Equal(t, want, httpAnswer(t, got), "the pages: %s: %d", what, got.code)
		}
	}
	require.Greater(t, asked, 30, "the table's workflows that are in a namespace were asked")
	require.ErrorIs(t, w.core.RemoveNamespace(ctx, mel.actor, "team"), core.ErrRefused)
	for path, want := range map[string]int{"/@team": 200, "/@team/members": 200, "/@team/racks": 200, "/@team/groups": 403, "/@team/policies": 403} {
		require.Equal(t, want, w.send(ctx, t, mel, "GET", path, "", nil).code, path)
	}

	// What they are shown is less than those who run it are.
	members, err := w.core.Members(ctx, mel.actor, "team")
	require.NoError(t, err)
	require.Equal(t, []string{"pat owner", "mel member"}, usernames(members.Members))
	require.NoError(t, w.core.Invite(ctx, w.pat.actor, "team", "sam", core.RoleMember))
	members, err = w.core.Members(ctx, mel.actor, "team")
	require.NoError(t, err)
	require.Empty(t, members.Invitations, "who is invited is for those who run it")
	_, _, err = w.core.CreateToken(ctx, w.pat.actor, core.NewToken{Name: "owner's agent", Rack: "@team/default"})
	require.NoError(t, err)
	racks, err := w.core.Racks(ctx, mel.actor, "team")
	require.NoError(t, err)
	require.Len(t, racks.Racks, 1)
	require.Zero(t, racks.Racks[0].Tokens, "how many tokens others made is not theirs to see")

	// They use it: a token for its rack, served that rack, a call made.
	secret, made, err := w.core.CreateToken(ctx, mel.actor, core.NewToken{Name: "agent", Rack: "@team/default"})
	require.NoError(t, err)
	require.Equal(t, "team", made.RackNamespace)
	served, err := w.core.Serve(ctx, w.program(t, "a member's agent", secret).actor, "")
	require.NoError(t, err)
	res, err := w.core.CallTool(ctx, served, "test__echo", json.RawMessage(`{"text":"hi"}`))
	require.NoError(t, err)
	require.False(t, res.IsError, gatewaytest.Text(t, res))
	// A token that may manage runs nothing there either: it is the
	// member's, and does no more than they do.
	melCLI, _ := w.env.CLISignIn(t, mel.actor.Person.ID, "laptop")
	managing, _, err := w.core.CreateToken(ctx, w.program(t, "", melCLI).actor, core.NewToken{Name: "manager", Manage: true})
	require.NoError(t, err)
	_, err = w.core.AddRack(ctx, w.program(t, "", managing).actor, "team", "more")
	require.ErrorIs(t, err, core.ErrRefused)
}

// Rule: those who run a shared namespace change a member's role and remove
// a member, and only an owner makes, unmakes or removes an owner. A
// namespace keeps at least one owner, who can neither leave nor step down
// while they are the only one. Anybody else leaves when they choose,
// themselves and with no token. Leaving or being removed ends the access
// tokens that person made for the namespace's racks, and no others.
func TestWhoChangesAndRemovesMembers(t *testing.T) {
	w := newTeam(t)
	ctx := t.Context()
	w.env.User(t, "mel", false)
	sam := w.joins(t, "sam", core.RoleAdministrator)
	mel := w.joins(t, "mel", core.RoleMember)

	// An administrator changes those who are not owners.
	require.NoError(t, w.core.SetMemberRole(ctx, sam.actor, "team", "mel", core.RoleAdministrator))
	require.NoError(t, w.core.SetMemberRole(ctx, sam.actor, "team", "mel", core.RoleMember))
	require.ErrorIs(t, w.core.SetMemberRole(ctx, sam.actor, "team", "mel", core.RoleOwner), auth.ErrOwnersOnly)
	require.ErrorIs(t, w.core.SetMemberRole(ctx, sam.actor, "team", "sam", core.RoleOwner), auth.ErrOwnersOnly)
	require.ErrorIs(t, w.core.SetMemberRole(ctx, sam.actor, "team", "pat", core.RoleMember), auth.ErrOwnersOnly)
	require.ErrorIs(t, w.core.RemoveMember(ctx, sam.actor, "team", "pat"), auth.ErrOwnersOnly)
	require.ErrorIs(t, w.core.SetMemberRole(ctx, sam.actor, "team", "mel", "captain"), auth.ErrMemberRole)
	require.ErrorIs(t, w.core.SetMemberRole(ctx, sam.actor, "team", "nobody", core.RoleMember), core.ErrNotFound)
	require.ErrorIs(t, w.core.RemoveMember(ctx, sam.actor, "team", "ada"), core.ErrNotFound, "somebody who is not in it is not said to be an account")
	require.ErrorIs(t, w.core.RemoveMember(ctx, sam.actor, "team", "nobody"), core.ErrNotFound)
	require.NotEmpty(t, core.UserText(w.core.RemoveMember(ctx, sam.actor, "team", "sam")), "taking yourself out is leaving")
	// A member changes nobody.
	require.ErrorIs(t, w.core.SetMemberRole(ctx, mel.actor, "team", "mel", core.RoleAdministrator), core.ErrRefused)
	require.ErrorIs(t, w.core.RemoveMember(ctx, mel.actor, "team", "sam"), core.ErrRefused)
	require.ErrorIs(t, w.core.Invite(ctx, mel.actor, "team", "ada", core.RoleMember), core.ErrRefused)

	// The last owner stays an owner, and stays.
	require.ErrorIs(t, w.core.SetMemberRole(ctx, w.pat.actor, "team", "pat", core.RoleMember), auth.ErrLastOwner)
	require.ErrorIs(t, w.core.LeaveNamespace(ctx, w.pat.actor, "team"), auth.ErrLastOwner)
	require.NotEmpty(t, core.UserText(w.core.LeaveNamespace(ctx, w.pat.actor, "team")), "and is told why")
	require.ErrorIs(t, w.core.LeaveNamespace(ctx, w.pat.actor, core.Own), core.ErrNotFound, "nobody leaves their own namespace")

	// Tokens: one of mel's for the team's rack, one for their own.
	teams, _, err := w.core.CreateToken(ctx, mel.actor, core.NewToken{Name: "team agent", Rack: "@team/default"})
	require.NoError(t, err)
	own, _, err := w.core.CreateToken(ctx, mel.actor, core.NewToken{Name: "own agent"})
	require.NoError(t, err)
	sams, _, err := w.core.CreateToken(ctx, sam.actor, core.NewToken{Name: "team agent", Rack: "@team/default"})
	require.NoError(t, err)
	// No token leaves for its person, whatever it may do.
	melCLI, _ := w.env.CLISignIn(t, mel.actor.Person.ID, "laptop")
	managing, _, err := w.core.CreateToken(ctx, w.program(t, "", melCLI).actor, core.NewToken{Name: "manager", Manage: true})
	require.NoError(t, err)
	require.ErrorIs(t, w.core.LeaveNamespace(ctx, w.program(t, "", managing).actor, "team"), core.ErrRefused)

	// Removed, mel is out at once and their token for its rack is ended.
	require.NoError(t, w.core.RemoveMember(ctx, sam.actor, "team", "mel"))
	_, err = w.core.Authenticate(ctx, teams)
	require.ErrorIs(t, err, core.ErrInvalidCredential)
	_, err = w.core.Authenticate(ctx, own)
	require.NoError(t, err, "a token for their own rack is theirs still")
	_, err = w.core.Authenticate(ctx, sams)
	require.NoError(t, err, "and nobody else's token is touched")
	// The browser they were signed in with is told the same on its next
	// request: it is not there.
	require.Equal(t, 404, w.send(ctx, t, mel, "GET", "/@team", "", nil).code)
	require.Equal(t, 404, w.send(ctx, t, mel, "GET", "/api/v1/namespaces/team/racks", "", nil).code)
	_, err = w.core.Open(ctx, w.as(t, "mel").actor, "team")
	require.ErrorIs(t, err, core.ErrNotFound)

	// An owner makes another, and then may step down or leave.
	require.NoError(t, w.core.SetMemberRole(ctx, w.pat.actor, "team", "sam", core.RoleOwner))
	sam = w.as(t, "sam")
	require.NoError(t, w.core.SetMemberRole(ctx, sam.actor, "team", "pat", core.RoleAdministrator))
	require.ErrorIs(t, w.core.LeaveNamespace(ctx, sam.actor, "team"), auth.ErrLastOwner)
	pat := w.as(t, "pat")
	require.NoError(t, w.core.LeaveNamespace(ctx, pat.actor, "team"))
	view, err := w.core.Members(ctx, sam.actor, "team")
	require.NoError(t, err)
	require.Equal(t, []string{"sam owner"}, usernames(view.Members))
	_, err = w.core.Authenticate(ctx, sams)
	require.NoError(t, err)
	_, err = w.core.Open(ctx, w.as(t, "pat").actor, "team")
	require.ErrorIs(t, err, core.ErrNotFound)
}
