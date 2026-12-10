package ui

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/gateway"
)

// The pages where a person keeps their connections and says which tools
// their agents may call. Everything a connection's server says (a tool's
// name, title, description, and schema) is shown as text and nothing more.

const connectionsPath = "/connections"

const (
	// toolsPerPage is how many tools one page of a connection shows.
	toolsPerPage = 50
	// changedShown is how many changed tools a connection's page lays out.
	changedShown = 20
	// descriptionShown is how much of a tool's description the list shows.
	descriptionShown = 240
)

// mountConnections registers the pages on a router that already requires a
// browser session.
func (h *handler) mountConnections(r chi.Router) {
	r.Get(connectionsPath, h.serveConnections)
	r.Post(connectionsPath, h.postConnection)
	r.Post(relayAddPath, h.postRelayConnection)
	r.Post(relayDisconnectPath, h.postRelayDisconnect)
	r.Get(connectionsPath+"/{id}", h.serveConnection)
	r.Post(connectionsPath+"/{id}/refresh", h.postConnectionRefresh)
	r.Post(connectionsPath+"/{id}/credential", h.postConnectionCredential)
	r.Post(connectionsPath+"/{id}/remove", h.postConnectionRemove)
	r.Post(connectionsPath+"/{id}/modes", h.postConnectionModes)
	r.Post(connectionsPath+"/{id}/tools/{tool}/accept", h.postToolAccept)
}

// Where an offered server is added, and where a relay is disconnected.
const (
	relayAddPath        = connectionsPath + "/relay"
	relayDisconnectPath = relayAddPath + "/disconnect"
)

func connectionURL(id int64) string {
	return connectionsPath + "/" + strconv.FormatInt(id, 10)
}

// connectionRow is a connection as the pages show it.
type connectionRow struct {
	gateway.Connection
	URL string
	// State is "ready", "unreachable", "relay offline", or "not listed yet".
	State, StateClass string
	Listed            string
	// Credential says how the credential is sent, never what it is.
	Credential string
	// Relayed says the server is on its owner's machine, behind a relay,
	// and Offline that the relay is not connected just now.
	Relayed, Offline bool
	// RemoveText is what removing the connection will do.
	RemoveText string
}

// connectionRowOf describes a connection. online says whether it can be
// used right now, which only a relay connection can fail.
func connectionRowOf(c gateway.Connection, online bool) connectionRow {
	row := connectionRow{
		Connection: c, URL: connectionURL(c.ID), State: "not listed yet", Listed: "never", Credential: "none",
		Relayed:    c.Kind == gateway.KindRelay,
		RemoveText: "Its tools disappear from your agents at once, and its credential is deleted. This cannot be undone.",
	}
	if row.Relayed {
		row.RemoveText = "Its tools disappear from your agents at once. Nothing on your machine changes, and the relay will offer the server again."
	}
	if c.ListedAt != nil {
		row.Listed = c.ListedAt.UTC().Format(timeLayout)
		row.State, row.StateClass = "ready", "ok"
		if c.ListFailed {
			row.State, row.StateClass = "unreachable", "err"
		}
	}
	if !online {
		// Not a fault to mend: the machine is off, or the relay is.
		row.Offline, row.State, row.StateClass = true, "relay offline", ""
	}
	switch c.AuthKind {
	case gateway.AuthBearer:
		row.Credential = "a bearer token"
	case gateway.AuthHeader:
		row.Credential = "the header " + c.AuthHeader
	}
	return row
}

// credentialField is the select that says how a credential is sent.
func credentialField(kind, hint string) selectField {
	if kind == "" {
		kind = gateway.AuthNone
	}
	return selectField{Name: "auth", Label: "Credential", Hint: hint, Options: options(kind,
		gateway.AuthNone, "None", gateway.AuthBearer, "A bearer token", gateway.AuthHeader, "A value in a header")}
}

// credentialOf reads a credential from a posted form.
func credentialOf(r *http.Request) gateway.Credential {
	return gateway.Credential{
		Kind:   r.PostFormValue("auth"),
		Header: strings.TrimSpace(r.PostFormValue("header")),
		Value:  r.PostFormValue("credential"),
	}
}

// connectionForm is the new-connection form as posted, without the
// credential: that is never sent back to the browser.
type connectionForm struct {
	Name, Address, Header string
	Auth                  selectField
}

// relayRow is a connected relay as the page shows it.
type relayRow struct {
	Name, Since string
	Offers      []offerRow
}

