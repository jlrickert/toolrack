package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/gateway"
)

// The pages where a person keeps their connections and says which tools
// their agents may call. Everything a connection's server says (a tool's
// name, title, description, and schema) is shown as text and nothing more.

const connectionsPath = "/connections"

// toolsPerPage is how many tools one page of a connection shows.
const toolsPerPage = 50

// mountConnections registers the pages. A browser session only: an agent's
// access token must not add a connection, read or replace a credential, or
// decide which tools it may call.
func (h *handler) mountConnections(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireSession)
		r.Get(connectionsPath, h.serveConnections)
		r.Post(connectionsPath, h.postConnection)
		r.Get(connectionsPath+"/{id}", h.serveConnection)
		r.Post(connectionsPath+"/{id}/refresh", h.postConnectionRefresh)
		r.Post(connectionsPath+"/{id}/credential", h.postConnectionCredential)
		r.Post(connectionsPath+"/{id}/remove", h.postConnectionRemove)
		r.Post(connectionsPath+"/{id}/modes", h.postConnectionModes)
		r.Post(connectionsPath+"/{id}/tools/{tool}/accept", h.postToolAccept)
	})
}

// connectionRow is a connection as the pages show it.
type connectionRow struct {
	gateway.Connection
	// State is "ready", "unreachable", or "not listed yet".
	State, StateClass string
	Listed            string
	// Credential says how the credential is sent, never what it is.
	Credential string
}

func (h *handler) connectionRow(c gateway.Connection) connectionRow {
	row := connectionRow{Connection: c, State: "not listed yet", Listed: "never", Credential: "none"}
	if c.ListedAt != nil {
		row.Listed = c.ListedAt.UTC().Format(timeLayout)
		row.State, row.StateClass = "ready", "ok"
		if c.ListFailed {
			row.State, row.StateClass = "unreachable", "err"
		}
	}
	switch c.AuthKind {
	case gateway.AuthBearer:
		row.Credential = "a bearer token"
	case gateway.AuthHeader:
		row.Credential = "the header " + c.AuthHeader
	}
	return row
}

// connectionForm is the new-connection form as posted, without the
// credential: that is never sent back to the browser.
type connectionForm struct {
	Name, Address, Auth, Header string
}

type connectionsData struct {
	Connections []connectionRow
	Form        connectionForm
	// CanStore is false when the server has no key to seal a credential.
	CanStore bool
	Max      int
}

func (h *handler) renderConnections(w http.ResponseWriter, r *http.Request, form connectionForm, problem string) {
	user, _ := auth.UserFrom(r.Context())
	list, err := h.opts.Gateway.Connections(r.Context(), user.ID)
	if err != nil {
		h.fail(w, "listing connections failed", err)
		return
	}
	if form.Auth == "" {
		form.Auth = gateway.AuthNone
	}
	data := connectionsData{Form: form, CanStore: h.opts.Gateway.CanStoreCredentials(), Max: gateway.MaxConnections}
	for _, c := range list {
		data.Connections = append(data.Connections, h.connectionRow(c))
	}
	v := h.userView(r, "Connections", connectionsPath)
	v.Data = data
	code := http.StatusOK
	if problem != "" {
		v.Error, code = problem, http.StatusUnprocessableEntity
	}
	h.renderStatus(w, h.conns, "layout", v, code)
}

func (h *handler) serveConnections(w http.ResponseWriter, r *http.Request) {
	h.renderConnections(w, r, connectionForm{}, "")
}

func (h *handler) postConnection(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	user, _ := auth.UserFrom(r.Context())
	form := connectionForm{
		Name:    strings.TrimSpace(r.PostFormValue("name")),
		Address: strings.TrimSpace(r.PostFormValue("address")),
		Auth:    r.PostFormValue("auth"),
		Header:  strings.TrimSpace(r.PostFormValue("header")),
	}
	c, err := h.opts.Gateway.CreateConnection(r.Context(), user.ID, gateway.NewConnection{
		Name: form.Name, Address: form.Address,
		Credential: gateway.Credential{Kind: form.Auth, Header: form.Header, Value: r.PostFormValue("credential")},
	})
	if text := userText(err); text != "" {
		h.renderConnections(w, r, form, text)
		return
	}
	if err != nil {
		h.fail(w, "adding a connection failed", err)
		return
	}
	h.log.Info("connection added", "by", user.Username, "connection", c.ID)

	// List its tools right away. When that fails the connection stays, and
	// its page says what went wrong.
	if _, err := h.opts.Gateway.Refresh(r.Context(), user.ID, c.ID); err != nil {
		if text := userText(err); text != "" {
			h.renderConnection(w, r, c.ID, "The connection was added, but its tools could not be listed. "+text)
			return
		}
		h.fail(w, "listing a new connection's tools failed", err)
		return
	}
	seeOther(w, r, connectionURL(c.ID)+"?notice=connection-added")
}

