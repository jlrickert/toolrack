package ui

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
)

// The Members page of a shared namespace: who is in it, the invitations
// that wait, and leaving it. Those who run the namespace invite, change a
// role and remove from here; a plain member sees who else is in it.

const (
	membersPath = "/members"
	// leavePath is below a shared namespace's address, for anybody in it.
	leavePath = "/leave"
)

func (h *handler) mountMembers(r chi.Router) {
	list := namespacePattern + membersPath
	r.Get(list, h.serveMembers)
	r.Post(list+"/invite", h.postInvite)
	r.Post(list+"/invitations/{id}/withdraw", h.postInvitationWithdraw)
	r.Post(list+"/{member}/role", h.postMemberRole)
	r.Post(list+"/{member}/remove", h.postMemberRemove)
	r.Post(namespacePattern+leavePath, h.postLeave)
}

// membersURL is the address of a shared namespace's members.
func membersURL(namespace string) string { return namespaceURL(namespace) + membersPath }

// roleChoices are the roles a member can be given, as the pairs options
// takes, and inviteChoices the ones a person is invited as.
var (
	roleChoices   = []string{core.RoleMember, "Member", core.RoleAdministrator, "Administrator", core.RoleOwner, "Owner"}
	inviteChoices = roleChoices[:4]
)

// memberRow is a member as the page shows them.
type memberRow struct {
	Username, Name, Role, Since string
	// You is true for the reader's own row.
	You bool
	// Role is the form that changes their role, and RemoveURL where they
	// are removed. Both are empty when the reader may not, which the core
	// decides again when asked.
	RoleURL   string
	Roles     selectField
	RemoveURL string
}

type membersData struct {
	Name string
	// URL is the page's own address.
	URL     string
	Members []memberRow
	// Runs is true for a reader who runs the namespace: they invite,
	// change a role and remove, and are shown the invitations that wait.
	Runs        bool
	Invitations []invitationRow
	// InviteURL is where the invitation form posts, and LeaveURL where
	// the reader leaves the namespace.
	InviteURL, LeaveURL string
	// Username and InviteRole are what the invitation form held when it
	// was refused, and Refused that it was.
	Username   string
	InviteRole selectField
	Refused    bool
}

// renderMembers shows a shared namespace's members. username and role are
// what the invitation form held when it was refused; problem is why a form
// on the page was refused, and inviting whether it was that one.
func (h *handler) renderMembers(w http.ResponseWriter, r *http.Request, username, role, problem string, inviting bool) {
	view, err := h.core.Members(r.Context(), actor(r), namespaceIn(r))
	if !h.answer(w, r, "listing members failed", err) {
		return
	}
	ns, me := view.Namespace, actor(r).Person.Username
	here := membersURL(ns.Name)
	data := membersData{
		Name: ns.Name, URL: here, Runs: ns.Runs(), InviteURL: here + "/invite", LeaveURL: namespaceURL(ns.Name) + leavePath,
		Username: username, Refused: inviting && problem != "",
		InviteRole: selectField{Name: "role", Label: "As", Options: options(role, inviteChoices...),
			Hint: "A member uses the racks they are given. An administrator also manages the namespace's connections, racks and members."},
	}
	for _, m := range view.Members {
		row := memberRow{Username: m.Username, Name: m.DisplayName, Role: m.Role, Since: m.AddedAt.UTC().Format(timeLayout), You: m.Username == me}
		// Only an owner changes or removes an owner, and nobody removes
		// themselves here: they leave.
		if ns.Runs() && (ns.Owner() || m.Role != core.RoleOwner) {
			one := here + "/" + url.PathEscape(m.Username)
			choices := roleChoices
			if !ns.Owner() {
				choices = inviteChoices
			}
			row.RoleURL = one + "/role"
			row.Roles = selectField{ID: "role-" + m.Username, Name: "role", Label: "Role of " + m.Username, LabelHidden: true, Options: options(m.Role, choices...)}
			if !row.You {
				row.RemoveURL = one + "/remove"
			}
		}
		data.Members = append(data.Members, row)
	}
	data.Invitations = invitationRows(view.Invitations, func(i core.Invitation) string {
		return here + "/invitations/" + strconv.FormatInt(i.ID, 10) + "/withdraw"
	})
	v := h.userView(r, "Members", ns.Name, here)
	v.Error = problem
	show(h, w, h.t.members, v, data)
}

func (h *handler) serveMembers(w http.ResponseWriter, r *http.Request) {
	h.renderMembers(w, r, "", core.RoleMember, "", false)
}

// postInvite sends an invitation. The answer is the same whether or not
// anybody has the username.
func (h *handler) postInvite(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, username, role := namespaceIn(r), strings.TrimSpace(r.PostFormValue("username")), r.PostFormValue("role")
	h.settle(w, r, h.core.Invite(r.Context(), actor(r), namespace, username, role), change{
		what:  "invitation sent",
		attrs: []any{"namespace", namespace, "role", role},
		again: func(problem string) { h.renderMembers(w, r, username, role, problem, true) },
		to:    membersURL(namespace), notice: noticeInvited,
	})
}

func (h *handler) postInvitationWithdraw(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	id, ok := pathID(r, "id")
	if !ok {
		http.NotFound(w, r)
		return
	}
	namespace := namespaceIn(r)
	h.settle(w, r, h.core.WithdrawInvitation(r.Context(), actor(r), namespace, id), change{
		what:  "invitation withdrawn",
		attrs: []any{"namespace", namespace},
		again: func(problem string) { h.renderMembers(w, r, "", core.RoleMember, problem, false) },
		to:    membersURL(namespace), notice: noticeInvitationGone,
	})
}

func (h *handler) postMemberRole(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, member, role := namespaceIn(r), chi.URLParam(r, "member"), r.PostFormValue("role")
	h.settle(w, r, h.core.SetMemberRole(r.Context(), actor(r), namespace, member, role), change{
		what:  "member's role set",
		attrs: []any{"namespace", namespace, "member", member, "role", role},
		again: func(problem string) { h.renderMembers(w, r, "", core.RoleMember, problem, false) },
		to:    membersURL(namespace), notice: noticeMemberRole,
	})
}

func (h *handler) postMemberRemove(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, member := namespaceIn(r), chi.URLParam(r, "member")
	h.settle(w, r, h.core.RemoveMember(r.Context(), actor(r), namespace, member), change{
		what:  "member removed",
		attrs: []any{"namespace", namespace, "member", member},
		again: func(problem string) { h.renderMembers(w, r, "", core.RoleMember, problem, false) },
		to:    membersURL(namespace), notice: noticeMemberRemoved,
	})
}

// postLeave takes the person out of a shared namespace, back to their own.
func (h *handler) postLeave(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace := namespaceIn(r)
	h.settle(w, r, h.core.LeaveNamespace(r.Context(), actor(r), namespace), change{
		what:  "member left",
		attrs: []any{"namespace", namespace},
		again: func(problem string) { h.renderMembers(w, r, "", core.RoleMember, problem, false) },
		to:    namespaceURL(actor(r).Person.Username), notice: noticeLeft,
	})
}
