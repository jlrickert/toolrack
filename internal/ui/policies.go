package ui

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
)

// The Policies page of a shared namespace: who is given each of its
// racks, and the forms that give one and take it back. It is for those
// who run the namespace.

const policiesPath = "/policies"

func (h *handler) mountPolicies(r chi.Router) {
	list := namespacePattern + policiesPath
	r.Get(list, h.servePolicies)
	r.Post(list+"/{rack}/give", h.postRackGive)
	r.Post(list+"/{rack}/take", h.postRackTake)
}

// policiesURL is the address of a shared namespace's policies.
func policiesURL(namespace string) string { return namespaceURL(namespace) + policiesPath }

// Who a rack is given to, as the page's forms name it in their "to" field:
// everyone, group:NAME or member:NAME.
const (
	toEveryone = "everyone"
	toGroup    = "group:"
	toMember   = "member:"
)

// granteeIn reads who a form names. Anything else names nobody, which the
// core refuses in words.
func granteeIn(r *http.Request) core.Grantee {
	to := r.PostFormValue("to")
	if name, ok := strings.CutPrefix(to, toGroup); ok {
		return core.Grantee{Group: name}
	}
	if name, ok := strings.CutPrefix(to, toMember); ok {
		return core.Grantee{Member: name}
	}
	return core.Grantee{Everyone: to == toEveryone}
}

// given is one thing a rack is given to, and the form field that takes it
// back.
type given struct {
	// Kind is "All members", "Group" or "Member", and Name the group's or
	// the member's.
	Kind, Name, To string
}

// policyUnit is one rack's policy as the page shows it.
type policyUnit struct {
	Rack, RackURL string
	Given         []given
	// GiveURL and TakeURL are where the forms post. Give has what the
	// rack is not given to yet, and no options when there is nothing left.
	GiveURL, TakeURL string
	Give             selectField
}

type policiesData struct {
	Namespace string
	// GroupsURL and MembersURL are where the namespace's groups and
	// members are.
	GroupsURL, MembersURL string
	Policies              []policyUnit
}

// renderPolicies shows who each rack of a shared namespace is given to.
// problem is why a form on the page was refused.
func (h *handler) renderPolicies(w http.ResponseWriter, r *http.Request, problem string) {
	view, err := h.core.Policies(r.Context(), actor(r), namespaceIn(r))
	if !h.answer(w, r, "listing policies failed", err) {
		return
	}
	ns := view.Namespace.Name
	here := policiesURL(ns)
	data := policiesData{Namespace: ns, GroupsURL: groupsURL(ns), MembersURL: membersURL(ns)}
	for _, p := range view.Policies {
		one := here + "/" + url.PathEscape(p.Rack)
		unit := policyUnit{Rack: p.Rack, RackURL: rackURL(ns, p.Rack), GiveURL: one + "/give", TakeURL: one + "/take"}
		var rest []string
		if p.Everyone {
			unit.Given = append(unit.Given, given{Kind: "All members", To: toEveryone})
		} else {
			rest = append(rest, toEveryone, "All members")
		}
		for _, g := range view.Groups {
			if slices.Contains(p.Groups, g) {
				unit.Given = append(unit.Given, given{Kind: "Group", Name: g, To: toGroup + g})
			} else {
				rest = append(rest, toGroup+g, "Group "+g)
			}
		}
		for _, m := range view.Members {
			// Those who run the namespace use every rack of it, so a
			// rack is given only to a plain member by name.
			switch {
			case slices.Contains(p.Members, m.Username):
				unit.Given = append(unit.Given, given{Kind: "Member", Name: m.Username, To: toMember + m.Username})
			case m.Role == core.RoleMember:
				rest = append(rest, toMember+m.Username, "Member "+m.Username)
			}
		}
		unit.Give = selectField{ID: "give-" + p.Rack, Name: "to", Label: "Give it to", Options: options("", rest...)}
		data.Policies = append(data.Policies, unit)
	}
	v := h.userView(r, "Policies", ns, here)
	v.Error = problem
	show(h, w, h.t.policies, v, data)
}

func (h *handler) servePolicies(w http.ResponseWriter, r *http.Request) {
	h.renderPolicies(w, r, "")
}

// policyChange settles either form of the page.
func (h *handler) policyChange(w http.ResponseWriter, r *http.Request, err error, what string, n notice) {
	namespace := namespaceIn(r)
	h.settle(w, r, err, change{
		what:  what,
		attrs: []any{"namespace", namespace, "rack", chi.URLParam(r, "rack")},
		again: func(problem string) { h.renderPolicies(w, r, problem) },
		to:    policiesURL(namespace), notice: n,
	})
}

func (h *handler) postRackGive(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	err := h.core.GiveRack(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "rack"), granteeIn(r))
	h.policyChange(w, r, err, "rack given", noticeRackGiven)
}

func (h *handler) postRackTake(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	err := h.core.TakeRack(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "rack"), granteeIn(r))
	h.policyChange(w, r, err, "rack taken back", noticeRackTaken)
}