// offerRow is a server a relay offers: the connection that uses it, or the
// form that adds one.
type offerRow struct {
	Relay, Server string
	// ConnectionName and ConnectionURL are set when it has been added.
	ConnectionName, ConnectionURL string
	// FieldID is the id of the name field in the form that adds it.
	FieldID string
}

type connectionsData struct {
	Connections []connectionRow
	Relays      []relayRow
	Form        connectionForm
	// CanStore is false when the server has no key to seal a credential.
	CanStore bool
}

func (h *handler) renderConnections(w http.ResponseWriter, r *http.Request, form connectionForm, problem string) {
	list, err := h.opts.Gateway.Connections(r.Context(), currentUser(r).NamespaceID)
	if err != nil {
		h.fail(w, "listing connections failed", err)
		return
	}
	relays, err := h.opts.Gateway.Relays(r.Context(), currentUser(r).ID)
	if err != nil {
		h.fail(w, "listing relays failed", err)
		return
	}
	data := connectionsData{Form: form, CanStore: h.opts.Gateway.CanStoreCredentials()}
	for _, c := range list {
		data.Connections = append(data.Connections, connectionRowOf(c, h.opts.Gateway.Online(c)))
	}
	for _, info := range relays {
		row := relayRow{Name: info.Name, Since: info.Since.UTC().Format(timeLayout)}
		for _, o := range info.Offers {
			offer := offerRow{Relay: info.Name, Server: o.Server, ConnectionName: o.ConnectionName, FieldID: "add-" + info.Name + "-" + o.Server}
			if o.ConnectionID != 0 {
				offer.ConnectionURL = connectionURL(o.ConnectionID)
			}
			row.Offers = append(row.Offers, offer)
		}
		data.Relays = append(data.Relays, row)
	}
	v := h.userView(r, "Connections", connectionsPath)
	v.Error = problem
	show(h, w, h.t.connections, v, data)
}

// authHint is the hint under the select that says how the new connection
// signs in.
const authHint = "How toolrack signs in to the server. Leave the two fields below empty for none."

func (h *handler) serveConnections(w http.ResponseWriter, r *http.Request) {
	h.renderConnections(w, r, connectionForm{Auth: credentialField("", authHint)}, "")
}

func (h *handler) postConnection(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	user := currentUser(r)
	credential := credentialOf(r)
	form := connectionForm{
		Name:    strings.TrimSpace(r.PostFormValue("name")),
		Address: strings.TrimSpace(r.PostFormValue("address")),
		Header:  credential.Header,
		Auth:    credentialField(credential.Kind, authHint),
	}
	c, err := h.opts.Gateway.CreateConnection(r.Context(), user.NamespaceID, gateway.NewConnection{
		Name: form.Name, Address: form.Address, Credential: credential,
	})
	h.added(w, r, c, err, form)
}

// postRelayConnection adds a connection to a server one of the person's
// relays offers. Like every change here it needs a browser session: a relay
// offers, and only its owner adds.
func (h *handler) postRelayConnection(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	c, err := h.opts.Gateway.AddRelayConnection(r.Context(), currentUser(r).ID,
		strings.TrimSpace(r.PostFormValue("name")), r.PostFormValue("relay"), r.PostFormValue("server"))
	h.added(w, r, c, err, connectionForm{Auth: credentialField("", authHint)})
}

func (h *handler) postRelayDisconnect(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	name := r.PostFormValue("relay")
	err := h.opts.Gateway.DisconnectRelay(currentUser(r).ID, name)
	if errors.Is(err, gateway.ErrNotFound) {
		// It left by itself meanwhile, which is what was asked for.
		err = nil
	}
	h.settle(w, r, err, change{
		what:  "relay disconnected",
		attrs: []any{"relay", name},
		again: func(problem string) {
			h.renderConnections(w, r, connectionForm{Auth: credentialField("", authHint)}, problem)
		},
		to: connectionsPath, notice: noticeRelayDisconnected,
	})
}

// added answers a posted new connection: on to its page with its tools
// listed, or the connections page again with what was wrong.
func (h *handler) added(w http.ResponseWriter, r *http.Request, c gateway.Connection, err error, form connectionForm) {
	user := currentUser(r)
	added := change{
		what:  "connection added",
		attrs: []any{"connection", c.ID},
		again: func(problem string) { h.renderConnections(w, r, form, problem) },
		to:    connectionURL(c.ID), notice: noticeConnectionAdded,
	}
	if err == nil {
		// List its tools right away. When that fails the connection stays,
		// and its page says what went wrong.
		if _, err = h.opts.Gateway.Refresh(r.Context(), user.NamespaceID, c.ID); err != nil {
			h.log.Info(added.what, "by", user.Username, "connection", c.ID)
			added.what = "listing a new connection's tools"
			added.again = func(problem string) {
				h.renderConnection(w, r, c.ID, "The connection was added, but its tools could not be listed. "+problem)
			}
		}
	}
	h.settle(w, r, err, added)
}

