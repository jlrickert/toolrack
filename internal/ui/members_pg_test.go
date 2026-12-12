package ui_test

import (
	"net/http"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
)

// Rule: the members of a shared namespace are run on a page. Its owner
// invites a username there, and the person invited finds the invitation
// on their list of namespaces, with a count beside the way to it, and
// accepts or declines. A member is shown who is in the namespace and its
// racks' names, with nothing to change and no page of what it holds.
// Anybody may leave from the page, except the last owner.
func TestMembersAreRunOnPages(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	env.User(t, "sam", false)
	_, err := env.Auth.MakeNamespace(t.Context(), "team", pat.ID, false)
	require.NoError(t, err)
	base := site(t, env)
	owner := newBrowser(t, base)
	owner.signIn("pat", authtest.Password)
	sam := newBrowser(t, base)
	sam.signIn("sam", authtest.Password)

	// The owner's page: themselves, and the way to invite.
	_, body := owner.get("/@team/members")
	require.Contains(t, body, `<a href="/@team/members" aria-current="page">Members</a>`)
	require.Contains(t, body, `<code>pat</code> (you)`)
	require.Contains(t, body, `commandfor="invite"`)
	require.Contains(t, body, "No invitation is waiting.")
	require.NotContains(t, body, `/members/pat/remove`, "nobody removes themselves: they leave")
	csrf := owner.csrf("/@team/members")

	// A refused invitation comes back open, with what was typed and why.
	resp, body := owner.post("/@team/members/invite", "csrf", csrf, "username", "Not A Name", "role", "administrator")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, `id="invite" aria-labelledby="invite-title" aria-describedby="invite-text" open`)
	require.Contains(t, body, "That is not a username")
	require.Contains(t, body, `value="Not A Name"`)
	require.Contains(t, body, `<option value="administrator" selected>`)
	resp, _ = owner.post("/@team/members/invite", "csrf", csrf, "username", "sam", "role", "member")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/@team/members?notice=invited", resp.header.Get("Location"))
	_, body = owner.get("/@team/members?notice=invited")
	require.Contains(t, body, "The invitation was sent.")
	require.Contains(t, body, `<th scope="row" data-label="Username"><code>sam</code></th>`)

	// The person invited: a count in the top bar, and the answer on their
	// list. The namespace is not theirs to see yet.
	resp, _ = sam.get("/@team")
	require.Equal(t, http.StatusNotFound, resp.code)
	_, body = sam.get("/@sam")
	require.Contains(t, body, `<span class="count">1</span>`)
	_, body = sam.get("/namespaces")
	require.Contains(t, body, "<h2>Invitations</h2>")
	require.Contains(t, body, `<th scope="row" data-label="Namespace"><code>@team</code></th>`)
	action := regexp.MustCompile(`action="(/namespaces/invitations/\d+)"`).FindStringSubmatch(body)
	require.Len(t, action, 2)
	resp, _ = sam.post(action[1], "csrf", sam.csrf("/namespaces"), "answer", "accept")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/@team?notice=invitation-accepted", resp.header.Get("Location"))

	// A member's pages: the overview, the racks and the members, with
	// nothing to change; what the namespace holds is refused.
	_, body = sam.get("/@team?notice=invitation-accepted")
	require.Contains(t, body, "You are in the namespace now.")
	require.Contains(t, body, `<dt>Your role</dt><dd>member</dd>`)
	require.Contains(t, body, "As a member you use this namespace")
	require.NotContains(t, body, "New connection")
	require.NotContains(t, body, `href="/@team/connections"`)
	require.NotContains(t, body, `<span class="count">`, "no invitation waits any more")
	_, body = sam.get("/@team/racks")
	require.Contains(t, body, "<code>default</code>")
	require.NotContains(t, body, `commandfor="new-rack"`)
	require.NotContains(t, body, `href="/@team/racks/default"`)
	require.NotContains(t, body, "Access tokens")
	_, body = sam.get("/@team/members")
	require.Contains(t, body, `<code>sam</code> (you)`)
	require.NotContains(t, body, `commandfor="invite"`)
	require.NotContains(t, body, "<h2>Invitations</h2>")
	require.NotContains(t, body, "/role")
	require.Contains(t, body, `action="/@team/leave"`)
	for _, path := range []string{"/@team/connections", "/@team/drafts", "/@team/calls", "/@team/racks/default", "/@team/groups"} {
		resp, _ = sam.get(path)
		require.Equal(t, http.StatusForbidden, resp.code, path)
	}
	resp, _ = sam.post("/@team/members/invite", "csrf", sam.csrf("/@team/members"), "username", "pat", "role", "member")
	require.Equal(t, http.StatusForbidden, resp.code)

	// The owner changes the member's role and is told so; the last owner
	// is refused leaving, in words.
	_, body = owner.get("/@team/members")
	require.Contains(t, body, `action="/@team/members/sam/role"`)
	require.Contains(t, body, `action="/@team/members/sam/remove"`)
	resp, _ = owner.post("/@team/members/sam/role", "csrf", csrf, "role", "administrator")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/@team/members?notice=member-role", resp.header.Get("Location"))
	resp, body = owner.post("/@team/leave", "csrf", csrf)
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "A namespace keeps at least one owner.")

	// An administrator is not offered making an owner, nor changing one.
	_, body = sam.get("/@team/members")
	require.Contains(t, body, `commandfor="invite"`)
	require.NotContains(t, body, `<option value="owner"`)
	require.NotContains(t, body, `action="/@team/members/pat/role"`)

	// Leaving goes back to the person's own namespace.
	resp, _ = sam.post("/@team/leave", "csrf", sam.csrf("/@team/members"))
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/@sam?notice=left", resp.header.Get("Location"))
	resp, _ = sam.get("/@team")
	require.Equal(t, http.StatusNotFound, resp.code)
}
