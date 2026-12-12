package ui

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
)

// The Groups page of a shared namespace: its groups, who is in each, and
// the forms that make one, fill it and remove it. It is for those who run
// the namespace.

const groupsPath = "/groups"

func (h *handler) mountGroups(r chi.Router) {
	list := namespacePattern + groupsPath
	r.Get(list, h.serveGroups)
	r.Post(list, h.postGroup)
	r.Post(list+"/{group}/remove", h.postGroupRemove)
	r.Post(list+"/{group}/members", h.postGroupMember)
	r.Post(list+"/{group}/members/{member}/remove", h.postGroupMemberRemove)
}

// groupsURL is the address of a shared namespace's groups.
func groupsURL(namespace string) string { return namespaceURL(namespace) + groupsPath }

// groupMember is somebody in a group, and where they are taken out of it.
type groupMember struct {
	Username, RemoveURL string
}

// groupUnit is a group as the page shows it.
type groupUnit struct {
	Name    string
	Members []groupMember
	// AddURL is where the form that puts a member in it posts, and Add
	// the members who are not in it yet. Add has no options when
	// everybody is.
	AddURL    string
	Add       selectField
	RemoveURL string
}

type groupsData struct {
	Namespace string
	// URL is the page's own address, where the form that makes a group
	// posts, and MembersURL where the namespace's members are.
	URL, MembersURL string
	Groups          []groupUnit
	// Name is what the form that makes a group held when it was refused,
	// and Refused that it was.
	Name    string
	Refused bool
}

// renderGroups shows a shared namespace's groups. name is what the form
// that makes one held when it was refused; problem is why a form on the
// page was refused, and making whether it was that one.
func (h *handler) renderGroups(w http.ResponseWriter, r *http.Request, name, problem string, making bool) {
	view, err := h.core.Groups(r.Context(), actor(r), namespaceIn(r))
	if !h.answer(w, r, "listing groups failed", err) {
		return
	}
	ns := view.Namespace.Name
	here := groupsURL(ns)
	data := groupsData{Namespace: ns, URL: here, MembersURL: membersURL(ns), Name: name, Refused: making && problem != ""}
	for _, g := range view.Groups {
		one := here + "/" + url.PathEscape(g.Name)
		unit := groupUnit{Name: g.Name, AddURL: one + "/members", RemoveURL: one + "/remove"}
		for _, m := range g.Members {
			unit.Members = append(unit.Members, groupMember{Username: m, RemoveURL: one + "/members/" + url.PathEscape(m) + "/remove"})
		}
		var rest []string
		for _, m := range view.Members {
			if !slices.Contains(g.Members, m.Username) {
				rest = append(rest, m.Username, m.Username)
			}
		}
		unit.Add = selectField{ID: "add-" + g.Name, Name: "username", Label: "Add a member", Options: options("", rest...)}
		data.Groups = append(data.Groups, unit)
	}
	v := h.userView(r, "Groups", ns, here)
	v.Error = problem
	show(h, w, h.t.groups, v, data)
}

func (h *handler) serveGroups(w http.ResponseWriter, r *http.Request) {
	h.renderGroups(w, r, "", "", false)
}

func (h *handler) postGroup(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, name := namespaceIn(r), strings.TrimSpace(r.PostFormValue("name"))
	g, err := h.core.AddGroup(r.Context(), actor(r), namespace, name)
	h.settle(w, r, err, change{
		what:  "group made",
		attrs: []any{"namespace", namespace, "group", g.Name},
		again: func(problem string) { h.renderGroups(w, r, name, problem, true) },
		to:    groupsURL(namespace), notice: noticeGroupMade,
	})
}

// groupChange is what the page's other forms share: each is refused on the
// page it came from, and goes back to it.
func (h *handler) groupChange(w http.ResponseWriter, r *http.Request, err error, what string, n notice) {
	namespace := namespaceIn(r)
	h.settle(w, r, err, change{
		what:  what,
		attrs: []any{"namespace", namespace, "group", chi.URLParam(r, "group")},
		again: func(problem string) { h.renderGroups(w, r, "", problem, false) },
		to:    groupsURL(namespace), notice: n,
	})
}

func (h *handler) postGroupRemove(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	err := h.core.RemoveGroup(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "group"))
	h.groupChange(w, r, err, "group removed", noticeGroupRemoved)
}

func (h *handler) postGroupMember(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	err := h.core.AddGroupMember(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "group"), r.PostFormValue("username"))
	h.groupChange(w, r, err, "group member added", noticeGroupMember)
}

func (h *handler) postGroupMemberRemove(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	err := h.core.RemoveGroupMember(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "group"), chi.URLParam(r, "member"))
	h.groupChange(w, r, err, "group member removed", noticeGroupMemberRemoved)
}
