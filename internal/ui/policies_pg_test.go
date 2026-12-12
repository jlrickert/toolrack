package ui_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
)

// Rule: those who run a shared namespace say on a page who is given each
// of its racks. A new namespace gives its default rack to all members,
// and the page says so. A rack is offered to what it is not given to yet,
// and to a plain member by name: those who run the namespace use every
// rack. A member with no rack is told so on their own pages.
func TestPoliciesAreRunOnAPage(t *testing.T) {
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
	_, err = env.Auth.AddGroup(ctx, team.NamespaceID, "reviewers")
	require.NoError(t, err)
	base := site(t, env)
	owner := newBrowser(t, base)
	owner.signIn("pat", authtest.Password)
	member := newBrowser(t, base)
	member.signIn("sam", authtest.Password)

	_, body := owner.get("/@team")
	require.Contains(t, body, `A new namespace gives <code>default</code> to all of them.`)
	_, body = owner.get("/@team/policies")
	require.Contains(t, body, `<a href="/@team/policies" aria-current="page">Policies</a>`)
	require.Contains(t, body, `<section class="unit" id="policy-default">`)
	require.Contains(t, body, `<th scope="row" data-label="Given to">All members</th>`)
	require.Contains(t, body, `<option value="group:reviewers">Group reviewers</option>`)
	require.Contains(t, body, `<option value="member:sam">Member sam</option>`)
	require.NotContains(t, body, `value="member:pat"`, "an owner uses every rack and is not offered one")
	require.NotContains(t, body, `<option value="everyone">`, "what it is given to already is not offered again")
	csrf := owner.csrf("/@team/policies")

	// Taken back from everybody: the member has no rack, and is told so.
	resp, _ := owner.post("/@team/policies/default/take", "csrf", csrf, "to", "everyone")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/@team/policies?notice=rack-taken", resp.header.Get("Location"))
	_, body = owner.get("/@team/policies")
	require.Contains(t, body, "No member is given this rack.")
	require.Contains(t, body, `<option value="everyone">All members</option>`)
	_, body = member.get("/@team")
	require.Contains(t, body, "You are given no rack of this namespace yet")
	require.NotContains(t, body, "Connect an agent")
	_, body = member.get("/@team/racks")
	require.Contains(t, body, "You are given no rack of this namespace yet.")
	require.NotContains(t, body, "<code>@team/default</code>")
	_, body = member.get("/account")
	require.NotContains(t, body, `@team/default`)

	// Given to the member by name, it is theirs again.
	resp, _ = owner.post("/@team/policies/default/give", "csrf", csrf, "to", "member:sam")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/@team/policies?notice=rack-given", resp.header.Get("Location"))
	_, body = owner.get("/@team/policies")
	require.Contains(t, body, `<th scope="row" data-label="Given to">Member <code>sam</code></th>`)
	require.Contains(t, body, `<input type="hidden" name="to" value="member:sam">`)
	_, body = member.get("/@team")
	require.Contains(t, body, "toolrack mcp --rack @team/default")
	_, body = member.get("/account")
	require.Contains(t, body, `<option value="@team/default">@team/default</option>`)

	// What cannot be given is refused in words, and a member has no page.
	resp, body = owner.post("/@team/policies/default/give", "csrf", csrf, "to", "member:nobody")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "Only a member of this namespace")
	resp, body = owner.post("/@team/policies/default/give", "csrf", csrf, "to", "")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "Give a rack to all members, to one group, or to one member.")
	resp, _ = owner.post("/@team/policies/nothing/give", "csrf", csrf, "to", "everyone")
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, _ = member.get("/@team/policies")
	require.Equal(t, http.StatusForbidden, resp.code)
	resp, _ = member.post("/@team/policies/default/give", "csrf", member.csrf("/@team/members"), "to", "everyone")
	require.Equal(t, http.StatusForbidden, resp.code)
}