func connectionURL(id int64) string {
	return connectionsPath + "/" + strconv.FormatInt(id, 10)
}

// toolRow is a tool as a connection's page lists it.
type toolRow struct {
	ID          int64
	Name, Title string
	// Description is the start of the server's description.
	Description string
	ReadOnly    bool
	Mode, Hash  string
	Changed     bool
	Missing     bool
	// Unusable says why the tool cannot be offered, or is empty.
	Unusable string
}

// changedTool is a tool whose definition changed since its owner accepted
// it, with what changed.
type changedTool struct {
	ID         int64
	Name, Hash string
	Diff       []diffLine
}

type connectionData struct {
	C       connectionRow
	Tools   []toolRow
	Changed []changedTool
	// Query and State are the filter as given.
	Query, State string
	Filtered     bool
	Pager        pager
	CanStore     bool
	// Return is the address of this page of the list, for the forms on it.
	Return string
}

var toolStates = []string{gateway.StateDirect, gateway.StateHidden, gateway.StateChanged, gateway.StateMissing}

// connectionID reads the connection a request is about from its address.
func connectionID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	return id, err == nil
}

// renderConnection shows one connection. A connection that is not the
// signed-in person's does not exist for them.
func (h *handler) renderConnection(w http.ResponseWriter, r *http.Request, id int64, problem string) {
	ctx := r.Context()
	user, _ := auth.UserFrom(ctx)
	c, err := h.opts.Gateway.Connection(ctx, user.ID, id)
	if errors.Is(err, gateway.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		h.fail(w, "reading a connection failed", err)
		return
	}
	q := r.URL.Query()
	data := connectionData{C: h.connectionRow(c), Query: strings.TrimSpace(q.Get("q")), CanStore: h.opts.Gateway.CanStoreCredentials()}
	for _, s := range toolStates {
		if q.Get("state") == s {
			data.State = s
		}
	}
	data.Filtered = data.Query != "" || data.State != ""
	page := pageNumber(q.Get("page"))

	var tools []gateway.Tool
	find := func() (total int, err error) {
		tools, total, err = h.opts.Gateway.Tools(ctx, user.ID, id, gateway.ToolFilter{
			Query: data.Query, State: data.State, Limit: toolsPerPage, Offset: (page - 1) * toolsPerPage,
		})
		return total, err
	}
	total, err := find()
	if last := lastPage(total, toolsPerPage); err == nil && page > last {
		page = last
		total, err = find()
	}
	if err != nil {
		h.fail(w, "listing tools failed", err)
		return
	}
	for _, t := range tools {
		data.Tools = append(data.Tools, toolRow{
			ID: t.ID, Name: t.Name, Title: t.Title, Description: short(t.Description, 240), ReadOnly: t.ReadOnly,
			Mode: t.Mode, Hash: t.Hash, Changed: t.Changed() && !t.Missing(), Missing: t.Missing(), Unusable: t.Unusable(),
		})
	}
	changed, _, err := h.opts.Gateway.Tools(ctx, user.ID, id, gateway.ToolFilter{State: gateway.StateChanged, Limit: 20})
	if err != nil {
		h.fail(w, "listing changed tools failed", err)
		return
	}
	for _, t := range changed {
		data.Changed = append(data.Changed, changedTool{
			ID: t.ID, Name: t.Name, Hash: t.Hash,
			Diff: diffLines(
				definitionText(t.AcceptedTitle, t.AcceptedDescription, t.AcceptedSchema),
				definitionText(t.Title, t.Description, t.Schema)),
		})
	}
	filter := url.Values{"q": {data.Query}, "state": {data.State}}
	data.Pager = newPager(connectionURL(id), filter, page, toolsPerPage, total)
	data.Return = pageURL(connectionURL(id), filter, page)

	v := h.userView(r, c.Name, connectionsPath)
	v.Data = data
	code := http.StatusOK
	if problem != "" {
		v.Error, code = problem, http.StatusUnprocessableEntity
	}
	h.renderStatus(w, h.conn, "layout", v, code)
}

