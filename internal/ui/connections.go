package ui

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
)

// The pages where a person keeps their connections and says which tools
// their agents may call. Everything a connection's server says (a tool's
// name, title, description, and schema) is shown as text and nothing more.

// connectionsPath is where a namespace's connections are, below the
// namespace's own address.
const connectionsPath = "/connections"

const (
	// toolsPerPage is how many tools one page of a connection shows.
	toolsPerPage = 50
	// descriptionShown is how much of a tool's description the list shows.
	descriptionShown = 240
)

// mountConnections registers the pages of a namespace's connections on a
// router that already requires a browser session. A connection is addressed
// by its name, which cannot change, as the API addresses it.
func (h *handler) mountConnections(r chi.Router) {
	list, one := namespacePattern+connectionsPath, namespacePattern+connectionsPath+"/{connection}"
	r.Get(list, h.serveConnections)
	r.Post(list, h.postConnection)
	r.Get(one, h.serveConnection)
	r.Post(one+"/refresh", h.postConnectionRefresh)
	r.Post(one+"/credential", h.postConnectionCredential)
	r.Post(one+"/remove", h.postConnectionRemove)
	r.Post(one+"/publish", h.postPublish)
	r.Post(one+"/unpublish", h.postUnpublish)
	r.Post(one+setupPath, h.postConnectionSetup)
	r.Get(one+setupPath+"/image/{item}", h.serveSetupImage)
	r.Get(one+"/tools/{tool}", h.serveTool)
	r.Post(one+"/tools/{tool}/accept", h.postToolAccept)
}

// setupPath is where a hosted connection's account is set up, below the
// connection's own address.
const setupPath = "/setup"

// connectionsURL is the address of a namespace's connections.
func connectionsURL(namespace string) string { return namespaceURL(namespace) + connectionsPath }

// connectionURL is the address of one connection.
func connectionURL(namespace, name string) string {
	return connectionsURL(namespace) + "/" + url.PathEscape(name)
}

// connectionRow is a connection as the pages show it.
type connectionRow struct {
	core.Connection
	URL string
	// State is "ready", "unreachable", "relay offline", or "not listed yet".
	State, StateClass string
	Listed            string
	// Credential says how the credential is sent, never what it is.
	Credential string
	// Relayed says the server is on its owner's machine, behind a relay,
	// and Offline that the relay is not connected just now.
	Relayed, Offline bool
	// Hosted says the tools come from an account on a connector service.
	Hosted bool
	// Host is the host of the server's address, for a list, where the
	// whole address is too much.
	Host string
	// RemoveText is what removing the connection will do.
	RemoveText string
	// Source names the published connection one was added from,
	// @PUBLISHER/NAME, and SourceURL is its public page. PublicURL is the
	// public page of one its owner published.
	Source, SourceURL, PublicURL string
}

