package ui

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
)

// The pages of shared namespaces: the list of the namespaces a person is
// in, where they make a shared one when they may; and, under /admin, who
// may make them and the form an administrator makes one for somebody with.

const (
	// namespacesPath lists a person's namespaces.
	namespacesPath = "/namespaces"
	// sharingPath is where an administrator decides about shared
	// namespaces.
	sharingPath = adminPath + "/namespaces"
	// removePath is below a shared namespace's address, for its owner.
	removePath = "/remove"
)

// mountNamespaces registers the list of a person's namespaces on a router
// that already requires a browser session.
func (h *handler) mountNamespaces(r chi.Router) {
	r.Get(namespacesPath, h.serveNamespaces)
	r.Post(namespacesPath, h.postNamespace)
	r.Post(namespacesPath+"/invitations/{id}", h.postInvitationAnswer)
}

// mountSharing registers the page about shared namespaces on a router that
// already requires an administrator.
func (h *handler) mountSharing(admin chi.Router) {
	admin.Get(sharingPath, h.serveSharing)
	admin.Post(sharingPath, h.postSharedNamespace)
	admin.Post(sharingPath+"/sharing", h.postSharing)
}

// namespaceRow is a namespace as the list shows it.
type namespaceRow struct {
	Name, URL string
	// Kind is "yours" or "shared", and Role the person's role in a shared
	// one.
	Kind, Role string
}

type namespacesData struct {
	Rows []namespaceRow
	// MayMake is whether the person may make a shared namespace, and Most
	// how many one person may own.
	MayMake bool
	Most    int
	// Name is what was typed for a new namespace that was refused, and
	// Refused that it was: the page then shows the form again, open, with
	// why.
	Name    string
	Refused bool
	// Invitations are the ones that wait for the person's answer.
	Invitations []invitationRow
}

// invitationRow is an invitation as the pages show it. URL is where it is
// answered or withdrawn.
type invitationRow struct {
	Namespace, Username, Role, By, When, URL string
}

func invitationRows(list []core.Invitation, url func(core.Invitation) string) []invitationRow {
	var out []invitationRow
	for _, i := range list {
		out = append(out, invitationRow{
			Namespace: i.Namespace, Username: i.Username, Role: i.Role, By: i.InvitedBy,
			When: i.InvitedAt.UTC().Format(timeLayout), URL: url(i),
		})
	}
	return out
}

func (h *handler) renderNamespaces(w http.ResponseWriter, r *http.Request, name, problem string) {
	list, err := h.core.Namespaces(r.Context(), actor(r))
	if !h.answer(w, r, "listing namespaces failed", err) {
		return
	}
	// The form is in a dialog only somebody who may make one is sent: for
	// anybody else why they were refused is said on the page.
	data := namespacesData{MayMake: list.MayMake, Most: list.Most, Name: name, Refused: problem != "" && list.MayMake}
	data.Rows = append(data.Rows, namespaceRow{Name: list.Own.Name, URL: namespaceURL(list.Own.Name), Kind: "yours"})
	for _, ns := range list.Shared {
		data.Rows = append(data.Rows, namespaceRow{Name: ns.Name, URL: namespaceURL(ns.Name), Kind: namespaceKind(ns), Role: ns.Role})
	}
	data.Invitations = invitationRows(list.Invitations, func(i core.Invitation) string {
		return namespacesPath + "/invitations/" + strconv.FormatInt(i.ID, 10)
	})
	v := h.userView(r, "Namespaces", list.Own.Name, namespacesPath)
	v.Error = problem
	show(h, w, h.t.namespaces, v, data)
}

func (h *handler) serveNamespaces(w http.ResponseWriter, r *http.Request) {
	h.renderNamespaces(w, r, "", "")
}

// postNamespace makes a shared namespace the person owns and goes on to it.
func (h *handler) postNamespace(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	name := strings.TrimSpace(r.PostFormValue("name"))
	ns, err := h.core.AddNamespace(r.Context(), actor(r), core.NewNamespace{Name: name})
	h.settle(w, r, err, change{
		what:  "shared namespace added",
		attrs: []any{"namespace", ns.Name},
		again: func(problem string) { h.renderNamespaces(w, r, name, problem) },
		to:    namespaceURL(ns.Name), notice: noticeNamespaceAdded,
	})
}