// toolRow is a tool as a connection's page lists it.
type toolRow struct {
	ID          int64
	Name, Title string
	// Description is the start of the server's description.
	Description string
	ReadOnly    bool
	Hash        string
	// Mode is the select that sets the tool's mode.
	Mode    selectField
	Changed bool
	Missing bool
	// Unusable says why the tool cannot be offered, or is empty.
	Unusable string
}

func toolRowOf(t gateway.Tool) toolRow {
	id := strconv.FormatInt(t.ID, 10)
	return toolRow{
		ID: t.ID, Name: t.Name, Title: t.Title, Description: short(t.Description, descriptionShown), ReadOnly: t.ReadOnly,
		Hash: t.Hash, Changed: t.Changed() && !t.Missing(), Missing: t.Missing(), Unusable: t.Unusable(),
		Mode: selectField{
			ID: modeField + id, Name: modeField + id, Label: "Mode of " + t.Name, LabelHidden: true,
			Options: options(t.Mode, gateway.ModeHidden, "hidden", gateway.ModeDirect, "direct"),
		},
	}
}

// The modes form posts, for each tool, its mode and the hash of the
// definition its owner was shown, in fields named by the tool's id.
const (
	modeField = "mode-"
	hashField = "hash-"
)

// changedTool is a tool whose definition changed since its owner accepted
// it, with what changed.
type changedTool struct {
	ID         int64
	Name, Hash string
	// AcceptURL is where accepting the new definition is posted.
	AcceptURL string
	Diff      diffTable
}

type connectionData struct {
	C       connectionRow
	Tools   []toolRow
	Changed []changedTool
	Filter  filterForm
	Pager   pager
	// CanStore is false when the server has no key to seal a credential.
	CanStore bool
	// Auth is the select of the form that replaces the credential.
	Auth selectField
	// Return is the address of this page of the list, for the forms on it.
	Return string
}

var toolStates = []string{gateway.StateDirect, gateway.StateHidden, gateway.StateChanged, gateway.StateMissing}

// renderConnection shows one connection. A connection that is not the
// signed-in person's does not exist for them.
func (h *handler) renderConnection(w http.ResponseWriter, r *http.Request, id int64, problem string) {
	ctx, nsID := r.Context(), currentUser(r).NamespaceID
	c, err := h.opts.Gateway.Connection(ctx, nsID, id)
	if errors.Is(err, gateway.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		h.fail(w, "reading a connection failed", err)
		return
	}
	q := r.URL.Query()
	query, state := strings.TrimSpace(q.Get("q")), ""
	for _, s := range toolStates {
		if q.Get("state") == s {
			state = s
		}
	}
	tools, page, total, err := fetchPage(pageNumber(q.Get("page")), toolsPerPage, func(limit, offset int) ([]gateway.Tool, int, error) {
		return h.opts.Gateway.Tools(ctx, nsID, id, gateway.ToolFilter{Query: query, State: state, Limit: limit, Offset: offset})
	})
	if err != nil {
		h.fail(w, "listing tools failed", err)
		return
	}
	changed, _, err := h.opts.Gateway.Tools(ctx, nsID, id, gateway.ToolFilter{State: gateway.StateChanged, Limit: changedShown})
	if err != nil {
		h.fail(w, "listing changed tools failed", err)
		return
	}

	row := connectionRowOf(c, h.opts.Gateway.Online(c))
	filter := url.Values{"q": {query}, "state": {state}}
	data := connectionData{
		C: row,
		Filter: filterForm{
			Action: row.URL, Label: "Name or description", Query: query, Filtered: query != "" || state != "",
			Select: selectField{Name: "state", Label: "Show", Options: options(state,
				"", "All", gateway.StateDirect, "Direct", gateway.StateHidden, "Hidden",
				gateway.StateChanged, "Changed", gateway.StateMissing, "Gone from the server")},
		},
		Pager:    newPager(row.URL, filter, page, toolsPerPage, total),
		CanStore: h.opts.Gateway.CanStoreCredentials(),
		Auth:     credentialField(c.AuthKind, ""),
		Return:   pageURL(row.URL, filter, page),
	}
	for _, t := range tools {
		data.Tools = append(data.Tools, toolRowOf(t))
	}
	for _, t := range changed {
		data.Changed = append(data.Changed, changedTool{
			ID: t.ID, Name: t.Name, Hash: t.Hash,
			AcceptURL: row.URL + "/tools/" + strconv.FormatInt(t.ID, 10) + "/accept",
			Diff: diffTable{Label: "What changed in " + t.Name, Lines: diffLines(
				definitionText(t.AcceptedTitle, t.AcceptedDescription, t.AcceptedSchema),
				definitionText(t.Title, t.Description, t.Schema))},
		})
	}
	v := h.userView(r, c.Name, connectionsPath)
	v.Crumb, v.Error = &crumb{Title: "Connections", URL: connectionsPath}, problem
	show(h, w, h.t.connection, v, data)
}

