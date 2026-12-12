package ui

import (
	"cmp"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
)

// The pages where a person keeps their racks. A rack is a named set of
// tools; an agent is served one rack and sees the tools that are direct in
// it. A rack is composed here: a connection is included with a starting
// mode, and each of its tools is set on the connection's page in the rack.

const racksPath = "/racks"

func (h *handler) mountRacks(r chi.Router) {
	list, one := namespacePattern+racksPath, namespacePattern+racksPath+"/{rack}"
	r.Get(list, h.serveRacks)
	r.Post(list, h.postRack)
	r.Get(one, h.serveRack)
	r.Post(one+"/remove", h.postRackRemove)
	in := one + connectionsPath
	r.Post(in, h.postRackInclude)
	r.Get(in+"/{connection}", h.serveRackConnection)
	r.Post(in+"/{connection}/start", h.postRackStart)
	r.Post(in+"/{connection}/tools/{tool}/mode", h.postToolMode)
	r.Get(in+"/{connection}/tools/{tool}/rule", h.serveRule)
	r.Post(in+"/{connection}/tools/{tool}/rule/edit", h.postRuleEdit)
	r.Post(in+"/{connection}/tools/{tool}/rule/tidy", h.postRuleTidy)
	r.Post(in+"/{connection}/tools/{tool}/rule/discard", h.postRuleDiscard)
	r.Post(in+"/{connection}/tools/{tool}/rule/submit", h.postRuleSubmit)
	r.Post(in+"/{connection}/raise", h.postRackRaise)
	r.Post(in+"/{connection}/lower", h.postRackLower)
	r.Post(in+"/{connection}/remove", h.postRackExclude)
}

// racksURL is the address of a namespace's racks.
func racksURL(namespace string) string { return namespaceURL(namespace) + racksPath }

// rackURL is the address of one rack's page.
func rackURL(namespace, rack string) string {
	return racksURL(namespace) + "/" + url.PathEscape(rack)
}

// rackAddress is a rack as a person writes it and a harness names it.
func rackAddress(namespace, rack string) string { return "@" + namespace + "/" + rack }

// connectionInRackURL is the address of the page of a connection in a
// rack, where its tools' modes there are set.
func connectionInRackURL(namespace, connection, rack string) string {
	return rackURL(namespace, cmp.Or(rack, core.DefaultRack)) + connectionsPath + "/" + url.PathEscape(connection)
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
	// Name is what was typed for a new rack that was refused, and Refused
	// that it was: the page then shows the form again, open, with why.
	Name    string
	Refused bool
	// Runs is false for a plain member of a shared namespace, who sees
	// the racks' names and addresses and changes nothing.
	Runs bool
}

