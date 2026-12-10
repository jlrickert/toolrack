package ui

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
)

// The page at /: what toolrack is for someone who is not signed in, and
// for someone who is, what waits for them and how to connect an agent.

func (h *handler) serveHome(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.UserFrom(r.Context()); ok && h.opts.Auth != nil {
		h.serveOverview(w, r)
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
	HasTools    bool
	Connections []connectionRow
	Needs       []attention
	// AgentAddress is where an agent reaches this person's tools.
	AgentAddress string
}

// serveOverview shows a signed-in person what waits for them, their
// connections, and how to connect an agent.
func (h *handler) serveOverview(w http.ResponseWriter, r *http.Request) {
	data := overviewData{HasTools: h.opts.Gateway != nil}
	if data.HasTools {
		list, err := h.opts.Gateway.Connections(r.Context(), currentUser(r).NamespaceID)
		if err != nil {
			h.fail(w, "listing connections failed", err)
			return
		}
		for _, c := range list {
			row := connectionRowOf(c, h.opts.Gateway.Online(c))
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
	}
	show(h, w, h.t.overview, h.userView(r, "Overview", "/"), data)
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
