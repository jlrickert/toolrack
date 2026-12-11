package ui

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
)

// The pages where a person keeps their racks. A rack is a named set of
// tools; an agent is served one rack and sees the tools that are direct in
// it. Which tools those are is chosen on a connection's page, for one rack
// at a time.

const racksPath = "/racks"

func (h *handler) mountRacks(r chi.Router) {
	list, one := namespacePattern+racksPath, namespacePattern+racksPath+"/{rack}"
	r.Get(list, h.serveRacks)
	r.Post(list, h.postRack)
	r.Get(one, h.serveRack)
	r.Post(one+"/remove", h.postRackRemove)
}

// racksURL is the address of a namespace's racks.
func racksURL(namespace string) string { return namespaceURL(namespace) + racksPath }

// rackURL is the address of one rack's page.
func rackURL(namespace, rack string) string {
	return racksURL(namespace) + "/" + url.PathEscape(rack)
}

// rackAddress is a rack as a person writes it and a harness names it.
func rackAddress(namespace, rack string) string { return "@" + namespace + "/" + rack }

// connectionInRackURL is the address of a connection's page with the modes
// of one rack. The default rack is the page's own address.
func connectionInRackURL(namespace, connection, rack string) string {
	u := connectionURL(namespace, connection)
	if rack == "" || rack == core.DefaultRack {
		return u
	}
	return u + "?" + url.Values{"rack": {rack}}.Encode()
}

// rackIn is the rack's name in the request's address.
func rackIn(r *http.Request) string { return chi.URLParam(r, "rack") }

// rackRow is a rack as the pages show it.
type rackRow struct {
	Name, URL, Address string
	// Tools is how many tools an agent served the rack sees, and Tokens
	// how many access tokens were made for it.
	Tools, Tokens int
	// Default is true for the rack every namespace has, which stays.
	Default bool
}

func rackRowOf(namespace string, r core.Rack) rackRow {
	return rackRow{
		Name: r.Name, URL: rackURL(namespace, r.Name), Address: rackAddress(namespace, r.Name),
		Tools: r.Tools, Tokens: r.Tokens, Default: r.Name == core.DefaultRack,
	}
}

type racksData struct {
	// URL is the page's own address, which its form posts to.
	URL   string
	Racks []rackRow
	// Name is what was typed for a new rack that was refused.
	Name string
}

// renderRacks shows a namespace's racks. name is what the form held when it
// was refused, and problem why.
func (h *handler) renderRacks(w http.ResponseWriter, r *http.Request, namespace, name, problem string) {
	view, err := h.core.Racks(r.Context(), actor(r), namespace)
	if !h.answer(w, r, "listing racks failed", err) {
		return
	}
	ns := view.Namespace.Name
	data := racksData{URL: racksURL(ns), Name: name}
	for _, rack := range view.Racks {
		data.Racks = append(data.Racks, rackRowOf(ns, rack))
	}
	v := h.userView(r, "Racks", ns, data.URL)
	v.Error = problem
	show(h, w, h.t.racks, v, data)
}

func (h *handler) serveRacks(w http.ResponseWriter, r *http.Request) {
	h.renderRacks(w, r, namespaceIn(r), "", "")
}

// postRack makes a rack and goes on to its page, where its tools are
// chosen.
func (h *handler) postRack(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, name := namespaceIn(r), strings.TrimSpace(r.PostFormValue("name"))
	rack, err := h.core.AddRack(r.Context(), actor(r), namespace, name)
	h.settle(w, r, err, change{
		what:  "rack added",
		attrs: []any{"namespace", namespace, "rack", rack.Name},
		again: func(problem string) { h.renderRacks(w, r, namespace, name, problem) },
		to:    rackURL(namespace, rack.Name), notice: noticeRackAdded,
	})
}

// rackConnection is a connection on a rack's page: what it offers in the
// rack, and where that is chosen.
type rackConnection struct {
	Name, URL string
	// Direct is how many of its tools an agent served the rack sees, of
	// Tools the server has.
	Direct, Tools int
}

type rackData struct {
	R           rackRow
	Connections []rackConnection
	// ConnectionsURL is where a connection is added, AccountURL where a
	// token is made, and Command what starts an agent on the rack.
	ConnectionsURL, AccountURL, Command string
	// AgentAddress is where an agent reaches the server over HTTP.
	AgentAddress string
}

// renderRack shows one rack. A rack that is not the namespace's, or is in a
// namespace the person may not open, does not exist for them.
func (h *handler) renderRack(w http.ResponseWriter, r *http.Request, namespace, name, problem string) {
	view, err := h.core.Rack(r.Context(), actor(r), namespace, name)
	if !h.answer(w, r, "reading a rack failed", err) {
		return
	}
	ns := view.Namespace.Name
	data := rackData{
		R:              rackRowOf(ns, view.Rack),
		ConnectionsURL: connectionsURL(ns),
		AccountURL:     accountPath,
		Command:        "toolrack mcp --rack " + rackAddress(ns, view.Rack.Name),
		AgentAddress:   agentAddress(h.opts.BaseURL, r),
	}
	for _, c := range view.Connections {
		data.Connections = append(data.Connections, rackConnection{
			Name: c.Name, URL: connectionInRackURL(ns, c.Name, view.Rack.Name), Direct: c.Direct, Tools: c.Tools,
		})
	}
	v := h.userView(r, view.Rack.Name, ns, racksURL(ns))
	v.Crumb, v.Error = &crumb{Title: "Racks", URL: racksURL(ns)}, problem
	v.address = data.R.URL
	show(h, w, h.t.rack, v, data)
}

func (h *handler) serveRack(w http.ResponseWriter, r *http.Request) {
	h.renderRack(w, r, namespaceIn(r), rackIn(r), "")
}

// postRackRemove removes a rack, which ends the tokens made for it.
func (h *handler) postRackRemove(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, name := namespaceIn(r), rackIn(r)
	h.settle(w, r, h.core.RemoveRack(r.Context(), actor(r), namespace, name), change{
		what:  "rack removed",
		attrs: []any{"namespace", namespace, "rack", name},
		again: func(problem string) { h.renderRack(w, r, namespace, name, problem) },
		to:    racksURL(namespace), notice: noticeRackRemoved,
	})
}
