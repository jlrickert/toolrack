package rules_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/core"
)

func groupsOf(t *testing.T, w *team, a asker) map[string][]string {
	t.Helper()
	view, err := w.core.Groups(t.Context(), a.actor, "team")
	require.NoError(t, err)
	out := map[string][]string{}
	for _, g := range view.Groups {
		out[g.Name] = g.Members
	}
	return out
}

// Rule: a group is a named set of one shared namespace's members, made
// and filled by those who run the namespace. Only somebody in the
// namespace can be in one of its groups, and somebody who leaves the
// namespace is out of its groups with it. A group's name is one of a kind
// in its namespace and means nothing in another. A plain member is shown
// no group and changes none, and a person's own namespace has none.
func TestAGroupIsASetOfANamespacesMembers(t *testing.T) {
	w := newTeam(t)
	ctx := t.Context()
	w.env.User(t, "mel", false)
	sam := w.joins(t, "sam", core.RoleAdministrator)
	mel := w.joins(t, "mel", core.RoleMember)

	// An administrator makes and fills one.
	made, err := w.core.AddGroup(ctx, sam.actor, "team", " Reviewers ")
	require.NoError(t, err)
	require.Equal(t, "reviewers", made.Name, "a name is folded as a username is")
	require.Empty(t, made.Members)
	for name, want := range map[string]error{"reviewers": auth.ErrGroupTaken, "Not A Name": auth.ErrInvalidGroup, "": auth.ErrInvalidGroup} {
		_, err = w.core.AddGroup(ctx, sam.actor, "team", name)
		require.ErrorIs(t, err, want, name)
	}
	require.NoError(t, w.core.AddGroupMember(ctx, sam.actor, "team", "reviewers", "mel"))
	require.NoError(t, w.core.AddGroupMember(ctx, sam.actor, "team", "reviewers", "pat"))
	require.NoError(t, w.core.AddGroupMember(ctx, sam.actor, "team", "reviewers", "mel"), "somebody in it stays in it")
	require.Equal(t, map[string][]string{"reviewers": {"mel", "pat"}}, groupsOf(t, w, sam))

	// Only somebody in the namespace: not another person, and not a name
	// nobody has, which are answered alike.
	require.ErrorIs(t, w.core.AddGroupMember(ctx, sam.actor, "team", "reviewers", "ada"), auth.ErrNotMember)
	require.ErrorIs(t, w.core.AddGroupMember(ctx, sam.actor, "team", "reviewers", "nobody"), auth.ErrNotMember)
	require.ErrorIs(t, w.core.AddGroupMember(ctx, sam.actor, "team", "absent", "mel"), core.ErrNotFound)
	require.ErrorIs(t, w.core.RemoveGroupMember(ctx, sam.actor, "team", "reviewers", "sam"), core.ErrNotFound, "somebody who is not in it")
	require.ErrorIs(t, w.core.RemoveGroup(ctx, sam.actor, "team", "absent"), core.ErrNotFound)

	// A member is shown none and changes none; a person's own namespace
	// has none; and a token that cannot manage reads and changes none.
	_, err = w.core.Groups(ctx, mel.actor, "team")
	require.ErrorIs(t, err, core.ErrRefused)
	_, err = w.core.AddGroup(ctx, mel.actor, "team", "mine")
	require.ErrorIs(t, err, core.ErrRefused)
	require.ErrorIs(t, w.core.RemoveGroupMember(ctx, mel.actor, "team", "reviewers", "mel"), core.ErrRefused)
	_, err = w.core.Groups(ctx, sam.actor, core.Own)
	require.ErrorIs(t, err, core.ErrNotFound)
	_, err = w.core.AddGroup(ctx, sam.actor, core.Own, "mine")
	require.ErrorIs(t, err, core.ErrNotFound)
	samCLI, _ := w.env.CLISignIn(t, sam.actor.Person.ID, "laptop")
	plain, _, err := w.core.CreateToken(ctx, w.program(t, "", samCLI).actor, core.NewToken{Name: "agent"})
	require.NoError(t, err)
	_, err = w.core.AddGroup(ctx, w.program(t, "", plain).actor, "team", "agents")
	require.ErrorIs(t, err, core.ErrRefused)

	// The same name in another namespace is another group.
	crew, err := w.core.AddNamespace(ctx, w.ada.actor, core.NewNamespace{Name: "crew", Owner: "sam"})
	require.NoError(t, err)
	sam = w.as(t, "sam")
	_, err = w.core.AddGroup(ctx, sam.actor, crew.Name, "reviewers")
	require.NoError(t, err)
	require.ErrorIs(t, w.core.AddGroupMember(ctx, sam.actor, "crew", "reviewers", "mel"), auth.ErrNotMember, "a member of the other namespace is not one of this")
	require.NoError(t, w.core.AddGroupMember(ctx, sam.actor, "crew", "reviewers", "sam"))

	// Taken out of a group, a person stays in the namespace. Out of the
	// namespace, they are out of its groups, and of no other's.
	require.NoError(t, w.core.RemoveGroupMember(ctx, sam.actor, "team", "reviewers", "pat"))
	require.Equal(t, map[string][]string{"reviewers": {"mel"}}, groupsOf(t, w, sam))
	_, err = w.core.Open(ctx, w.pat.actor, "team")
	require.NoError(t, err)
	require.NoError(t, w.core.AddGroupMember(ctx, sam.actor, "team", "reviewers", "sam"))
	require.NoError(t, w.core.RemoveMember(ctx, w.pat.actor, "team", "mel"))
	require.NoError(t, w.core.LeaveNamespace(ctx, sam.actor, "team"))
	require.Equal(t, map[string][]string{"reviewers": {}}, groupsOf(t, w, w.pat))
	theirs, err := w.core.Groups(ctx, w.as(t, "sam").actor, "crew")
	require.NoError(t, err)
	require.Equal(t, []string{"sam"}, theirs.Groups[0].Members)
	// Invited again, they are in no group until put in one.
	w.joins(t, "mel", core.RoleMember)
	require.Equal(t, map[string][]string{"reviewers": {}}, groupsOf(t, w, w.pat))

	// Removed, a group is gone and its members are where they were.
	require.NoError(t, w.core.AddGroupMember(ctx, w.pat.actor, "team", "reviewers", "mel"))
	require.NoError(t, w.core.RemoveGroup(ctx, w.pat.actor, "team", "reviewers"))
	require.Empty(t, groupsOf(t, w, w.pat))
	members, err := w.core.Members(ctx, w.pat.actor, "team")
	require.NoError(t, err)
	require.Equal(t, []string{"pat owner", "mel member"}, usernames(members.Members))
}
