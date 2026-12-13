package ui

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
)

// Published connections: the pages anybody reads, signed in or not, that
// list what people published and say what each is; the form on a
// connection's page that publishes it; and the switch an administrator
// turns on.

const (
	// publicPath lists the published connections.
	publicPath = "/public"
	// publishingPath is where an administrator decides about publishing.
	publishingPath = adminPath + "/publishing"
	// publishedPerPage is how many published connections one page lists.
	publishedPerPage = 50
	// publicPart is the id of the list of published connections, and
	// publicToolsPart of one published connection's tools.
	publicPart      = "published"
	publicToolsPart = "public-tools"
)

// mountPublic registers the pages anybody reads.
func (h *handler) mountPublic(r chi.Router) {
	r.Get(publicPath, h.servePublic)
	r.Get(publicPath+"/@{publisher}/{connection}", h.servePublished)
}

// mountPublishing registers the administrator's page on a router that
// already requires one.
func (h *handler) mountPublishing(admin chi.Router) {
	admin.Get(publishingPath, h.servePublishing)
	admin.Post(publishingPath, h.postPublishing)
}

// publishedURL is the address of one published connection's page.
func publishedURL(publisher, name string) string {
	return publicPath + "/@" + url.PathEscape(publisher) + "/" + url.PathEscape(name)
}

// publicRow is a published connection as the pages show it.
type publicRow struct {
	// Address is how it is named: @PUBLISHER/NAME.
	Address, URL, Publisher, Name, Description string
	// Where says where its server is, in words. State is whether it can be
	// reached, for one on its publisher's machine, and empty otherwise.
	Where, State, StateClass string
	Tools                    int
	Published                string
}

func publicRowOf(p core.Published) publicRow {
	row := publicRow{
		Address: "@" + p.Publisher + "/" + p.Name, URL: publishedURL(p.Publisher, p.Name),
		Publisher: p.Publisher, Name: p.Name, Description: p.Description, Tools: p.Tools,
		Where:     "A server its publisher added by its address.",
		Published: p.At.UTC().Format(timeLayout),
	}
	if p.Relayed {
		row.Where, row.State, row.StateClass = "A server on its publisher's own machine, reached through their relay.", "connected", "ok"
		if !p.Online {
			row.State, row.StateClass = "not connected", ""
		}
	}
	return row
}

type publicData struct {
	Filter filterForm
	Rows   []publicRow
	Pager  pager
	// SignedIn is true for a person, who may add what is listed, and
	// SignIn is where anybody else signs in, to come back.
	SignedIn bool
	SignIn   string
}

// servePublic lists the published connections, to anybody.
func (h *handler) servePublic(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	list, page, total, err := fetchPage(pageNumber(r.URL.Query().Get("page")), publishedPerPage, func(limit, offset int) ([]core.Published, int, error) {
		v, err := h.core.PublishedConnections(r.Context(), actor(r), core.PublishedFilter{Query: query, Limit: limit, Offset: offset})
		return v.Connections, v.Total, err
	})
	if !h.answer(w, r, "listing the published connections failed", err) {
		return
	}
	data := publicData{
		Filter:   filterForm{Action: publicPath, Label: "Name, publisher or description", Query: query, Filtered: query != "", Target: publicPart},
		Pager:    newPager(publicPath, url.Values{"q": {query}}, page, publishedPerPage, total),
		SignedIn: signedIn(r),
		SignIn:   core.LoginPath + "?" + url.Values{"next": {publicPath}}.Encode(),
	}
	data.Pager.Target = publicPart
	for _, p := range list {
		data.Rows = append(data.Rows, publicRowOf(p))
	}
	show(h, w, h.t.public, h.view(r, "Published connections"), data)
}

// publicTool is a tool of a published connection. Its words are its
// server's.
type publicTool struct {
	Name, Title, Description string
	ReadOnly                 bool
}

// addInto is a namespace a person may add a published connection to, and
// the address its form is posted to there.
type addInto struct {
	Namespace, Action string
}

type publishedData struct {
	C      publicRow
	Tools  []publicTool
	Filter filterForm
	Pager  pager
	// Into are the namespaces the reader may add it to. SignedIn is true
	// for a person, and Own when they published it.
	Into          []addInto
	SignedIn, Own bool
	// SignIn is where a person who is not signed in signs in, to come back.
	// OwnURL is the connection's page, for its publisher.
	SignIn, OwnURL string
	// Field names the connection where it is added.
	Field map[string]any
	// Refused is true when adding it was refused, and the dialog is open
	// with why.
	Refused bool
}

// servePublished shows one published connection and its tools, to
// anybody, and to a person the way to add it.
func (h *handler) servePublished(w http.ResponseWriter, r *http.Request) {
	h.renderPublished(w, r, chi.URLParam(r, "publisher"), chi.URLParam(r, "connection"), "", "")
}