func (h *handler) serveConnection(w http.ResponseWriter, r *http.Request) {
	id, ok := connectionID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	h.renderConnection(w, r, id, "")
}

// changeConnection runs one change to a connection and answers: back to the
// connection's page with a notice, the page again with what was wrong, or
// 404 for a connection that is not the signed-in person's.
func (h *handler) changeConnection(w http.ResponseWriter, r *http.Request, what, notice string, apply func(userID, id int64) error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	user, _ := auth.UserFrom(r.Context())
	id, ok := connectionID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	err := apply(user.ID, id)
	switch text := userText(err); {
	case errors.Is(err, gateway.ErrNotFound):
		http.NotFound(w, r)
	case text != "":
		h.renderConnection(w, r, id, text)
	case err != nil:
		h.fail(w, what+" failed", err)
	default:
		h.log.Info(what, "by", user.Username, "connection", id)
		seeOther(w, r, connectionURL(id)+"?notice="+notice)
	}
}

func (h *handler) postConnectionRefresh(w http.ResponseWriter, r *http.Request) {
	h.changeConnection(w, r, "connection refreshed", "refreshed", func(userID, id int64) error {
		_, err := h.opts.Gateway.Refresh(r.Context(), userID, id)
		return err
	})
}

func (h *handler) postConnectionCredential(w http.ResponseWriter, r *http.Request) {
	h.changeConnection(w, r, "connection credential replaced", "credential-saved", func(userID, id int64) error {
		return h.opts.Gateway.SetCredential(r.Context(), userID, id, gateway.Credential{
			Kind: r.PostFormValue("auth"), Header: r.PostFormValue("header"), Value: r.PostFormValue("credential"),
		})
	})
}

func (h *handler) postConnectionRemove(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	user, _ := auth.UserFrom(r.Context())
	id, ok := connectionID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	err := h.opts.Gateway.RemoveConnection(r.Context(), user.ID, id)
	if errors.Is(err, gateway.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		h.fail(w, "removing a connection failed", err)
		return
	}
	h.log.Info("connection removed", "by", user.Username, "connection", id)
	seeOther(w, r, connectionsPath+"?notice=connection-removed")
}

// postConnectionModes saves the mode of every tool on the page that was
// posted. Each comes with the hash of the definition its owner was shown.
func (h *handler) postConnectionModes(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	user, _ := auth.UserFrom(r.Context())
	id, ok := connectionID(r)
	if !ok || r.ParseForm() != nil {
		http.NotFound(w, r)
		return
	}
	var changes []gateway.ModeChange
	for name, values := range r.PostForm {
		toolID, err := strconv.ParseInt(strings.TrimPrefix(name, "mode-"), 10, 64)
		if !strings.HasPrefix(name, "mode-") || err != nil || len(values) != 1 {
			continue
		}
		changes = append(changes, gateway.ModeChange{
			Seen: gateway.Seen{ToolID: toolID, Hash: r.PostForm.Get("hash-" + strings.TrimPrefix(name, "mode-"))},
			Mode: values[0],
		})
	}
	changed, stale, err := h.opts.Gateway.SetModes(r.Context(), user.ID, id, changes)
	switch text := userText(err); {
	case errors.Is(err, gateway.ErrNotFound):
		http.NotFound(w, r)
		return
	case text != "":
		h.renderConnection(w, r, id, text)
		return
	case err != nil:
		h.fail(w, "saving modes failed", err)
		return
	}
	h.log.Info("tool modes saved", "by", user.Username, "connection", id, "changed", changed, "stale", stale)
	// Back to the page of the list the person was on.
	back := connectionURL(id)
	if next := r.PostForm.Get("return"); strings.HasPrefix(next, back+"?") || next == back {
		back = auth.SafeNext(next)
	}
	sep := "?"
	if strings.Contains(back, "?") {
		sep = "&"
	}
	if stale > 0 {
		seeOther(w, r, back+sep+"warning=modes-stale")
		return
	}
	seeOther(w, r, back+sep+"notice=modes-saved")
}

