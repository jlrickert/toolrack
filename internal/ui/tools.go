package ui

import (
	"net/http"
	"strconv"

	"github.com/jlrickert/toolrack/internal/core"
)

// A tool's own page says everything its server says about it. The same
// content is what a list of tools shows under a tool's row when it is
// opened there, asked for when it is first opened.

const (
	// toolPart is the part that holds what a server says about a tool. A
	// list has it once for each tool: see partOf.
	toolPart = "tool"
	// toolAbout is how much of a tool's description its details show.
	toolAbout = 4000
)

// toolURL is the address of one tool of a connection.
func toolURL(namespace, connection string, tool int64) string {
	return connectionURL(namespace, connection) + "/tools/" + strconv.FormatInt(tool, 10)
}

// more is the row under a tool's row in a list, which opens to what the
// tool's page says: ID is the id of the element the details are put in,
// and URL where they are read.
type more struct{ ID, URL string }

func moreOf(namespace, connection string, tool int64) more {
	return more{ID: toolPart + keySeparator + strconv.FormatInt(tool, 10), URL: toolURL(namespace, connection, tool)}
}

// toolData is everything a server says about one tool.
type toolData struct {
	Name, Title string
	// About is the server's description.
	About string
	// Claims are what the server says calling the tool does, each in a few
	// words. Nobody checks them.
	Claims []string
	// Takes is the fields of a call's arguments, and Returns those of its
	// result; Described says the server sent a schema of the result.
	Takes, Returns schemaFields
	Described      bool
	// Schema is the two schemas as the server sent them, laid out; Cut
	// says there is more of one than is shown.
	Schema, Output string
	Cut, OutputCut bool
	Missing        bool
}

// claimsOf words what a server says calling a tool does. What it left
// unsaid is left out: unsaid is not no.
func claimsOf(t core.Tool) []string {
	var out []string
	if t.ReadOnly {
		out = append(out, "says it only reads")
	}
	// The next two are said of a tool that changes something.
	if d := t.Destructive; d != nil && !t.ReadOnly {
		if *d {
			out = append(out, "says it may delete or overwrite")
		} else {
			out = append(out, "says it only adds")
		}
	}
	if t.Idempotent && !t.ReadOnly {
		out = append(out, "says repeating a call changes nothing more")
	}
	if o := t.OpenWorld; o != nil {
		if *o {
			out = append(out, "says it reaches outside its own system")
		} else {
			out = append(out, "says it stays inside its own system")
		}
	}
	return out
}

// serveTool shows one tool of a connection: the page, or for a list of
// tools the details alone.
func (h *handler) serveTool(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "tool")
	if !ok {
		http.NotFound(w, r)
		return
	}
	namespace, name := namespaceIn(r), connectionIn(r)
	view, err := h.core.Tool(r.Context(), actor(r), namespace, core.ByName(name), "", id)
	if !h.answer(w, r, "reading a tool failed", err) {
		return
	}
	t := view.Tool
	data := toolData{
		Name: t.Name, Title: t.Title, About: short(t.Description, toolAbout), Claims: claimsOf(t),
		Takes: fieldsOf(t.Schema), Returns: fieldsOf(t.OutputSchema), Described: len(t.OutputSchema) > 0,
		Missing: t.Missing(),
	}
	data.Schema, data.Cut = schemaText(t.Schema)
	if data.Described {
		data.Output, data.OutputCut = schemaText(t.OutputSchema)
	}
	v := h.userView(r, t.Name, namespace, connectionsURL(namespace))
	v.Crumb = &crumb{Title: name, URL: connectionURL(namespace, name)}
	show(h, w, h.t.tool, v, data)
}
