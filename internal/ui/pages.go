package ui

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
)

// The pages of a namespace, in one list. The routes and the rail are both
// made from it, so a page cannot be in one and not the other. A namespace's
// pages are under its name, /@name, the way a rack is addressed.

// namespacePattern is the start of every namespace page's route.
const namespacePattern = "/@{namespace}"

// namespaceURL is the address of a namespace's first page, its overview.
func namespaceURL(name string) string { return "/@" + name }

// namespaceIn is the namespace's name in the request's address. It is only
// a name someone typed: the core says whether there is such a namespace for
// whoever asks, and no page decides that itself.
func namespaceIn(r *http.Request) string { return chi.URLParam(r, "namespace") }

// page is one page of a namespace.
type page struct {
	// Title is the page's heading and its entry in the rail.
	Title string
	// Path is the page's address below the namespace's. Empty is the
	// namespace's own address.
	Path string
	// Group is the heading its entry sits under in the rail. Empty is the
	// first list, which has none.
	Group string
	// Will says what a page that is not built yet will hold. A page with
	// this set is planned: it has an address, an entry in the rail marked
	// as planned, and nothing made up to show. Now says what stands in for
	// it today, when something does.
	Will, Now string
	// tools is true for a page that needs the gateway: a server without
	// one does not have it.
	tools bool
	// personal is true for a page only a person's own namespace has, and
	// shared for one only a shared namespace has. A page with neither is
	// in both.
	personal, shared bool
	// runs is true for a page of what a namespace holds, which only those
	// who run it are shown: a plain member of a shared namespace is not.
	runs bool
	// mount registers the routes of a page that is built.
	mount func(h *handler, r chi.Router)
}

// Planned reports whether the page is not built yet.
func (p page) Planned() bool { return p.Will != "" }

// in reports whether a namespace has the page.
func (p page) in(ns core.Namespace) bool {
	if p.runs && !ns.Runs() {
		return false
	}
	if ns.Personal {
		return !p.shared
	}
	return !p.personal
}

// namespacePages returns every page of a namespace, in the rail's order.
func namespacePages() []page {
	return []page{
		{Title: "Overview", mount: func(h *handler, r chi.Router) {
			r.Get(namespacePattern, h.serveOverview)
			r.Post(namespacePattern+removePath, h.postNamespaceRemove)
		}},
		{Title: "Connections", Path: connectionsPath, tools: true, runs: true, mount: (*handler).mountConnections},
		{Title: "Racks", Path: racksPath, tools: true, mount: (*handler).mountRacks},
		{Title: "Relays", Path: relaysPath, tools: true, personal: true, mount: (*handler).mountRelays},
		{Title: "Drafts", Path: draftsPath, tools: true, runs: true, mount: (*handler).mountDrafts},
		{Title: "Calls", Path: callsPath, tools: true, runs: true, mount: (*handler).mountCalls},
		{Title: "Members", Path: membersPath, Group: "Sharing", shared: true, mount: (*handler).mountMembers},
		{
			Title: "Groups", Path: "/groups", Group: "Sharing", shared: true, runs: true,
			Will: "Named sets of this namespace's members, so that a rack is given to a team and not to each person in it.",
		},
		{
			Title: "Policies", Path: "/policies", Group: "Sharing", shared: true, runs: true,
			Will: "Which racks each member or group is given. A policy names racks and never a tool: what a rack offers is set on the rack.",
		},
	}
}

// pagesOf returns the namespace pages a server has: all of them, or without
// the ones that need a gateway.
func pagesOf(tools bool) []page {
	var out []page
	for _, p := range namespacePages() {
		if p.tools && !tools {
			continue
		}
		out = append(out, p)
	}
	return out
}

// mountNamespace registers every namespace page on a router that already
// requires a browser session.
func (h *handler) mountNamespace(r chi.Router) {
	for _, p := range h.pages {
		if p.Planned() {
			r.Get(namespacePattern+p.Path, h.servePlanned(p))
			continue
		}
		p.mount(h, r)
	}
}

// servePlanned shows a page that is not built: what it will hold, and
// nothing else. The core is asked for the namespace like any page asks, so
// a name the person may not open is not found here either.
func (h *handler) servePlanned(p page) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ns, err := h.core.Open(r.Context(), actor(r), namespaceIn(r))
		if !h.answer(w, r, "opening a namespace failed", err) {
			return
		}
		if p.runs && !ns.Runs() {
			http.Error(w, refused, http.StatusForbidden)
			return
		}
		if !p.in(ns) {
			http.NotFound(w, r)
			return
		}
		show(h, w, h.t.planned, h.userView(r, p.Title, ns.Name, namespaceURL(ns.Name)+p.Path), p)
	}
}
