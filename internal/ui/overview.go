package ui

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/jlrickert/toolrack/internal/api"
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
	show(h, w, h.t.home, h.view(r, "Home"), none{})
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
}

// serveOverview shows a namespace: what waits for its owner, its
// connections, and how to connect an agent.
func (h *handler) serveOverview(w http.ResponseWriter, r *http.Request) {
	data := overviewData{HasTools: h.hasTools()}
	var name string
	if data.HasTools {
		ns, err := h.core.Namespace(r.Context(), actor(r), namespaceIn(r))
		if !h.answer(w, r, "reading the namespace failed", err) {
			return
		}
		name = ns.Namespace.Name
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
		data.AgentAddress = agentAddress(h.opts.BaseURL, r)
	} else {
		ns, err := h.core.Open(r.Context(), actor(r), namespaceIn(r))
		if !h.answer(w, r, "opening a namespace failed", err) {
			return
		}
		name = ns.Name
	}
	data.ConnectionsURL, data.RacksURL = connectionsURL(name), racksURL(name)
	show(h, w, h.t.overview, h.userView(r, "Overview", name, namespaceURL(name)), data)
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
