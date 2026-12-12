package ui_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
)

// Rule: those who run a shared namespace make its groups on a page, put
// its members in them and take them out. A refused name comes back in the
// open form with why. Each group offers only the members who are not in
// it yet.
func TestGroupsAreRunOnAPage(t *testing.T) {
	env := authtest.New(t)
	ctx := t.Context()
	pat, sam := env.User(t, "pat", false), env.User(t, "sam", false)
	team, err := env.Auth.MakeNamespace(ctx, "team", pat.ID, false)
	require.NoError(t, err)
	require.NoError(t, env.Auth.Invite(ctx, team.NamespaceID, "sam", "member", pat.ID))
	waiting, err := env.Auth.InvitationsFor(ctx, sam.ID)
	require.NoError(t, err)
	_, err = env.Auth.AnswerInvitation(ctx, sam.ID, waiting[0].ID, true)
	require.NoError(t, err)
	base := site(t, env)
	owner := newBrowser(t, base)
	owner.signIn("pat", authtest.Password)
	member := newBrowser(t, base)
	member.signIn("sam", authtest.Password)

	_, body := owner.get("/@team/groups")
	require.Contains(t, body, `<a href="/@team/groups" aria-current="page">Groups</a>`)
	require.NotContains(t, body, `Groups <span class="planned">`)
	require.Contains(t, body, "No groups yet.")
	csrf := owner.csrf("/@team/groups")

	resp, body := owner.post("/@team/groups", "csrf", csrf, "name", "Not A Name")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, `id="new-group" aria-labelledby="new-group-title" aria-describedby="new-group-text" open`)
	require.Contains(t, body, "name is 1 to 63 lower-case letters")
	require.Contains(t, body, `value="Not A Name"`)
	resp, _ = owner.post("/@team/groups", "csrf", csrf, "name", "reviewers")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/@team/groups?notice=group-made", resp.header.Get("Location"))

	_, body = owner.get("/@team/groups?notice=group-made")
	require.Contains(t, body, "The group was made.")
	require.Contains(t, body, `<section class="unit" id="group-reviewers">`)
	require.Contains(t, body, "Nobody is in this group yet.")
	require.Contains(t, body, `<option value="pat">pat</option>`)
	require.Contains(t, body, `<option value="sam">sam</option>`)
	resp, _ = owner.post("/@team/groups/reviewers/members", "csrf", csrf, "username", "sam")
	require.Equal(t, http.StatusSeeOther, resp.code)
	_, body = owner.get("/@team/groups")
	require.Contains(t, body, `action="/@team/groups/reviewers/members/sam/remove"`)
	require.NotContains(t, body, `<option value="sam">sam</option>`, "somebody in it is not offered again")
	resp, body = owner.post("/@team/groups/reviewers/members", "csrf", csrf, "username", "nobody")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "Only a member of this namespace can be in one of its groups.")

	// A member has no Groups page.
	resp, _ = member.get("/@team/groups")
	require.Equal(t, http.StatusForbidden, resp.code)
	_, body = member.get("/@team")
	require.NotContains(t, body, `href="/@team/groups"`)

	resp, _ = owner.post("/@team/groups/reviewers/members/sam/remove", "csrf", csrf)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/@team/groups?notice=group-member-removed", resp.header.Get("Location"))
	resp, _ = owner.post("/@team/groups/reviewers/remove", "csrf", csrf)
	require.Equal(t, http.StatusSeeOther, resp.code)
	_, body = owner.get("/@team/groups")
	require.Contains(t, body, "No groups yet.")
	resp, _ = owner.post("/@team/groups/reviewers/remove", "csrf", csrf)
	require.Equal(t, http.StatusNotFound, resp.code)
}