func (h *handler) serveConnection(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		http.NotFound(w, r)
		return
	}
	h.renderConnection(w, r, id, "")
}

// changeConnection runs one change to the connection in the address and
// answers: on with a notice, the connection's page again with what was
// wrong, or 404 for a connection that is not the signed-in person's.
func (h *handler) changeConnection(w http.ResponseWriter, r *http.Request, what, to string, n notice, apply func(nsID, id int64) error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	id, ok := pathID(r, "id")
	if !ok {
		http.NotFound(w, r)
		return
	}
	if to == "" {
		to = connectionURL(id)
	}
	h.settle(w, r, apply(currentUser(r).NamespaceID, id), change{
		what:  what,
		attrs: []any{"connection", id},
		again: func(problem string) { h.renderConnection(w, r, id, problem) },
		to:    to, notice: n,
	})
}

func (h *handler) postConnectionRefresh(w http.ResponseWriter, r *http.Request) {
	h.changeConnection(w, r, "connection refreshed", "", noticeRefreshed, func(nsID, id int64) error {
		_, err := h.opts.Gateway.Refresh(r.Context(), nsID, id)
		return err
	})
}

func (h *handler) postConnectionCredential(w http.ResponseWriter, r *http.Request) {
	h.changeConnection(w, r, "connection credential replaced", "", noticeCredentialSaved, func(nsID, id int64) error {
		return h.opts.Gateway.SetCredential(r.Context(), nsID, id, credentialOf(r))
	})
}

func (h *handler) postConnectionRemove(w http.ResponseWriter, r *http.Request) {
	h.changeConnection(w, r, "connection removed", connectionsPath, noticeConnectionRemoved, func(nsID, id int64) error {
		return h.opts.Gateway.RemoveConnection(r.Context(), nsID, id)
	})
}

func (h *handler) postToolAccept(w http.ResponseWriter, r *http.Request) {
	h.changeConnection(w, r, "tool definition accepted", "", noticeToolAccepted, func(nsID, id int64) error {
		toolID, ok := pathID(r, "tool")
		if !ok {
			return gateway.ErrNotFound
		}
		return h.opts.Gateway.Accept(r.Context(), nsID, id, gateway.Seen{ToolID: toolID, Hash: r.PostFormValue("hash")})
	})
}

// modeChanges reads the modes form: the mode of every tool on the page that
// was posted, each with the hash of the definition its owner was shown.
func modeChanges(form url.Values) []gateway.ModeChange {
	var changes []gateway.ModeChange
	for name, values := range form {
		id, isMode := strings.CutPrefix(name, modeField)
		toolID, err := strconv.ParseInt(id, 10, 64)
		if !isMode || err != nil || len(values) != 1 {
			continue
		}
		changes = append(changes, gateway.ModeChange{
			Seen: gateway.Seen{ToolID: toolID, Hash: form.Get(hashField + id)},
			Mode: values[0],
		})
	}
	return changes
}

// postConnectionModes saves the modes the form holds, and goes back to the
// page of the list the person was on.
func (h *handler) postConnectionModes(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	id, ok := pathID(r, "id")
	if !ok || r.ParseForm() != nil {
		http.NotFound(w, r)
		return
	}
	changed, stale, err := h.opts.Gateway.SetModes(r.Context(), currentUser(r).NamespaceID, id, modeChanges(r.PostForm))
	c := change{
		what:  "tool modes saved",
		attrs: []any{"connection", id, "changed", changed, "stale", stale},
		again: func(problem string) { h.renderConnection(w, r, id, problem) },
		to:    connectionURL(id), notice: noticeModesSaved,
	}
	if next := r.PostForm.Get("return"); strings.HasPrefix(next, c.to+"?") {
		c.to = auth.SafeNext(next)
	}
	if stale > 0 {
		c.notice = noticeModesStale
	}
	h.settle(w, r, err, c)
}

// short returns the start of s: at most n characters, on one line.
func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}