// connectionRowOf describes a connection and whether it can be used right
// now, which only a relay connection can fail.
func connectionRowOf(namespace string, state core.ConnectionState) connectionRow {
	c, online := state.Connection, state.Online
	row := connectionRow{
		Connection: c, URL: connectionURL(namespace, c.Name), State: "not listed yet", Listed: "never", Credential: "none",
		Relayed:    c.Kind == core.KindRelay,
		Hosted:     c.Kind == core.KindHosted,
		RemoveText: "Its tools disappear from your agents at once, and its credential is deleted. This cannot be undone.",
	}
	switch {
	case row.Relayed:
		row.RemoveText = "Its tools disappear from your agents at once. Nothing on your machine changes, and the relay will offer the server again."
	case c.Shared():
		row.Source, row.SourceURL = "@"+c.Publisher+"/"+c.SourceName, publishedURL(c.Publisher, c.SourceName)
		row.RemoveText = "Its tools disappear from your agents at once. The connection stays published, and can be added again."
	case row.Hosted:
		row.RemoveText = "Its tools disappear from your agents at once. The service behind it is told to sign the account out and to erase what it holds for you. This cannot be undone."
	}
	if at, err := url.Parse(c.Address); err == nil {
		row.Host = at.Host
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
	if c.Paused {
		row.State, row.StateClass = "publishing turned off", ""
	}
	if c.Published() {
		row.PublicURL = publishedURL(namespace, c.Name)
	}
	switch c.AuthKind {
	case core.AuthBearer:
		row.Credential = "a bearer token"
	case core.AuthHeader:
		row.Credential = "the header " + c.AuthHeader
	}
	return row
}

// credentialField is the select that says how a credential is sent.
func credentialField(kind, hint string) selectField {
	if kind == "" {
		kind = core.AuthNone
	}
	return selectField{Name: "auth", Label: "Credential", Hint: hint, Options: options(kind,
		core.AuthNone, "None", core.AuthBearer, "A bearer token", core.AuthHeader, "A value in a header")}
}

// credentialOf reads a credential from a posted form.
func credentialOf(r *http.Request) core.Credential {
	return core.Credential{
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
	// Refused is true when the form was posted and refused: the page
	// then shows it again, open, with why.
	Refused bool
}

// connectorRow is a connector service a person may add a hosted connection
// to: the connection that uses it, or the dialog that adds one. Its title,
// summary and warning are the service's own text.
type connectorRow struct {
	Name, Title, Summary, Warning string
	Features                      []string
	Unreachable                   bool
	// DialogID is the id of the dialog that adds it, and Field the
	// arguments of the field that names the connection.
	DialogID string
	Field    map[string]any
}

// noWarning is what the dialog says for a connector whose service gives no
// warning of its own.
const noWarning = "This adds a connection to a service this server's operator runs. You set up your account on the connection's page, and its tools are offered to no agent until you include it in a rack."

// connectionGroup is the connections of a list that are alike in whether
// they can be used now.
type connectionGroup struct {
	Title string
	Rows  []connectionRow
}

type connectionsData struct {
	// URL is the page's own address, which its forms post to, and
	// RelaysURL where the namespace's relays are listed.
	URL, RelaysURL string
	// Filter narrows the list by what is typed and, with its tabs, by
	// where a connection's server is.
	Filter filterForm
	// Groups are the connections shown: those that are ready, then those
	// that are not. Shown counts them, and Total is how many there are.
	Groups       []connectionGroup
	Shown, Total int
	// Available are the hosted services the person may add and has not.
	Available []connectorRow
	Form      connectionForm
	// CanStore is false when the server has no key to seal a credential.
	CanStore bool
	// PublicURL lists what people published, when they may.
	PublicURL string
}

// connectionsPart is the id of the list of connections.
const connectionsPart = "connections"

// The kinds a list of connections is narrowed to: where the server is. A
// custom connection is to a server at an address the person typed.
const (
	kindCustom = "custom"
	kindRelay  = "relay"
	kindHosted = "hosted"
	kindShared = "shared"
)

// kindOf says which of the kinds a connection is.
func kindOf(row connectionRow) string {
	switch {
	case row.Relayed:
		return kindRelay
	case row.Hosted:
		return kindHosted
	case row.Shared():
		return kindShared
	}
	return kindCustom
}

// has reports whether any of the texts contains what was typed, in any
// case. Nothing typed is in everything.
func has(typed string, texts ...string) bool {
	typed = strings.ToLower(typed)
	for _, text := range texts {
		if strings.Contains(strings.ToLower(text), typed) {
			return true
		}
	}
	return false
}

// renderConnections shows a namespace's connections. The namespace is the
// one the core answers with: a name the person may not open is not found.
//
// The list is narrowed here, from what the namespace holds: a namespace has
// few connections, and narrowing reads nothing more.
func (h *handler) renderConnections(w http.ResponseWriter, r *http.Request, namespace string, form connectionForm, problem string) {
	ns, err := h.core.Namespace(r.Context(), actor(r), namespace)
	if !h.answer(w, r, "reading the namespace failed", err) {
		return
	}
	name := ns.Namespace.Name
	here := connectionsURL(name)
	query, kind := strings.TrimSpace(r.URL.Query().Get("q")), r.URL.Query().Get("kind")
	if !slices.Contains([]string{kindCustom, kindRelay, kindHosted, kindShared}, kind) {
		kind = ""
	}
	data := connectionsData{
		URL: here, RelaysURL: relaysURL(name), Form: form, CanStore: ns.CanStoreCredentials, Total: len(ns.Connections),
		Filter: filterForm{
			Action: here, Label: "Name or server", Query: query, Filtered: query != "" || kind != "", Target: connectionsPart,
			Tabs: tabsOf("Where the server is", connectionsPart, here, url.Values{"q": {query}}, "kind", kind,
				"", "All", kindCustom, "Custom", kindRelay, "Relay", kindHosted, "Hosted", kindShared, "Shared"),
		},
	}
	if kind != "" {
		data.Filter.Keep = []kept{{Name: "kind", Value: kind}}
	}
	if ns.Publishing {
		data.PublicURL = publicPath
	}
	ready, not := connectionGroup{Title: "Ready"}, connectionGroup{Title: "Not ready"}
	for _, c := range ns.Connections {
		row := connectionRowOf(name, c)
		if kind != "" && kind != kindOf(row) || !has(query, row.Name, row.Address, row.RelayName, row.RelayServer, row.Connector, row.Source) {
			continue
		}
		data.Shown++
		if row.StateClass == "ok" {
			ready.Rows = append(ready.Rows, row)
		} else {
			not.Rows = append(not.Rows, row)
		}
	}
	for _, g := range []connectionGroup{ready, not} {
		if len(g.Rows) > 0 {
			data.Groups = append(data.Groups, g)
		}
	}
	for _, o := range ns.Connectors {
		if o.ConnectionID != 0 || kind != "" && kind != kindHosted || !has(query, o.Name, o.Title) {
			continue
		}
		row := connectorRow{
			Name: o.Name, Title: o.Title, Summary: o.Summary, Warning: cmp.Or(o.Warning, noWarning), Unreachable: o.Unreachable,
			DialogID: "add-connector-" + o.Name,
			Field: map[string]any{
				"ID": "name-connector-" + o.Name, "Name": "name", "Label": "Name for the connection", "Value": o.Name,
				"Autocomplete": "off", "Capitalize": "none", "MaxLength": 32, "Required": true,
				"Hint": "It starts the name of every tool, and cannot be changed later.",
			},
		}
		for _, f := range o.Features {
			row.Features = append(row.Features, f.Title)
		}
		data.Available = append(data.Available, row)
	}
	v := h.userView(r, "Connections", name, data.URL)
	v.Error = problem
	show(h, w, h.t.connections, v, data)
}

// authHint is the hint under the select that says how the new connection
// signs in.
const authHint = "How toolrack signs in to the server. Leave the two fields below empty for none."

func (h *handler) serveConnections(w http.ResponseWriter, r *http.Request) {
	h.renderConnections(w, r, namespaceIn(r), connectionForm{Auth: credentialField("", authHint)}, "")
}

// postConnection adds a connection: to a server at an address, to a
// connector when the form names one, or, when it names a relay, to a
// server one of the person's relays offers. A relay offers, and only its
// person adds.
func (h *handler) postConnection(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace := namespaceIn(r)
	if published := r.PostFormValue("published"); published != "" {
		h.postPublished(w, r, namespace, published)
		return
	}
	if connector := r.PostFormValue("connector"); connector != "" {
		added, err := h.core.AddHostedConnection(r.Context(), actor(r), namespace, strings.TrimSpace(r.PostFormValue("name")), connector)
		c := added.Connection
		h.settle(w, r, err, change{
			what:  "connection added",
			attrs: []any{"namespace", namespace, "connection", c.Name, "connector", connector},
			again: func(problem string) {
				h.renderConnections(w, r, namespace, connectionForm{Auth: credentialField("", authHint)}, problem)
			},
			to: connectionURL(namespace, c.Name), notice: noticeHostedAdded,
		})
		return
	}
	if relay := r.PostFormValue("relay"); relay != "" {
		added, err := h.core.AddRelayConnection(r.Context(), actor(r), namespace,
			strings.TrimSpace(r.PostFormValue("name")), relay, r.PostFormValue("server"))
		// The form is on the relay's page, which is where a refusal is shown.
		h.added(w, r, namespace, added, err, func(problem string) { h.renderRelay(w, r, namespace, relay, problem) })
		return
	}
	credential := credentialOf(r)
	form := connectionForm{
		Name:    strings.TrimSpace(r.PostFormValue("name")),
		Address: strings.TrimSpace(r.PostFormValue("address")),
		Header:  credential.Header,
		Auth:    credentialField(credential.Kind, authHint),
	}
	added, err := h.core.AddConnection(r.Context(), actor(r), namespace, core.NewConnection{
		Name: form.Name, Address: form.Address, Credential: credential,
	})
	h.added(w, r, namespace, added, err, func(problem string) {
		form.Refused = true
		h.renderConnections(w, r, namespace, form, problem)
	})
}

// added answers a posted new connection: on to its page with its tools
// listed, or again, the page its form is on, with what was wrong.
func (h *handler) added(w http.ResponseWriter, r *http.Request, namespace string, added core.Added, err error, again func(problem string)) {
	c := added.Connection
	answer := change{
		what:  "connection added",
		attrs: []any{"namespace", namespace, "connection", c.Name},
		again: again,
		to:    connectionURL(namespace, c.Name), notice: noticeConnectionAdded,
	}
	if err == nil && added.ListErr != nil {
		// The connection stays, and its page says what went wrong.
		err = added.ListErr
		answer.what = "listing a new connection's tools"
		answer.again = func(problem string) {
			h.renderConnection(w, r, namespace, c.Name, "The connection was added, but its tools could not be listed. "+problem)
		}
	}
	h.settle(w, r, err, answer)
}

// listedTool is a tool as its connection's page lists it. What mode it
// has is a rack's to say, on the rack's pages.
type listedTool struct {
	Name, Title string
	// Description is the start of the server's description.
	Description string
	ReadOnly    bool
	Changed     bool
	Missing     bool
	// Unusable says why the tool cannot be offered, or is empty.
	Unusable string
	// Off says the tool belongs to a part of its connector that is not
	// turned on for the person: no agent of theirs is offered it, whatever
	// its mode.
	Off bool
	// More opens everything the server says about the tool.
	More more
}

func listedToolOf(t core.Tool, allowed core.Access, namespace string) listedTool {
	return listedTool{
		More: moreOf(namespace, t.Connection, t.ID),
		Off:  t.Connector != "" && !allowed.Allows(t.Feature),
		Name: t.Name, Title: t.Title, Description: short(t.Description, descriptionShown), ReadOnly: t.ReadOnly,
		Changed: t.Changed() && !t.Missing(), Missing: t.Missing(), Unusable: t.Unusable(),
	}
}

// inRack is a rack on a connection's page: whether it includes the
// connection, and where its tools are set there.
type inRack struct {
	Name string
	// URL is the connection's page in the rack when the rack includes it,
	// and the rack's own page, where it is included, when it does not.
	URL string
	// Start is the connection's starting mode in the rack, or empty when
	// the rack does not include it.
	Start string
}

// changedTool is a tool whose definition changed since its owner accepted
// it, with what changed.
type changedTool struct {
	ID         int64
	Name, Hash string
	// AcceptURL is where accepting the new definition is posted.
	AcceptURL string
	Diff      diffTable
}

// hostedAccount is a hosted connection's account as its page shows it. Every
// string but StateLabel and Own is the connector service's own text.
type hostedAccount struct {
	State, StateLabel, StateClass string
	// Own is what toolrack itself says about the state, when the service
	// was not asked or did not answer.
	Own     string
	Message string
	Show    []shownItem
	// Form is what the service asks for, with Fields the arguments of each
	// field, or nil.
	Form    *core.SetupForm
	Fields  []map[string]any
	Actions []accountAction
	// URL is where a step is posted. Refresh is how soon, in seconds, the
	// unit asks again by itself, or zero.
	URL     string
	Refresh int
}

// shownItem is one thing a setup shows. ImageURL is where its picture is
// served, for an image.
type shownItem struct {
	Kind, Label, Text, ImageURL string
}

// accountAction is something the person can press. Confirm holds the
// dialog's arguments, for an action that asks first.
type accountAction struct {
	core.SetupAction
	Confirm map[string]any
}

// fieldPrefix starts the name of a posted field of a setup's form, so that
// no field the service names collides with the form's own.
const fieldPrefix = "field-"

// unlistedRefresh is how soon the account's unit asks again while its
// tools are being listed for the first time.
const unlistedRefresh = 2

// hostedAccountOf describes a hosted connection's account for its page.
func hostedAccountOf(row connectionRow, setup core.Setup, csrf string) *hostedAccount {
	a := &hostedAccount{State: setup.State, Message: setup.Message, Form: setup.Form, URL: row.URL + setupPath, Refresh: setup.RefreshSeconds}
	switch setup.State {
	case core.SetupNeeded:
		a.StateLabel, a.StateClass = "needs setting up", "warn"
	case core.SetupWaiting:
		a.StateLabel = "waiting"
	case core.SetupReady:
		a.StateLabel, a.StateClass = "ready", "ok"
		if row.ListedAt == nil {
			// The tools are being listed. The unit asks until they are.
			a.Refresh = unlistedRefresh
		}
	case core.SetupOff:
		a.StateLabel = "turned off"
		a.Own = "This hosted service is not turned on for you, so none of its tools are offered to your agents. Ask the administrator of this server. You can still remove the connection."
	case core.SetupUnreachable:
		a.StateLabel, a.StateClass = "unreachable", "err"
		a.Own = "The service behind this connection did not answer. Calls to its tools fail until it does. Load the page again in a moment."
	default:
		a.StateLabel, a.StateClass = "failed", "err"
	}
	for i, it := range setup.Show {
		item := shownItem{Kind: it.Kind, Label: it.Label, Text: it.Text}
		if it.Kind == core.ShowImage {
			// The address changes with the picture, so a new one is fetched.
			sum := sha256.Sum256(it.Image)
			item.ImageURL = row.URL + setupPath + "/image/" + strconv.Itoa(i) + "?v=" + hex.EncodeToString(sum[:6])
		}
		a.Show = append(a.Show, item)
	}
	if f := setup.Form; f != nil {
		for _, field := range f.Fields {
			a.Fields = append(a.Fields, map[string]any{
				"ID": "setup-" + field.Name, "Name": fieldPrefix + field.Name, "Label": field.Label, "Type": field.Kind,
				"Hint": field.Hint, "Required": field.Required, "Autocomplete": "off", "MaxLength": 256,
			})
		}
	}
	for _, act := range setup.Actions {
		action := accountAction{SetupAction: act}
		if act.Confirm != "" {
			action.Confirm = map[string]any{
				"ID": "setup-" + act.Name, "Open": act.Label, "Title": act.Label + "?", "Text": act.Confirm,
				"Action": a.URL, "CSRF": csrf, "Name": "action", "Value": act.Name, "Submit": act.Label, "Danger": act.Danger,
			}
			if act.Danger {
				action.Confirm["Class"] = "button quiet danger"
			}
		}
		a.Actions = append(a.Actions, action)
	}
	return a
}

type connectionData struct {
	C connectionRow
	// Account is a hosted connection's account, and nil for any other.
	Account *hostedAccount
	Tools   []listedTool
	Changed []changedTool
	Filter  filterForm
	Pager   pager
	// CanStore is false when the server has no key to seal a credential.
	CanStore bool
	// Auth is the select of the form that replaces the credential.
	Auth selectField
	// Racks are the namespace's racks, each with whether it includes the
	// connection. Here is the page's own address.
	Racks []inRack
	Here  string
	// Publication is how the connection is published, or nil for one that
	// cannot be.
	Publication *publication
}

// publication is a connection's publication as its owner is shown it.
type publication struct {
	// On is whether an administrator lets people publish.
	On bool
	// Warning is what publishing does, said before it is done. Stop is
	// what stopping does.
	Warning, Stop string
	// At is when it was published, and Added how many namespaces added
	// it, in words.
	At, Added string
	// Field is the description, to write or to change.
	Field map[string]any
}

// publicationOf describes a connection's publication to its owner.
func publicationOf(c core.Connection) *publication {
	p := &publication{
		On: c.PublishingOn,
		Warning: "Anybody, signed in or not, can read its name, your username, the description below, and what its tools are, but never its address or its credential. " +
			"Anybody with an account on this server can add it and call every one of its tools as you, with your credential. Your Calls page shows who called what.",
		Stop: "It is taken from the list, and everybody who added it loses it at once.",
		Field: map[string]any{
			"ID": "f-description", "Name": "description", "Label": "What it is for", "Value": c.Description,
			"Rows": 3, "MaxLength": core.MaxDescription, "Prose": true, "Required": true,
			"Hint": "Plain words, shown to everybody. At most 500 characters.",
		},
	}
	if c.Kind == core.KindRelay {
		p.Warning = "Anybody, signed in or not, can read its name, your username, the description below, and what its tools are, but never where the server is. " +
			"Anybody with an account on this server can add it and call every one of its tools on your machine, as you. Your Calls page shows who called what."
	}
	if c.PublishedAt != nil {
		p.At = c.PublishedAt.UTC().Format(timeLayout)
	}
	p.Added = strconv.Itoa(c.Added) + " namespaces"
	switch {
	case c.Added == 1:
		p.Added = "1 namespace"
		p.Stop = "It is taken from the list, and the one namespace that added it loses it at once."
	case c.Added > 1:
		p.Stop = "It is taken from the list, and the " + p.Added + " that added it lose it at once."
	}
	return p
}

// accountPart is the id of a hosted connection's account, which asks again
// by itself while its setup is waiting.
const accountPart = "account"

var toolStates = []string{core.StateChanged, core.StateMissing}

// renderConnection shows one connection. A connection that is not in the
// namespace, or in a namespace the person may not open, does not exist for
// them.
func (h *handler) renderConnection(w http.ResponseWriter, r *http.Request, namespace, name, problem string) {
	ctx := r.Context()
	q := r.URL.Query()
	query, state := strings.TrimSpace(q.Get("q")), ""
	for _, s := range toolStates {
		if q.Get("state") == s {
			state = s
		}
	}
	// One call per page tried: the connection comes with its tools.
	var view core.ConnectionView
	tools, page, total, err := fetchPage(pageNumber(q.Get("page")), toolsPerPage, func(limit, offset int) ([]core.Tool, int, error) {
		var err error
		view, err = h.core.Connection(ctx, actor(r), namespace, core.ByName(name), "", core.ToolFilter{Query: query, State: state, Limit: limit, Offset: offset})
		return view.Tools, view.Total, err
	})
	if !h.answer(w, r, "reading a connection failed", err) {
		return
	}
	c := view.Connection.Connection

	row := connectionRowOf(namespace, view.Connection)
	filter := url.Values{"q": {query}, "state": {state}}
	data := connectionData{
		C: row, Here: row.URL,
		Filter: filterForm{
			Action: row.URL, Label: "Name or description", Query: query, Filtered: query != "" || state != "", Target: toolsPart,
			Select: selectField{Name: "state", Label: "Show", Options: options(state,
				"", "All", core.StateChanged, "Changed", core.StateMissing, "Gone from the server")},
		},
		Pager:    newPager(row.URL, filter, page, toolsPerPage, total),
		CanStore: view.CanStoreCredentials,
		Auth:     credentialField(c.AuthKind, ""),
	}
	if view.Publishable {
		data.Publication = publicationOf(c)
	}
	data.Pager.Target = toolsPart
	for _, rack := range view.Racks {
		in := inRack{Name: rack.Name, URL: rackURL(namespace, rack.Name), Start: modeLabels[view.In[rack.ID]]}
		if in.Start != "" {
			in.URL = connectionInRackURL(namespace, c.Name, rack.Name)
		}
		data.Racks = append(data.Racks, in)
	}
	for _, t := range tools {
		data.Tools = append(data.Tools, listedToolOf(t, view.Allowed, namespace))
	}
	for _, t := range view.Changed {
		data.Changed = append(data.Changed, changedTool{
			ID: t.ID, Name: t.Name, Hash: t.Hash,
			AcceptURL: row.URL + "/tools/" + strconv.FormatInt(t.ID, 10) + "/accept",
			Diff: diffTable{Label: "What changed in " + t.Name, Lines: diffLines(
				definitionText(t.AcceptedTitle, t.AcceptedDescription, t.AcceptedSchema),
				definitionText(t.Title, t.Description, t.Schema))},
		})
	}
	v := h.userView(r, c.Name, namespace, connectionsURL(namespace))
	v.Crumb, v.Error = &crumb{Title: "Connections", URL: connectionsURL(namespace)}, problem
	if view.Setup != nil {
		data.Account = hostedAccountOf(row, *view.Setup, v.CSRF)
		if v.part.target == accountPart && r.Method == http.MethodGet && data.Account.Refresh == 0 && view.Setup.State == core.SetupReady {
			// The unit asked by itself and the wait is over: the whole page
			// is loaded, so the tools that were just listed are on it.
			w.Header().Set("HX-Refresh", "true")
		}
	}
	// Shown too as the answer to adding it, from the list's address.
	v.address = row.URL
	show(h, w, h.t.connection, v, data)
}

func (h *handler) serveConnection(w http.ResponseWriter, r *http.Request) {
	h.renderConnection(w, r, namespaceIn(r), connectionIn(r), "")
}

// connectionIn is the connection's name in the request's address.
func connectionIn(r *http.Request) string { return chi.URLParam(r, "connection") }

// changeConnection runs one change to the connection in the address and
// answers: on with a notice, the connection's page again with what was
// wrong, or 404 for a connection the person cannot see. An empty to is the
// connection's own page.
func (h *handler) changeConnection(w http.ResponseWriter, r *http.Request, what, to string, n notice, apply func(namespace string, c core.ConnectionRef) error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, name := namespaceIn(r), connectionIn(r)
	if to == "" {
		to = connectionURL(namespace, name)
	}
	h.settle(w, r, apply(namespace, core.ByName(name)), change{
		what:  what,
		attrs: []any{"namespace", namespace, "connection", name},
		again: func(problem string) { h.renderConnection(w, r, namespace, name, problem) },
		to:    to, notice: n,
	})
}

func (h *handler) postConnectionRefresh(w http.ResponseWriter, r *http.Request) {
	h.changeConnection(w, r, "connection refreshed", "", noticeRefreshed, func(namespace string, c core.ConnectionRef) error {
		_, err := h.core.RefreshConnection(r.Context(), actor(r), namespace, c)
		return err
	})
}

func (h *handler) postConnectionCredential(w http.ResponseWriter, r *http.Request) {
	h.changeConnection(w, r, "connection credential replaced", "", noticeCredentialSaved, func(namespace string, c core.ConnectionRef) error {
		return h.core.SetCredential(r.Context(), actor(r), namespace, c, credentialOf(r))
	})
}

func (h *handler) postConnectionRemove(w http.ResponseWriter, r *http.Request) {
	h.changeConnection(w, r, "connection removed", connectionsURL(namespaceIn(r)), noticeConnectionRemoved, func(namespace string, c core.ConnectionRef) error {
		return h.core.RemoveConnection(r.Context(), actor(r), namespace, c)
	})
}

// postConnectionSetup takes one step of a hosted connection's setup: the
// action a button or the form names, with the form's fields.
func (h *handler) postConnectionSetup(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, name := namespaceIn(r), connectionIn(r)
	if r.ParseForm() != nil {
		http.NotFound(w, r)
		return
	}
	fields := map[string]string{}
	for key, values := range r.PostForm {
		if field, ok := strings.CutPrefix(key, fieldPrefix); ok && len(values) == 1 {
			fields[field] = values[0]
		}
	}
	action := r.PostForm.Get("action")
	_, err := h.core.SetUpConnection(r.Context(), actor(r), namespace, core.ByName(name), action, fields)
	// What the step led to is on the page, in the service's words: there
	// is no notice to add.
	if err == nil {
		h.log.Info("connection set up", "by", actor(r).Person.Username, "namespace", namespace, "connection", name)
		seeOther(w, r, connectionURL(namespace, name)+"#"+accountPart)
		return
	}
	h.settle(w, r, err, change{
		what:  "connection set up",
		again: func(problem string) { h.renderConnection(w, r, namespace, name, problem) },
	})
}

// serveSetupImage serves one picture of a hosted connection's setup: a PNG
// its service sent, which was checked to be one when it was read. It is
// read again here, so what is served is what the setup shows now.
func (h *handler) serveSetupImage(w http.ResponseWriter, r *http.Request) {
	setup, err := h.core.ConnectionSetup(r.Context(), actor(r), namespaceIn(r), core.ByName(connectionIn(r)))
	if !h.answer(w, r, "reading a connection's setup failed", err) {
		return
	}
	i, err := strconv.Atoi(chi.URLParam(r, "item"))
	if err != nil || i < 0 || i >= len(setup.Show) || setup.Show[i].Kind != core.ShowImage {
		http.NotFound(w, r)
		return
	}
	// It may be a code that signs something in: nothing keeps it.
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	_, _ = w.Write(setup.Show[i].Image)
}

func (h *handler) postToolAccept(w http.ResponseWriter, r *http.Request) {
	h.changeConnection(w, r, "tool definition accepted", "", noticeToolAccepted, func(namespace string, c core.ConnectionRef) error {
		toolID, ok := pathID(r, "tool")
		if !ok {
			return core.ErrNotFound
		}
		_, err := h.core.ChangeTools(r.Context(), actor(r), namespace, c, core.ToolChanges{
			Accept: []core.Seen{{ToolID: toolID, Hash: r.PostFormValue("hash")}},
		})
		return err
	})
}

// short returns the start of s: at most n characters, on one line.
func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}
