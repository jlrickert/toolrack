package ui

import (
	"fmt"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
)

// The pages of a person's relays: the programs on their machines that run
// MCP servers and offer them here. There are two kinds, on one list. The
// relay of a machine offers servers, and its page is where a person adds
// the ones they want as connections. The relay of a project's directory
// declares its servers with the modes the project's file gives their
// tools, so its page shows them and sets nothing.

const (
	relaysPath = "/relays"
	// projectsPath is where a project's relays were listed before they
	// were listed with the others. It answers with where they are now.
	projectsPath = "/projects"
)

func (h *handler) mountRelays(r chi.Router) {
	list, one := namespacePattern+relaysPath, namespacePattern+relaysPath+"/{relay}"
	r.Get(list, h.serveRelays)
	r.Get(one, h.serveRelay)
	r.Post(one+"/disconnect", h.postRelayDisconnect)
	r.Post(one+"/forget", h.postRelayForget)
	// Both lead to an address on this site, whatever the request named:
	// it starts with a namespace's own path, "/@".
	r.Get(namespacePattern+projectsPath, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, relaysURL(namespaceIn(r)), http.StatusPermanentRedirect) //nolint:gosec // see above
	})
	r.Get(namespacePattern+projectsPath+"/{relay}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, relayURL(namespaceIn(r), relayIn(r)), http.StatusPermanentRedirect) //nolint:gosec // see above
	})
}

// relaysURL is the address of a namespace's relays.
func relaysURL(namespace string) string { return namespaceURL(namespace) + relaysPath }

// relayURL is the address of one relay's page.
func relayURL(namespace, name string) string {
	return relaysURL(namespace) + "/" + url.PathEscape(name)
}

// relayIn is the relay's name in the request's address.
func relayIn(r *http.Request) string { return chi.URLParam(r, "relay") }

// projectFile is the name of the file a project's servers and modes are
// written in.
const projectFile = ".toolrack.yaml"

// relayRow is a relay as the pages show it. Title is what to call it: the
// name of a machine's relay, or the name a project's machine gave the
// directory, which is that machine's own text.
type relayRow struct {
	Name, Title, URL string
	// Directory says it is the relay of a project's directory, and Kind
	// says which it is in words.
	Directory bool
	Kind      string
	// Seen is when it last connected, and Since from when it has been
	// connected, when it is.
	Seen, Since    string
	Connected      bool
	Servers, Tools int
}

func relayRowOf(namespace string, info core.RelayInfo) relayRow {
	row := relayRow{
		Name: info.Name, Title: info.Name, URL: relayURL(namespace, info.Name),
		Directory: info.Directory, Kind: "Machine",
		Seen: info.SeenAt.UTC().Format(timeLayout), Connected: info.Connected,
		Servers: info.Servers, Tools: info.Tools,
	}
	if info.Directory {
		row.Kind = "Project"
		if info.Label != "" {
			row.Title = info.Label
		}
	}
	if info.Connected {
		row.Since = info.Since.UTC().Format(timeLayout)
	}
	return row
}

type relaysData struct {
	Relays []relayRow
	// File is the name of a project's file.
	File string
}

func (h *handler) serveRelays(w http.ResponseWriter, r *http.Request) {
	view, err := h.core.Relays(r.Context(), actor(r), namespaceIn(r))
	if !h.answer(w, r, "listing relays failed", err) {
		return
	}
	ns := view.Namespace.Name
	data := relaysData{File: projectFile}
	for _, info := range view.Relays {
		data.Relays = append(data.Relays, relayRowOf(ns, info))
	}
	show(h, w, h.t.relays, h.userView(r, "Relays", ns, relaysURL(ns)), data)
}

// offerRow is a server of a machine's relay: the connection that uses it,
// or the form that adds one while the relay offers it.
type offerRow struct {
	Relay, Server string
	// Offered says the relay offers the server now.
	Offered bool
	// ConnectionName and ConnectionURL are set when it has been added.
	ConnectionName, ConnectionURL string
	// FieldID is the id of the name field in the form that adds it.
	FieldID string
}

