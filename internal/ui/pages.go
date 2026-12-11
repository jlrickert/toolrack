package ui

import (
	"net/http"

	"github.com/go-chi/chi/v5"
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
	// mount registers the routes of a page that is built.
	mount func(h *handler, r chi.Router)
}

// Planned reports whether the page is not built yet.
func (p page) Planned() bool { return p.Will != "" }

// namespacePages returns every page of a namespace, in the rail's order.
func namespacePages() []page {
	return []page{
		{Title: "Overview", mount: func(h *handler, r chi.Router) { r.Get(namespacePattern, h.serveOverview) }},
		{Title: "Connections", Path: connectionsPath, tools: true, mount: (*handler).mountConnections},
		{
			Title: "Racks", Path: "/racks",
			Will: "A rack is a named set of tools, each with its mode. You will give each agent one rack, so one agent can be shown the tools of a few connections and another the rest.",
			Now:  "Today every agent of yours is offered the same tools: the ones you set to direct on your connections.",
		},
		{
			Title: "Drafts", Path: "/drafts",
			Will: "A draft is a list of tool calls an agent recorded instead of running. You will read a draft here, see what each call would change, and apply it or throw it away.",
			Now:  "Today a tool is either hidden or direct, and a direct call runs at once.",
		},
		{Title: "Calls", Path: callsPath, tools: true, mount: (*handler).mountCalls},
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
		show(h, w, h.t.planned, h.userView(r, p.Title, ns.Name, namespaceURL(ns.Name)+p.Path), p)
	}
}