// renderPublished shows a published connection's page. name is what the
// form named it, and problem why adding it was refused, when it was.
func (h *handler) renderPublished(w http.ResponseWriter, r *http.Request, publisher, connection, name, problem string) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if problem != "" {
		query = ""
	}
	var view core.PublishedConnectionView
	tools, page, total, err := fetchPage(pageNumber(r.URL.Query().Get("page")), toolsPerPage, func(limit, offset int) ([]core.PublishedTool, int, error) {
		var err error
		view, err = h.core.PublishedConnection(r.Context(), actor(r), publisher, connection, core.ToolFilter{Query: query, Limit: limit, Offset: offset})
		return view.Tools, view.Total, err
	})
	if !h.answer(w, r, "reading a published connection failed", err) {
		return
	}
	row := publicRowOf(view.Connection)
	if name == "" {
		name = row.Name
	}
	data := publishedData{
		C:        row,
		Filter:   filterForm{Action: row.URL, Label: "Name or description", Query: query, Filtered: query != "", Target: publicToolsPart},
		Pager:    newPager(row.URL, url.Values{"q": {query}}, page, toolsPerPage, total),
		SignedIn: signedIn(r),
		Own:      signedIn(r) && actor(r).Person.Username == row.Publisher,
		SignIn:   core.LoginPath + "?" + url.Values{"next": {row.URL}}.Encode(),
		Field: map[string]any{
			"ID": "added-name", "Name": "name", "Label": "Name", "Value": name,
			"Autocomplete": "off", "Capitalize": "none", "MaxLength": 32, "Required": true,
			"Hint": "Its name where you add it. It starts the name of every tool, and cannot be changed later.",
		},
		Refused: problem != "",
	}
	data.Pager.Target = publicToolsPart
	if data.Own {
		data.OwnURL = connectionURL(row.Publisher, row.Name)
	}
	for _, ns := range view.Into {
		data.Into = append(data.Into, addInto{Namespace: "@" + ns, Action: connectionsURL(ns)})
	}
	for _, t := range tools {
		data.Tools = append(data.Tools, publicTool{Name: t.Name, Title: t.Title, Description: short(t.Description, descriptionShown), ReadOnly: t.ReadOnly})
	}
	v := h.view(r, row.Address)
	v.Crumb = &crumb{Title: "Published connections", URL: publicPath}
	v.Error = problem
	v.address = row.URL
	show(h, w, h.t.published, v, data)
}

// postPublished adds the published connection address names, @PUBLISHER/
// NAME, to the namespace in the request's address. The form is on the
// published connection's page, which is where a refusal is shown.
func (h *handler) postPublished(w http.ResponseWriter, r *http.Request, namespace, address string) {
	publisher, connection, _ := strings.Cut(strings.TrimPrefix(address, "@"), "/")
	name := strings.TrimSpace(r.PostFormValue("name"))
	added, err := h.core.AddPublished(r.Context(), actor(r), namespace, publisher, connection, name)
	h.settle(w, r, err, change{
		what:  "published connection added",
		attrs: []any{"namespace", namespace, "connection", added.Connection.Name, "published", address},
		again: func(problem string) {
			r.URL.RawQuery = ""
			h.renderPublished(w, r, publisher, connection, name, problem)
		},
		to: connectionURL(namespace, added.Connection.Name), notice: noticePublishedAdded,
	})
}

// postPublish publishes a connection, or changes what its description
// says when it is published already.
func (h *handler) postPublish(w http.ResponseWriter, r *http.Request) {
	h.changeConnection(w, r, "connection published", "", noticePublished, func(namespace string, c core.ConnectionRef) error {
		return h.core.Publish(r.Context(), actor(r), namespace, c, r.PostFormValue("description"))
	})
}

// postUnpublish stops publishing a connection.
func (h *handler) postUnpublish(w http.ResponseWriter, r *http.Request) {
	h.changeConnection(w, r, "connection unpublished", "", noticeUnpublished, func(namespace string, c core.ConnectionRef) error {
		_, err := h.core.Unpublish(r.Context(), actor(r), namespace, c)
		return err
	})
}

type publishingData struct {
	On        bool
	Published int
}

// servePublishing shows whether people may publish, and how many
// connections are published.
func (h *handler) servePublishing(w http.ResponseWriter, r *http.Request) {
	h.renderPublishing(w, r, "")
}

func (h *handler) renderPublishing(w http.ResponseWriter, r *http.Request, problem string) {
	p, err := h.core.Publishing(r.Context(), actor(r))
	if !h.answer(w, r, "reading publishing failed", err) {
		return
	}
	v := h.adminView(r, "Public connections", publishingPath)
	v.Error = problem
	show(h, w, h.t.publishing, v, publishingData{On: p.PeopleMayPublish, Published: p.Published})
}

// postPublishing turns publishing on or off.
func (h *handler) postPublishing(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	on := r.PostFormValue("people") == "1"
	h.settle(w, r, h.core.SetPublishing(r.Context(), actor(r), on), change{
		what:  "publishing changed",
		attrs: []any{"people_may_publish", on},
		again: func(problem string) { h.renderPublishing(w, r, problem) },
		to:    publishingPath, notice: noticePublishingSaved,
	})
}