// postInvitationAnswer accepts or declines an invitation that waits for
// the person. Accepting goes on to the namespace.
func (h *handler) postInvitationAnswer(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	id, ok := pathID(r, "id")
	if !ok {
		http.NotFound(w, r)
		return
	}
	accept := r.PostFormValue("answer") == "accept"
	ns, err := h.core.AnswerInvitation(r.Context(), actor(r), id, accept)
	c := change{
		what:  "invitation answered",
		attrs: []any{"namespace", ns.Name, "accepted", accept},
		again: func(problem string) { h.renderNamespaces(w, r, "", problem) },
		to:    namespacesPath, notice: noticeInvitationDeclined,
	}
	if accept {
		c.to, c.notice = namespaceURL(ns.Name), noticeInvitationAccepted
	}
	h.settle(w, r, err, c)
}

// postNamespaceRemove removes a shared namespace for its owner, who goes
// back to their own.
func (h *handler) postNamespaceRemove(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace := namespaceIn(r)
	h.settle(w, r, h.core.RemoveNamespace(r.Context(), actor(r), namespace), change{
		what:  "shared namespace removed",
		attrs: []any{"namespace", namespace},
		again: func(problem string) { h.renderOverview(w, r, problem) },
		to:    namespaceURL(actor(r).Person.Username), notice: noticeNamespaceRemoved,
	})
}

// sharingForm is what the forms of the page about shared namespaces held.
type sharingForm struct {
	Name, Owner string
}

type sharingData struct {
	// PeopleMayMake and Most are what is decided, and Namespaces how many
	// shared namespaces there are.
	PeopleMayMake bool
	Most          int
	Namespaces    int
	Form          sharingForm
}

func (h *handler) renderSharing(w http.ResponseWriter, r *http.Request, form sharingForm, problem string) {
	sh, err := h.core.Sharing(r.Context(), actor(r))
	if !h.answer(w, r, "reading sharing failed", err) {
		return
	}
	v := h.adminView(r, "Namespaces", sharingPath)
	v.Error = problem
	show(h, w, h.t.sharing, v, sharingData{PeopleMayMake: sh.PeopleMayMake, Most: sh.MostPerPerson, Namespaces: sh.Namespaces, Form: form})
}

func (h *handler) serveSharing(w http.ResponseWriter, r *http.Request) {
	h.renderSharing(w, r, sharingForm{}, "")
}

// postSharing decides whether people may make their own shared namespaces.
func (h *handler) postSharing(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	most, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("most")))
	if err != nil {
		// Out of bounds, which the core refuses in its own words.
		most = 0
	}
	sh := core.Sharing{PeopleMayMake: r.PostFormValue("people") == "1", MostPerPerson: most}
	h.settle(w, r, h.core.SetSharing(r.Context(), actor(r), sh), change{
		what:  "sharing changed",
		attrs: []any{"people_may_make", sh.PeopleMayMake, "most_per_person", sh.MostPerPerson},
		again: func(problem string) { h.renderSharing(w, r, sharingForm{}, problem) },
		to:    sharingPath, notice: noticeSharingSaved,
	})
}

// postSharedNamespace makes a shared namespace for the person an
// administrator names. The administrator stays where they are: the
// namespace is its owner's, and is not theirs to open.
func (h *handler) postSharedNamespace(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	form := sharingForm{Name: strings.TrimSpace(r.PostFormValue("name")), Owner: strings.TrimSpace(r.PostFormValue("owner"))}
	if form.Owner == "" {
		h.renderSharing(w, r, form, "Name the user who will own the namespace.")
		return
	}
	ns, err := h.core.AddNamespace(r.Context(), actor(r), core.NewNamespace{Name: form.Name, Owner: form.Owner})
	h.settle(w, r, err, change{
		what:  "shared namespace made",
		attrs: []any{"namespace", ns.Name, "owner", form.Owner},
		again: func(problem string) { h.renderSharing(w, r, form, problem) },
		to:    sharingPath, notice: noticeNamespaceMade,
	})
}

// namespaceKind is what the list of namespaces calls a shared one.
func namespaceKind(ns core.Namespace) string {
	if ns.Frozen {
		return "shared, frozen"
	}
	return "shared"
}
