package ui

import (
	"cmp"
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
	r.Post(in+"/{connection}/modes", h.postRackModes)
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

// modeLabels are the words for a mode on a page.
var modeLabels = map[string]string{core.ModeOff: "off", core.ModeDirect: "direct", core.ModeDraft: "draft", core.ModeCustom: "custom"}

// modeChoices are the modes a connection can start at, as the pairs
// options takes, and toolChoices those a tool can be given: the same, and
// custom, which needs a rule on one tool's arguments.
var (
	modeChoices = []string{core.ModeOff, "off", core.ModeDirect, "direct", core.ModeDraft, "draft"}
	toolChoices = append(append([]string{}, modeChoices...), core.ModeCustom, "custom, by its rule")
)

// startField is the select of a connection's starting mode in a rack.
func startField(id, selected string) selectField {
	return selectField{
		ID: id, Name: "mode", Label: "Starting mode",
		Hint:    "The mode every tool of the connection has in this rack until you set the tool itself.",
		Options: options(selected, modeChoices...),
	}
}

// rackConnection is a connection a rack includes, on the rack's page.
type rackConnection struct {
	Name, URL string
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
}

// raiseRow is a live raise on a rack's page.
type raiseRow struct {
	Tool, URL, Until, By string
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
		IncludeURL:     rackURL(ns, view.Rack.Name) + connectionsPath,
		Others:         selectField{ID: "f-include", Name: "connection", Label: "Connection"},
		Start:          startField("f-include-mode", core.ModeOff),
		ConnectionsURL: connectionsURL(ns),
		AccountURL:     accountPath,
		Command:        "toolrack mcp --rack " + rackAddress(ns, view.Rack.Name),
		AgentAddress:   agentAddress(h.opts.BaseURL, r),
	}
	for _, c := range view.Connections {
		if !c.Included() {
			data.Others.Options = append(data.Others.Options, option{Value: c.Name, Label: c.Name})
			continue
		}
		data.Connections = append(data.Connections, rackConnection{
			Name: c.Name, URL: connectionInRackURL(ns, c.Name, view.Rack.Name), Start: modeLabels[c.Start],
			Direct: c.Direct, Draft: c.Draft, Custom: c.Custom, Tools: c.Tools, Late: c.Late,
		})
	}
	for _, raise := range view.Raises {
		data.Raises = append(data.Raises, raiseRow{
			Tool: raise.FullName, URL: connectionInRackURL(ns, raise.Connection, view.Rack.Name),
			Until: raise.Until.UTC().Format(timeLayout), By: raise.GrantedBy,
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
		again: func(problem string) { h.renderRack(w, r, namespace, rack, problem) },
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
		again: func(problem string) { h.renderRackConnection(w, r, namespace, rack, connection, problem) },
		to:    connectionInRackURL(namespace, connection, rack), notice: noticeStartSet,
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
	// Mode is the select that sets the tool's mode, and Rule the field for
	// the rule of a tool set to custom.
	Mode    selectField
	Rule    map[string]any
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
}

func toolRowOf(t core.Tool, allowed core.Access) toolRow {
	id := strconv.FormatInt(t.ID, 10)
	// What following the connection comes to for this tool, which is less
	// than the starting mode for one the server added later.
	follows := "as the connection: " + modeLabels[t.Mode]
	if t.Own != core.ModeInherit {
		follows = "as the connection"
	}
	changed := t.Changed() && !t.Missing()
	choices := append([]string{core.ModeInherit, follows}, toolChoices...)
	if changed {
		// Until its new definition is read a changed tool can be left as
		// it is or turned off here, and nothing else.
		choices = []string{core.ModeInherit, follows, core.ModeOff, "off"}
		if t.Own == core.ModeDirect || t.Own == core.ModeDraft || t.Own == core.ModeCustom {
			choices = []string{t.Own, t.Own + ", once the change is accepted", core.ModeOff, "off"}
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
		Mode: selectField{
			ID: modeField + id, Name: modeField + id, Label: "Mode of " + t.Name, LabelHidden: true,
			Options: options(t.Own, choices...),
		},
		Rule: map[string]any{
			"ID": ruleField + id, "Name": ruleField + id, "Label": "Rule of " + t.Name, "LabelHidden": true,
			"Value": t.Rule, "MaxLength": core.MaxRule,
		},
	}
}

// The modes form posts, for each tool, its mode and the hash of the
// definition its owner was shown, in fields named by the tool's id.
const (
	modeField = "mode-"
	hashField = "hash-"
	ruleField = "rule-"
)

type rackConnectionData struct {
	// Name is the connection's name, URL this page, ConnectionURL the
	// connection's own page, Rack the rack's name and RackURL its page.
	Name, URL, ConnectionURL, Rack, RackURL string
	// Start is the select of the starting mode, and StartLabel its word.
	Start      selectField
	StartLabel string
	// Direct and Draft are how many tools an agent served the rack sees in
	// each mode, of Tools, and Late how many the server added since the
	// starting mode was set.
	Direct, Draft, Custom, Tools, Late int
	Rows                               []toolRow
	Filter                             filterForm
	Pager                              pager
	// Return is the address of this page of the list, for the form on it.
	Return string
	// For is the select of how long a raise lasts, and Raisable whether any
	// tool on the page can be raised.
	For      selectField
	Raisable bool
}

// toolsPart is the id of the list of tools, which a filter or a pager
// replaces alone.
const toolsPart = "tools"

var rackToolStates = []string{core.StateDirect, core.StateDraft, core.StateCustom, core.StateOff, core.StateLate, core.StateChanged, core.StateMissing}

// renderRackConnection shows one connection of a rack: its starting mode
// and each tool's mode there.
func (h *handler) renderRackConnection(w http.ResponseWriter, r *http.Request, namespace, rack, name, problem string) {
	ctx := r.Context()
	q := r.URL.Query()
	query, state := strings.TrimSpace(q.Get("q")), ""
	for _, s := range rackToolStates {
		if q.Get("state") == s {
			state = s
		}
	}
	var view core.RackConnectionView
	tools, page, total, err := fetchPage(pageNumber(q.Get("page")), toolsPerPage, func(limit, offset int) ([]core.Tool, int, error) {
		var err error
		view, err = h.core.RackConnection(ctx, actor(r), namespace, rack, core.ByName(name), core.ToolFilter{Query: query, State: state, Limit: limit, Offset: offset})
		return view.Tools, view.Total, err
	})
	if !h.answer(w, r, "reading a connection of a rack failed", err) {
		return
	}
	ns, c := view.Namespace.Name, view.Connection.Connection
	here := connectionInRackURL(ns, c.Name, view.Rack.Name)
	filter := url.Values{"q": {query}, "state": {state}}
	data := rackConnectionData{
		Name: c.Name, URL: here, ConnectionURL: connectionURL(ns, c.Name),
		Rack: view.Rack.Name, RackURL: rackURL(ns, view.Rack.Name),
		Start: startField("f-start", c.Start), StartLabel: modeLabels[c.Start],
		Direct: c.Direct, Draft: c.Draft, Custom: c.Custom, Tools: c.Tools, Late: c.Late,
		Filter: filterForm{
			Action: here, Label: "Name or description", Query: query, Filtered: query != "" || state != "", Target: toolsPart,
			Select: selectField{Name: "state", Label: "Show", Options: options(state,
				"", "All", core.StateDirect, "Direct", core.StateDraft, "Draft", core.StateCustom, "Custom", core.StateOff, "Off", core.StateLate, "Added since",
				core.StateChanged, "Changed", core.StateMissing, "Gone from the server")},
		},
		Pager:  newPager(here, filter, page, toolsPerPage, total),
		Return: pageURL(here, filter, page),
		For: selectField{ID: "f-raise-for", Name: "for", Label: "Raise the ticked tools for",
			Hint:    "Until then a call to them runs at once, as a direct tool's does. Then they are as they were.",
			Options: options("30", raiseChoices...)},
	}
	data.Pager.Target = toolsPart
	for _, t := range tools {
		row := toolRowOf(t, view.Allowed)
		// A form that was refused is shown as the person filled it in: a
		// rule they wrote is theirs to mend, not to write again.
		if problem != "" {
			row.keep(r.PostForm)
		}
		data.Raisable = data.Raisable || row.Raisable
		data.Rows = append(data.Rows, row)
	}
	v := h.userView(r, c.Name, ns, racksURL(ns))
	v.Crumb, v.Error = &crumb{Title: view.Rack.Name, URL: data.RackURL}, problem
	v.address = here
	show(h, w, h.t.rackConnection, v, data)
}

func (h *handler) serveRackConnection(w http.ResponseWriter, r *http.Request) {
	h.renderRackConnection(w, r, namespaceIn(r), rackIn(r), connectionIn(r), "")
}

// modeChanges reads the modes form: the mode of every tool on the page that
// was posted, each with the hash of the definition its owner was shown.
// keep shows a row with the mode and the rule a refused form held for it,
// when it held any.
func (row *toolRow) keep(form url.Values) {
	id := strconv.FormatInt(row.ID, 10)
	if posted, ok := form[modeField+id]; ok && len(posted) == 1 {
		for i := range row.Mode.Options {
			row.Mode.Options[i].Selected = row.Mode.Options[i].Value == posted[0]
		}
	}
	if posted, ok := form[ruleField+id]; ok && len(posted) == 1 {
		row.Rule["Value"] = posted[0]
	}
}

func modeChanges(form url.Values) []core.ModeChange {
	var changes []core.ModeChange
	for name, values := range form {
		id, isMode := strings.CutPrefix(name, modeField)
		toolID, err := strconv.ParseInt(id, 10, 64)
		if !isMode || err != nil || len(values) != 1 {
			continue
		}
		changes = append(changes, core.ModeChange{
			Seen: core.Seen{ToolID: toolID, Hash: form.Get(hashField + id)},
			Mode: values[0], Rule: form.Get(ruleField + id),
		})
	}
	return changes
}

// postRackModes saves the modes the form holds, and goes back to the page
// of the list the person was on.
func (h *handler) postRackModes(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, rack, name := namespaceIn(r), rackIn(r), connectionIn(r)
	if r.ParseForm() != nil {
		http.NotFound(w, r)
		return
	}
	done, err := h.core.ChangeTools(r.Context(), actor(r), namespace, core.ByName(name), core.ToolChanges{Rack: rack, Modes: modeChanges(r.PostForm)})
	here := connectionInRackURL(namespace, name, rack)
	c := change{
		what:  "tool modes saved",
		attrs: []any{"namespace", namespace, "connection", name, "rack", rack, "changed", done.Changed, "stale", done.Stale},
		again: func(problem string) { h.renderRackConnection(w, r, namespace, rack, name, problem) },
		to:    backToTools(r.PostForm, here), notice: noticeModesSaved,
	}
	if done.Stale > 0 {
		c.notice = noticeModesStale
	}
	h.settle(w, r, err, c)
}

// raiseChoices are how long a raise made on the page lasts, in minutes.
var raiseChoices = []string{"30", "30 minutes", "60", "1 hour", "240", "4 hours", "480", "8 hours"}

// backToTools is where a form of the tools list returns to: the page of the
// list it was sent from, or the connection's page in the rack.
func backToTools(form url.Values, here string) string {
	if next := form.Get("return"); strings.HasPrefix(next, here+"?") {
		return core.SafeNext(next)
	}
	return here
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
	here := connectionInRackURL(namespace, name, rack)
	h.settle(w, r, err, change{
		what:  "tools raised",
		attrs: []any{"namespace", namespace, "connection", name, "rack", rack, "tools", len(r.PostForm["tool"]), "minutes", minutes},
		again: func(problem string) { h.renderRackConnection(w, r, namespace, rack, name, problem) },
		to:    backToTools(r.PostForm, here), notice: noticeRaised,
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
	here := connectionInRackURL(namespace, name, rack)
	h.settle(w, r, err, change{
		what:  "raise ended",
		attrs: []any{"namespace", namespace, "connection", name, "rack", rack},
		again: func(problem string) { h.renderRackConnection(w, r, namespace, rack, name, problem) },
		to:    backToTools(r.PostForm, here), notice: noticeLowered,
	})
}