// projectTool is one tool of a project's server.
type projectTool struct {
	Name, Description string
	// Mode is the mode the project's file gives it, as a word, and Rule
	// the rule of a custom one.
	Mode, Rule string
	ReadOnly   bool
}

// projectServer is one server of a project.
type projectServer struct {
	Name   string
	Online bool
	Listed string
	Tools  []projectTool
}

type relayData struct {
	R relayRow
	// AddURL is where a machine's server is added as a connection.
	AddURL string
	// Offers are a machine's servers, and Servers a project's.
	Offers  []offerRow
	Servers []projectServer
	// Forget says what forgetting the relay removes.
	Forget string
	File   string
}

func (h *handler) renderRelay(w http.ResponseWriter, r *http.Request, namespace, name, problem string) {
	view, err := h.core.Relay(r.Context(), actor(r), namespace, name)
	if !h.answer(w, r, "reading a relay failed", err) {
		return
	}
	ns := view.Namespace.Name
	data := relayData{R: relayRowOf(ns, view.Relay), AddURL: connectionsURL(ns), File: projectFile}
	for _, o := range view.Offers {
		offer := offerRow{Relay: name, Server: o.Server, Offered: o.Offered, ConnectionName: o.ConnectionName, FieldID: "add-" + o.Server}
		if o.ConnectionID != 0 {
			offer.ConnectionURL = connectionURL(ns, o.ConnectionName)
		}
		data.Offers = append(data.Offers, offer)
	}
	for _, s := range view.Servers {
		row := projectServer{Name: s.Name, Online: s.Online}
		if s.ListedAt != nil {
			row.Listed = s.ListedAt.UTC().Format(timeLayout)
		}
		for _, t := range s.Tools {
			row.Tools = append(row.Tools, projectTool{
				Name: t.Name, Description: t.Description, Mode: modeLabels[t.Mode], Rule: t.Rule,
				ReadOnly: t.ReadOnly,
			})
		}
		data.Servers = append(data.Servers, row)
	}
	switch {
	case view.Relay.Directory:
		data.Forget = "Its servers and their tools are removed here, and forwarding stops. Nothing on your machine is changed. An agent started in the project later forwards it again as a new one."
	case view.Relay.Servers == 0:
		data.Forget = "The relay is removed from this list, and disconnected if it is connected. No connection uses it. Nothing on your machine is changed."
	case view.Relay.Servers == 1:
		data.Forget = "The relay is removed with the 1 connection that uses it: the connection leaves every rack, and the modes you set for its tools are gone. Nothing on your machine is changed."
	default:
		data.Forget = fmt.Sprintf("The relay is removed with the %d connections that use it: they leave every rack, and the modes you set for their tools are gone. Nothing on your machine is changed.", view.Relay.Servers)
	}
	v := h.userView(r, data.R.Title, ns, relaysURL(ns))
	v.Crumb, v.Error = &crumb{Title: "Relays", URL: relaysURL(ns)}, problem
	v.address = data.R.URL
	show(h, w, h.t.relay, v, data)
}

func (h *handler) serveRelay(w http.ResponseWriter, r *http.Request) {
	h.renderRelay(w, r, namespaceIn(r), relayIn(r), "")
}

// postRelayDisconnect ends a relay's connection. The relay stays on the
// list, with whatever uses it.
func (h *handler) postRelayDisconnect(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, name := namespaceIn(r), relayIn(r)
	h.settle(w, r, h.core.DisconnectRelay(r.Context(), actor(r), namespace, name), change{
		what:  "relay disconnected",
		attrs: []any{"namespace", namespace, "relay", name},
		again: func(problem string) { h.renderRelay(w, r, namespace, name, problem) },
		to:    relayURL(namespace, name), notice: noticeRelayDisconnected,
	})
}

// postRelayForget removes a relay with the connections that use it.
func (h *handler) postRelayForget(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, name := namespaceIn(r), relayIn(r)
	h.settle(w, r, h.core.ForgetRelay(r.Context(), actor(r), namespace, name), change{
		what:  "relay forgotten",
		attrs: []any{"namespace", namespace, "relay", name},
		again: func(problem string) { h.renderRelay(w, r, namespace, name, problem) },
		to:    relaysURL(namespace), notice: noticeRelayForgotten,
	})
}
