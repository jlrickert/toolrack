package ui

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/core"
)

// The page at /, which says what toolrack is to someone who is not signed
// in, and a namespace's first page: what waits for its owner and how to
// connect an agent.

// serveHome shows the landing page, or sends someone who is signed in to
// their own namespace.
func (h *handler) serveHome(w http.ResponseWriter, r *http.Request) {
	if signedIn(r) && h.core != nil {
		seeOther(w, r, namespaceURL(actor(r).Person.Username))
		return
	}
	data := homeData{}
	if h.hasTools() {
		// Somebody who is not signed in is shown what people published,
		// when there is something.
		p, err := h.core.PublishedConnections(r.Context(), actor(r), core.PublishedFilter{Limit: 1})
		switch {
		case err == nil && p.Total > 0:
			data.PublicURL = publicPath
		case err != nil && !errors.Is(err, core.ErrNotFound):
			// The page is shown without the link.
			h.log.Error("listing the published connections failed", "error", err)
		}
	}
	show(h, w, h.t.home, h.view(r, "Home"), data)
}

// homeData is what the home page shows: PublicURL lists what people
// published, when publishing is on and something is.
type homeData struct {
	PublicURL string
}

// attention is one thing on the overview that waits for its owner.
type attention struct {
	URL, Name, Text string
}

type overviewData struct {
	// HasTools is false when the server has no gateway.
	HasTools bool
	// ConnectionsURL is where the namespace's connections are.
	ConnectionsURL string
	Connections    []connectionRow
	Needs          []attention
	// AgentAddress is where an agent reaches this person's tools.
	AgentAddress string
	// RacksURL is where the namespace's racks are.
	RacksURL string
	// Shared is true for a shared namespace, Name its name and Role the
	// reader's role in it. RemoveURL is where its owner removes it, and
	// empty for anybody else.
	Shared     bool
	Name, Role string
	RemoveURL  string
	// Runs is false for a plain member of a shared namespace, who is
	// shown none of what it holds.
	Runs bool
	// Rack is the rack the page tells a person to start an agent with in
	// a shared namespace: default, or for a member the first they are
	// given. It is empty for a member who is given none.
	Rack string
	// PoliciesURL is where those who run a shared namespace say who is
	// given which rack.
	PoliciesURL string
	// PublicURL lists what people published, when they may.
	PublicURL string
}

// serveOverview shows a namespace: what waits for its owner, its
// connections, and how to connect an agent.
func (h *handler) serveOverview(w http.ResponseWriter, r *http.Request) {
	h.renderOverview(w, r, "")
}

// renderOverview shows a namespace's overview. problem is why a form on it
// was refused.
func (h *handler) renderOverview(w http.ResponseWriter, r *http.Request, problem string) {
	data := overviewData{HasTools: h.hasTools()}
	// Opening the namespace costs no statement, and says whether its
	// reader runs it: a plain member of a shared namespace is in it and
	// reads nothing of what it holds.
	in, err := h.core.Open(r.Context(), actor(r), namespaceIn(r))
	if !h.answer(w, r, "opening a namespace failed", err) {
		return
	}
	name := in.Name
	data.Runs = in.Runs()
	if data.HasTools {
		data.AgentAddress = agentAddress(h.opts.BaseURL, r)
	}
	if data.Runs && data.HasTools {
		ns, err := h.core.Namespace(r.Context(), actor(r), namespaceIn(r))
		if !h.answer(w, r, "reading the namespace failed", err) {
			return
		}
		if ns.Publishing {
			data.PublicURL = publicPath
		}
		for _, c := range ns.Connections {
			row := connectionRowOf(name, c)
			data.Connections = append(data.Connections, row)
			switch {
			case c.Changed == 1:
				data.Needs = append(data.Needs, attention{row.URL + "#changed", c.Name, "The server changed a tool you turned on. Agents cannot call it until you read the change."})
			case c.Changed > 1:
				data.Needs = append(data.Needs, attention{row.URL + "#changed", c.Name, "The server changed " + strconv.Itoa(c.Changed) + " tools you turned on. Agents cannot call them until you read the changes."})
			}
			if c.ListFailed {
				data.Needs = append(data.Needs, attention{row.URL, c.Name, "The server could not be reached when its tools were last listed."})
			}
		}
	}
	data.ConnectionsURL, data.RacksURL = connectionsURL(name), racksURL(name)
	data.Shared, data.Name, data.Role = in.Shared(), name, in.Role
	data.Rack, data.PoliciesURL = core.DefaultRack, policiesURL(name)
	if !in.Uses(core.DefaultRack) {
		data.Rack = ""
		if len(in.Given) > 0 {
			data.Rack = in.Given[0]
		}
	}
	if in.Owner() {
		data.RemoveURL = namespaceURL(name) + removePath
	}
	v := h.userView(r, "Overview", name, namespaceURL(name))
	v.Error = problem
	show(h, w, h.t.overview, v, data)
}

// agentAddress is the address an agent reaches this server's tools at:
// below base, or below the address the request came to when base is empty.
func agentAddress(base string, r *http.Request) string {
	base = strings.TrimRight(base, "/")
	if base == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	return base + api.MCPPath
}