// renderRacks shows a namespace's racks. name is what the form held when it
// was refused, and problem why.
func (h *handler) renderRacks(w http.ResponseWriter, r *http.Request, namespace, name, problem string) {
	view, err := h.core.Racks(r.Context(), actor(r), namespace)
	if !h.answer(w, r, "listing racks failed", err) {
		return
	}
	ns := view.Namespace.Name
	data := racksData{URL: racksURL(ns), Name: name, Refused: problem != "", Runs: view.Namespace.Runs()}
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

// modeLabels are the words for a mode on a page.
var modeLabels = map[string]string{core.ModeOff: "off", core.ModeDirect: "direct", core.ModeDraft: "draft", core.ModeCustom: "custom"}

// modeChoices are the modes a connection can start at, as the pairs
// options takes.
var modeChoices = []string{core.ModeOff, "off", core.ModeDirect, "direct", core.ModeDraft, "draft"}

// startField is the select of a connection's starting mode in a rack, on
// the form that includes it.
func startField(id, selected string) selectField {
	return selectField{
		ID: id, Name: "mode", Label: "Starting mode",
		Hint:    "The mode every tool of the connection has in this rack until you set the tool itself.",
		Options: options(selected, modeChoices...),
	}
}

// modeIcons names the picture of each mode's button.
var modeIcons = map[string]string{
	core.ModeInherit: "auto", core.ModeDirect: "direct", core.ModeDraft: "draft", core.ModeCustom: "custom", core.ModeOff: "off",
}

// signal makes buttons the buttons of modes: each shows its mode's
// picture, and the two modes that have a color get their class.
func signal(buttons []chosen) []chosen {
	for i := range buttons {
		v := buttons[i].Value
		buttons[i].Icon = modeIcons[v]
		if v == core.ModeDirect || v == core.ModeDraft {
			buttons[i].Class = v
		}
	}
	return buttons
}

// startChoice is the buttons that set a connection's starting mode in a
// rack, at the address here.
func startChoice(here, pressed string) choice {
	return choice{
		Action: here + "/start", Label: "Starting mode", Name: "mode",
		Options: signal(press("start", pressed, core.ModeDirect, "Direct", core.ModeDraft, "Draft", core.ModeOff, "Off")),
	}
}

// openParam names, in the address of a rack's page, the connection that
// is open on it.
const openParam = "open"

// rackOpenURL is the address of a rack's page with one of its connections
// open.
func rackOpenURL(namespace, rack, connection string) string {
	return rackURL(namespace, rack) + "?" + url.Values{openParam: {connection}}.Encode()
}

// rackPart is the id of everything on a rack's page that a change to one
// of its tools can change: what the rack offers, each connection's counts,
// the open connection's tools and what is raised.
const rackPart = "rack"

// rackConnection is a connection a rack includes, on the rack's page.
type rackConnection struct {
	Name string
	// Open says the connection is open on the page. URL is where pressing
	// its row leads: the page with it open, or with none open when it is.
	Open bool
	URL  string
	// Start is the connection's starting mode in the rack.
	Start string
	// Direct and Draft are how many of its tools an agent served the rack
	// sees in each mode, of Tools the server has. Late is how many the
	// server added since the starting mode was set.
	Direct, Draft, Custom, Tools, Late int
}

type rackData struct {
	R           rackRow
	Connections []rackConnection
	// Include is the form that includes a connection: IncludeURL is where
	// it posts, Others the select of the namespace's connections the rack
	// does not have, and Start the select of the starting mode. Others has
	// no options when there is none to include.
	IncludeURL    string
	Others, Start selectField
	// ConnectionsURL is where a connection is added, AccountURL where a
	// token is made, and Command what starts an agent on the rack.
	ConnectionsURL, AccountURL, Command string
	// AgentAddress is where an agent reaches the server over HTTP.
	AgentAddress string
	// Raises are the tools raised in the rack now.
	Raises []raiseRow
	// Refused says the form that includes a connection was refused: the
	// page then shows it again, open, with why.
	Refused bool
	// Open is the connection that is open on the page, as the rack has
	// it, or nil when none is.
	Open *rackConnectionData
}

// raiseRow is a live raise on a rack's page.
type raiseRow struct {
	Tool, URL, Until, By string
}

// renderRack shows one rack. A rack that is not the namespace's, or is in a
// namespace the person may not open, does not exist for them.
//
// open names the connection that is open on the page, or is empty. Its
// tools are those the address's filter chooses.
//
// including says problem is why the form that includes a connection was
// refused, which the form's dialog then says.
func (h *handler) renderRack(w http.ResponseWriter, r *http.Request, namespace, name, open, problem string, including bool) {
	ctx := r.Context()
	query, state, asked := toolsAsked(r.URL.Query())
	var view core.RackView
	tools, page, total, err := fetchPage(asked, toolsPerPage, func(limit, offset int) ([]core.Tool, int, error) {
		var err error
		view, err = h.core.Rack(ctx, actor(r), namespace, name, open, core.ToolFilter{Query: query, State: state, Limit: limit, Offset: offset})
		if err != nil || view.Open == nil {
			return nil, 0, err
		}
		return view.Open.Tools, view.Open.Total, nil
	})
	if !h.answer(w, r, "reading a rack failed", err) {
		return
	}
	ns := view.Namespace.Name
	data := rackData{
		R:              rackRowOf(ns, view.Rack),
		IncludeURL:     rackURL(ns, view.Rack.Name) + connectionsPath,
		Others:         selectField{ID: "f-include", Name: "connection", Label: "Connection"},
		Start:          startField("f-include-mode", core.ModeOff),
		ConnectionsURL: connectionsURL(ns),
		AccountURL:     accountPath,
		Command:        "toolrack mcp --rack " + rackAddress(ns, view.Rack.Name),
		AgentAddress:   agentAddress(h.opts.BaseURL, r),
		Refused:        including && problem != "",
	}
	for _, c := range view.Connections {
		if !c.Included() {
			data.Others.Options = append(data.Others.Options, option{Value: c.Name, Label: c.Name})
			continue
		}
		row := rackConnection{
			Name: c.Name, URL: rackOpenURL(ns, view.Rack.Name, c.Name), Start: modeLabels[c.Start],
			Direct: c.Direct, Draft: c.Draft, Custom: c.Custom, Tools: c.Tools, Late: c.Late,
		}
		if view.Open != nil && c.ID == view.Open.Connection.ID {
			row.Open, row.URL = true, data.R.URL
		}
		data.Connections = append(data.Connections, row)
	}
	for _, raise := range view.Raises {
		data.Raises = append(data.Raises, raiseRow{
			Tool: raise.FullName, URL: rackOpenURL(ns, view.Rack.Name, raise.Connection),
			Until: raise.Until.UTC().Format(timeLayout), By: raise.GrantedBy,
		})
	}
	v := h.userView(r, view.Rack.Name, ns, racksURL(ns))
	v.Crumb, v.Error = &crumb{Title: "Racks", URL: racksURL(ns)}, problem
	v.address = data.R.URL
	if view.Open != nil {
		at := place{list: data.R.URL, keep: url.Values{openParam: {view.Open.Connection.Name}}, part: rackPart}
		in := inRackOf(*view.Open, tools, query, state, page, total, at)
		// A press on the open connection comes back to this page, with it
		// still open.
		in.Start.Keep = []kept{{Name: "return", Value: in.Return}}
		if v.part.asked && (v.part.target == toolsPart || v.part.target == rackPart) {
			// The part is shown alone, without the place above it where
			// the page says what was wrong.
			in.Problem = problem
		}
		data.Open = &in
		v.address = in.Return
	}
	show(h, w, h.t.rack, v, data)
}

// openIn is the connection a request's address asks a rack's page to open.
func openIn(r *http.Request) string { return r.URL.Query().Get(openParam) }

func (h *handler) serveRack(w http.ResponseWriter, r *http.Request) {
	h.renderRack(w, r, namespaceIn(r), rackIn(r), openIn(r), "", false)
}

// postRackRemove removes a rack, which ends the tokens made for it.
func (h *handler) postRackRemove(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, name := namespaceIn(r), rackIn(r)
	h.settle(w, r, h.core.RemoveRack(r.Context(), actor(r), namespace, name), change{
		what:  "rack removed",
		attrs: []any{"namespace", namespace, "rack", name},
		again: func(problem string) { h.renderRack(w, r, namespace, name, "", problem, false) },
		to:    racksURL(namespace), notice: noticeRackRemoved,
	})
}

// postRackInclude puts a connection in the rack and goes on to its page
// there, where its tools are set.
func (h *handler) postRackInclude(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, rack := namespaceIn(r), rackIn(r)
	connection, mode := r.PostFormValue("connection"), r.PostFormValue("mode")
	err := h.core.IncludeConnection(r.Context(), actor(r), namespace, rack, core.ByName(connection), mode)
	h.settle(w, r, err, change{
		what:  "connection included in a rack",
		attrs: []any{"namespace", namespace, "rack", rack, "connection", connection, "mode", mode},
		again: func(problem string) { h.renderRack(w, r, namespace, rack, "", problem, true) },
		to:    connectionInRackURL(namespace, connection, rack), notice: noticeIncluded,
	})
}

// postRackStart sets a connection's starting mode in the rack again, which
// also takes in the tools the server added since.
func (h *handler) postRackStart(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, rack, connection := namespaceIn(r), rackIn(r), connectionIn(r)
	mode := r.PostFormValue("mode")
	err := h.core.IncludeConnection(r.Context(), actor(r), namespace, rack, core.ByName(connection), mode)
	h.settle(w, r, err, change{
		what:  "starting mode set",
		attrs: []any{"namespace", namespace, "rack", rack, "connection", connection, "mode", mode},
		again: h.againInRack(w, r, namespace, rack, connection),
		to:    backToTools(r.PostForm, namespace, rack, connection), notice: noticeStartSet,
	})
}

// postRackExclude takes a connection out of the rack.
func (h *handler) postRackExclude(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, rack, connection := namespaceIn(r), rackIn(r), connectionIn(r)
	err := h.core.ExcludeConnection(r.Context(), actor(r), namespace, rack, core.ByName(connection))
	h.settle(w, r, err, change{
		what:  "connection taken out of a rack",
		attrs: []any{"namespace", namespace, "rack", rack, "connection", connection},
		again: func(problem string) { h.renderRackConnection(w, r, namespace, rack, connection, problem) },
		to:    rackURL(namespace, rack), notice: noticeExcluded,
	})
}

// toolRow is a tool on the page of a connection in a rack.
type toolRow struct {
	ID          int64
	Name, Title string
	// Description is the start of the server's description.
	Description string
	ReadOnly    bool
	Hash        string
	// Modes are the buttons that set the tool's mode. Rule is the rule a
	// call to it meets, when it is custom, and RuleURL where the rule is
	// written.
	Modes   choice
	Rule    string
	RuleURL string
	Changed bool
	Missing bool
	// Late says the server added the tool after the connection's starting
	// mode was set, and nobody has set the tool since.
	Late bool
	// Unusable says why the tool cannot be offered, or is empty.
	Unusable string
	// Off says the tool belongs to a part of its connector that is not
	// turned on for the person: no agent of theirs is offered it, whatever
	// its mode.
	Off bool
	// FullName is the name an agent knows the tool by, which a raise names
	// it with. Raisable says the tool can be raised: it is offered, and
	// draft or custom. RaisedUntil is when its raise ends, or empty.
	FullName    string
	Raisable    bool
	RaisedUntil string
	// More opens everything the server says about the tool.
	More more
}

// toolRowOf is the row of a tool of the connection in a rack whose own
// page is at here. Its list is at back, and a press on it replaces the
// part of the page named part.
func toolRowOf(t core.Tool, allowed core.Access, here, back, part string) toolRow {
	id := strconv.FormatInt(t.ID, 10)
	at := here + "/tools/" + id
	// What following the connection comes to for this tool, which is less
	// than the starting mode for one the server added later.
	follows := "Auto: as the connection"
	if t.Own == core.ModeInherit {
		follows += ": " + modeLabels[t.Mode]
	}
	changed := t.Changed() && !t.Missing()
	buttons := press("mode-"+id, t.Own, core.ModeInherit, "Auto", core.ModeDirect, "Direct", core.ModeDraft, "Draft", core.ModeCustom, "Custom", core.ModeOff, "Off")
	if changed {
		// Until its new definition is read a changed tool can be left as
		// it is or turned off here, and nothing else.
		kept, label := core.ModeInherit, "Auto"
		if t.Own == core.ModeDirect || t.Own == core.ModeDraft || t.Own == core.ModeCustom {
			kept, label = t.Own, strings.ToUpper(t.Own[:1])+t.Own[1:]
		}
		buttons = press("mode-"+id, t.Own, kept, label, core.ModeOff, "Off")
	}
	for i := range buttons {
		switch b := &buttons[i]; b.Value {
		case core.ModeInherit:
			b.Title = follows
		case core.ModeCustom:
			b.Title = "Custom: its rule decides call by call"
			// A tool nobody wrote a rule for has none to be set to. The
			// buttons only set a mode: a rule is written with Rule.
			if !t.Versioned && !changed {
				b.Disabled, b.Title = true, "Custom: write a rule first, with Rule"
			}
		}
	}
	off := t.Connector != "" && !allowed.Allows(t.Feature)
	raised := ""
	if t.RaisedUntil != nil {
		raised = t.RaisedUntil.UTC().Format(timeLayout)
	}
	return toolRow{
		FullName: t.FullName, RaisedUntil: raised,
		Raisable: !off && t.Offered() && (t.Mode == core.ModeDraft || t.Mode == core.ModeCustom),
		Off:      off,
		ID:       t.ID, Name: t.Name, Title: t.Title, Description: short(t.Description, descriptionShown), ReadOnly: t.ReadOnly,
		Hash: t.Hash, Changed: changed, Missing: t.Missing(), Late: t.Late, Unusable: t.Unusable(),
		Modes: choice{
			Action: at + "/mode", Label: "Mode of " + t.Name, Name: "mode", Target: part,
			Keep:    []kept{{Name: "hash", Value: t.Hash}, {Name: "return", Value: back}},
			Options: signal(buttons),
		},
		Rule: t.Rule, RuleURL: at + "/rule",
	}
}

type rackConnectionData struct {
	// Name is the connection's name, URL this page, ConnectionURL the
	// connection's own page, Rack the rack's name and RackURL its page.
	Name, URL, ConnectionURL, Rack, RackURL string
	// Start is the buttons of the starting mode, and StartLabel its word.
	Start      choice
	StartLabel string
	// Problem is why a press on the list was refused, when the list is
	// shown alone: the page says it above itself otherwise.
	Problem string
	// Direct and Draft are how many tools an agent served the rack sees in
	// each mode, of Tools, and Late how many the server added since the
	// starting mode was set.
	Direct, Draft, Custom, Tools, Late int
	Rows                               []toolRow
	Filter                             filterForm
	Pager                              pager
	// Return is the address of this page of the list, for the form on it,
	// and ListURL the address of the list with nothing narrowing it. Part
	// is the id of the part of the page a change to a tool replaces.
	Return, ListURL, Part string
	// For is the select of how long a raise lasts, and Raisable whether any
	// tool on the page can be raised.
	For      selectField
	Raisable bool
}

// toolsPart is the id of the list of tools, which a filter or a pager
// replaces alone.
const toolsPart = "tools"

var rackToolStates = []string{core.StateDirect, core.StateDraft, core.StateCustom, core.StateOff, core.StateLate, core.StateChanged, core.StateMissing}

// place is where on the pages a connection in a rack is shown: on its own
// page there, or on the rack's page, opened. What is shown is the same,
// and every address in it leads back to the page it is on.
type place struct {
	// list is the address of the page, and keep what its address carries
	// besides the list's filter.
	list string
	keep url.Values
	// part is the id of the part of the page that a change to a tool
	// replaces.
	part string
}

// toolsAsked is the filter and the page of a list of a rack's tools that a
// request's address asks for.
func toolsAsked(q url.Values) (query, state string, page int) {
	query = strings.TrimSpace(q.Get("q"))
	for _, s := range rackToolStates {
		if q.Get("state") == s {
			state = s
		}
	}
	return query, state, pageNumber(q.Get("page"))
}

// inRackOf builds a connection as a rack has it, to be shown at a place:
// tools is the page of its tools that was read, which is page of total
// under the filter query and state.
func inRackOf(view core.RackConnectionView, tools []core.Tool, query, state string, page, total int, at place) rackConnectionData {
	ns, c := view.Namespace.Name, view.Connection.Connection
	here := connectionInRackURL(ns, c.Name, view.Rack.Name)
	filter := url.Values{"q": {query}, "state": {state}}
	form := filterForm{
		Action: at.list, Label: "Name or description", Query: query, Filtered: query != "" || state != "", Target: toolsPart,
		Select: selectField{Name: "state", Label: "Show", Options: options(state,
			"", "All", core.StateDirect, "Direct", core.StateDraft, "Draft", core.StateCustom, "Custom", core.StateOff, "Off", core.StateLate, "Added since",
			core.StateChanged, "Changed", core.StateMissing, "Gone from the server")},
	}
	for name, values := range at.keep {
		filter[name] = values
		form.Keep = append(form.Keep, kept{Name: name, Value: values[0]})
	}
	data := rackConnectionData{
		Name: c.Name, URL: here, ConnectionURL: connectionURL(ns, c.Name),
		Rack: view.Rack.Name, RackURL: rackURL(ns, view.Rack.Name),
		Start: startChoice(here, c.Start), StartLabel: modeLabels[c.Start],
		Direct: c.Direct, Draft: c.Draft, Custom: c.Custom, Tools: c.Tools, Late: c.Late,
		Filter:  form,
		Pager:   newPager(at.list, filter, page, toolsPerPage, total),
		Return:  pageURL(at.list, filter, page),
		ListURL: pageURL(at.list, at.keep, 1),
		Part:    at.part,
		For: selectField{ID: "f-raise-for", Name: "for", Label: "Raise the ticked tools for",
			Hint:    "Until then a call to them runs at once, as a direct tool's does. Then they are as they were.",
			Options: options("30", raiseChoices...)},
	}
	if len(at.keep) > 0 {
		data.Filter.Clear = data.ListURL
	}
	data.Pager.Target = toolsPart
	for _, t := range tools {
		row := toolRowOf(t, view.Allowed, here, data.Return, at.part)
		row.More = moreOf(ns, t.Connection, t.ID)
		data.Raisable = data.Raisable || row.Raisable
		data.Rows = append(data.Rows, row)
	}
	return data
}

// renderRackConnection shows one connection of a rack: its starting mode
// and each tool's mode there.
func (h *handler) renderRackConnection(w http.ResponseWriter, r *http.Request, namespace, rack, name, problem string) {
	ctx := r.Context()
	query, state, asked := toolsAsked(r.URL.Query())
	var view core.RackConnectionView
	tools, page, total, err := fetchPage(asked, toolsPerPage, func(limit, offset int) ([]core.Tool, int, error) {
		var err error
		view, err = h.core.RackConnection(ctx, actor(r), namespace, rack, core.ByName(name), core.ToolFilter{Query: query, State: state, Limit: limit, Offset: offset})
		return view.Tools, view.Total, err
	})
	if !h.answer(w, r, "reading a connection of a rack failed", err) {
		return
	}
	ns, c := view.Namespace.Name, view.Connection.Connection
	here := connectionInRackURL(ns, c.Name, view.Rack.Name)
	data := inRackOf(view, tools, query, state, page, total, place{list: here, part: toolsPart})
	v := h.userView(r, c.Name, ns, racksURL(ns))
	v.Crumb, v.Error = &crumb{Title: view.Rack.Name, URL: data.RackURL}, problem
	v.address = here
	if v.part.asked && v.part.target == toolsPart {
		data.Problem = problem
	}
	show(h, w, h.t.rackConnection, v, data)
}

func (h *handler) serveRackConnection(w http.ResponseWriter, r *http.Request) {
	h.renderRackConnection(w, r, namespaceIn(r), rackIn(r), connectionIn(r), "")
}

// errToolStale is said when a press was about a definition that has
// changed since the page was shown.
const errToolStale = "The tool changed while you were looking, and was left as it was. Read the change, then set its mode."

// postToolMode sets one tool's mode in the rack, at once, and shows the
// list again. A press of custom names the rule: a version the form gives,
// or the one the tool was last given.
func (h *handler) postToolMode(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, rack, name := namespaceIn(r), rackIn(r), connectionIn(r)
	tool, ok := pathID(r, "tool")
	if !ok || r.ParseForm() != nil {
		http.NotFound(w, r)
		return
	}
	ch := core.ModeChange{Seen: core.Seen{ToolID: tool, Hash: r.PostForm.Get("hash")}, Mode: r.PostForm.Get("mode")}
	if ch.Mode == core.ModeCustom {
		if ch.Version, _ = strconv.Atoi(r.PostForm.Get("version")); ch.Version <= 0 {
			ch.Version = core.NewestVersion
		}
	}
	done, err := h.core.ChangeTools(r.Context(), actor(r), namespace, core.ByName(name), core.ToolChanges{Rack: rack, Modes: []core.ModeChange{ch}})
	here := connectionInRackURL(namespace, name, rack)
	again := h.againInRack(w, r, namespace, rack, name)
	to := backToTools(r.PostForm, namespace, rack, name)
	if r.PostForm.Get("after") == "rule" {
		// The press was made in the editor, which is shown again and has
		// the list behind it read again.
		again = func(problem string) { h.renderRule(w, r, namespace, rack, name, tool, "", problem, false) }
		to = ruleURL(here, tool) + "?" + changedParam + "=1"
	}
	switch text := core.UserText(err); {
	case errors.Is(err, core.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, core.ErrRefused), errors.Is(err, core.ErrNotSignedIn):
		http.Error(w, refused, http.StatusForbidden)
	case text != "":
		again(text)
	case err != nil:
		h.fail(w, "failed: tool mode set", err)
	case done.Stale > 0:
		again(errToolStale)
	default:
		h.log.Info("tool mode set", "by", actor(r).Person.Username, "namespace", namespace, "connection", name, "rack", rack, "tool", tool, "mode", ch.Mode)
		// No notice: the pressed button is the answer.
		seeOther(w, r, to)
	}
}

// raiseChoices are how long a raise made on the page lasts, in minutes.
var raiseChoices = []string{"30", "30 minutes", "60", "1 hour", "240", "4 hours", "480", "8 hours"}

// backToTools is where a form about a connection in a rack returns to: the
// page of the list it was sent from, which is the connection's own page in
// the rack or the rack's page with the connection open, or else the
// connection's page in the rack.
func backToTools(form url.Values, namespace, rack, connection string) string {
	here := connectionInRackURL(namespace, connection, rack)
	next := form.Get("return")
	if strings.HasPrefix(next, here+"?") || onRackPage(form, namespace, rack, connection) {
		return core.SafeNext(next)
	}
	return here
}

// onRackPage reports whether a form about a connection in a rack was sent
// from the rack's page with that connection open: its return says so.
func onRackPage(form url.Values, namespace, rack, connection string) bool {
	query, ok := strings.CutPrefix(form.Get("return"), rackURL(namespace, cmp.Or(rack, core.DefaultRack))+"?")
	if !ok {
		return false
	}
	q, err := url.ParseQuery(query)
	return err == nil && q.Get(openParam) == connection
}

// againInRack shows the page a form about a connection in a rack was sent
// from again, with why the form was refused.
func (h *handler) againInRack(w http.ResponseWriter, r *http.Request, namespace, rack, connection string) func(problem string) {
	if onRackPage(r.PostForm, namespace, rack, connection) {
		return func(problem string) { h.renderRack(w, r, namespace, rack, connection, problem, false) }
	}
	return func(problem string) { h.renderRackConnection(w, r, namespace, rack, connection, problem) }
}

// postRackRaise raises the ticked tools for the time chosen.
func (h *handler) postRackRaise(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, rack, name := namespaceIn(r), rackIn(r), connectionIn(r)
	if r.ParseForm() != nil {
		http.NotFound(w, r)
		return
	}
	// A time that is not a number is zero, which the core reads as its
	// own usual time.
	minutes, _ := strconv.Atoi(r.PostForm.Get("for"))
	minutes = max(0, min(minutes, 24*60))
	_, err := h.core.Raise(r.Context(), actor(r), namespace, rack, r.PostForm["tool"], time.Duration(minutes)*time.Minute)
	h.settle(w, r, err, change{
		what:  "tools raised",
		attrs: []any{"namespace", namespace, "connection", name, "rack", rack, "tools", len(r.PostForm["tool"]), "minutes", minutes},
		again: h.againInRack(w, r, namespace, rack, name),
		to:    backToTools(r.PostForm, namespace, rack, name), notice: noticeRaised,
	})
}

// postRackLower ends the raise of the tool the button named.
func (h *handler) postRackLower(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, rack, name := namespaceIn(r), rackIn(r), connectionIn(r)
	if r.ParseForm() != nil || len(r.PostForm["tool"]) == 0 {
		http.NotFound(w, r)
		return
	}
	_, err := h.core.EndRaises(r.Context(), actor(r), namespace, rack, r.PostForm["tool"])
	h.settle(w, r, err, change{
		what:  "raise ended",
		attrs: []any{"namespace", namespace, "connection", name, "rack", rack},
		again: h.againInRack(w, r, namespace, rack, name),
		to:    backToTools(r.PostForm, namespace, rack, name), notice: noticeLowered,
	})
}