func (h *handler) postToolAccept(w http.ResponseWriter, r *http.Request) {
	h.changeConnection(w, r, "tool definition accepted", "tool-accepted", func(userID, id int64) error {
		toolID, err := strconv.ParseInt(chi.URLParam(r, "tool"), 10, 64)
		if err != nil {
			return gateway.ErrNotFound
		}
		return h.opts.Gateway.Accept(r.Context(), userID, id, gateway.Seen{ToolID: toolID, Hash: r.PostFormValue("hash")})
	})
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

// serveOverview shows a signed-in person the root page: what waits for
// them, their connections, and how to connect an agent.
func (h *handler) serveOverview(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFrom(r.Context())
	data := overviewData{HasTools: h.opts.Gateway != nil}
	if data.HasTools {
		list, err := h.opts.Gateway.Connections(r.Context(), user.ID)
		if err != nil {
			h.fail(w, "listing connections failed", err)
			return
		}
		for _, c := range list {
			data.Connections = append(data.Connections, h.connectionRow(c))
			switch {
			case c.Changed == 1:
				data.Needs = append(data.Needs, attention{connectionURL(c.ID) + "#changed", c.Name, "The server changed a tool you turned on. Agents cannot call it until you read the change."})
			case c.Changed > 1:
				data.Needs = append(data.Needs, attention{connectionURL(c.ID) + "#changed", c.Name, "The server changed " + strconv.Itoa(c.Changed) + " tools you turned on. Agents cannot call them until you read the changes."})
			}
			if c.ListFailed {
				data.Needs = append(data.Needs, attention{connectionURL(c.ID), c.Name, "The server could not be reached when its tools were last listed."})
			}
		}
		data.AgentAddress = h.agentAddress(r)
	}
	v := h.userView(r, "Overview", "/")
	v.Data = data
	h.render(w, h.overview, "layout", v)
}

// agentAddress is the address an agent reaches this server's tools at.
func (h *handler) agentAddress(r *http.Request) string {
	base := strings.TrimRight(h.opts.BaseURL, "/")
	if base == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	return base + api.MCPPath
}

// short returns the start of s: at most n characters, on one line.
func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// definitionText lays a tool's definition out as lines, to compare two.
func definitionText(title, description string, schema json.RawMessage) []string {
	var lines []string
	if title != "" {
		lines = append(lines, "Title: "+title, "")
	}
	lines = append(lines, strings.Split(strings.TrimRight(description, "\n"), "\n")...)
	var pretty bytes.Buffer
	if json.Indent(&pretty, schema, "", "  ") != nil {
		pretty.Reset()
		pretty.Write(schema)
	}
	lines = append(lines, "", "Arguments:")
	return append(lines, strings.Split(pretty.String(), "\n")...)
}

// diffLine is one row of a diff.
type diffLine struct {
	// Class is "add", "del", or empty for a line both sides share.
	Class, Old, New, Mark, Text string
}

// maxDiffLines bounds the lines of each side that are compared line by
// line. Past it, the diff is everything out and everything in.
const maxDiffLines = 400

// diffLines compares two texts line by line.
func diffLines(old, new []string) []diffLine {
	var out []diffLine
	i, j := 0, 0
	del := func() {
		out = append(out, diffLine{Class: "del", Old: strconv.Itoa(i + 1), Mark: "-", Text: old[i]})
		i++
	}
	add := func() {
		out = append(out, diffLine{Class: "add", New: strconv.Itoa(j + 1), Mark: "+", Text: new[j]})
		j++
	}
	if len(old) <= maxDiffLines && len(new) <= maxDiffLines {
		// common[a][b] is the length of the longest run of lines that
		// old[a:] and new[b:] share, in order.
		common := make([][]int, len(old)+1)
		for a := range common {
			common[a] = make([]int, len(new)+1)
		}
		for a := len(old) - 1; a >= 0; a-- {
			for b := len(new) - 1; b >= 0; b-- {
				if old[a] == new[b] {
					common[a][b] = common[a+1][b+1] + 1
				} else {
					common[a][b] = max(common[a+1][b], common[a][b+1])
				}
			}
		}
		for i < len(old) && j < len(new) {
			switch {
			case old[i] == new[j]:
				out = append(out, diffLine{Old: strconv.Itoa(i + 1), New: strconv.Itoa(j + 1), Mark: " ", Text: old[i]})
				i++
				j++
			case common[i+1][j] >= common[i][j+1]:
				del()
			default:
				add()
			}
		}
	}
	for i < len(old) {
		del()
	}
	for j < len(new) {
		add()
	}
	return out
}
