package mcptest

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Sets names the made-up servers NewSet offers, in order.
func Sets() []string {
	names := make([]string, 0, len(sets))
	for name := range sets {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// NewSet returns a server, not listening, that offers the tools of the
// made-up server name: notes, tickets, calendar or files. Serve its
// Handler. Its tools answer with their arguments and do nothing.
func NewSet(name string) (*Server, error) {
	tools, ok := sets[name]
	if !ok {
		return nil, fmt.Errorf("mcptest: there is no set %q; the sets are %s", name, strings.Join(Sets(), ", "))
	}
	s := bare(name)
	for _, t := range tools {
		copied := *t
		s.Describe(&copied)
	}
	return s, nil
}

// SetsHandler serves each server of sets at /NAME/mcp, so one address
// offers several made-up servers. A server whose name is in tokens wants
// that bearer token.
func SetsHandler(names []string, tokens map[string]string) (http.Handler, error) {
	for name := range tokens {
		if !slices.Contains(names, name) {
			return nil, fmt.Errorf("mcptest: a token is given for %q, which is not served", name)
		}
	}
	mux := http.NewServeMux()
	for _, name := range names {
		s, err := NewSet(name)
		if err != nil {
			return nil, err
		}
		s.RequireToken(tokens[name])
		mux.Handle("/"+name+"/mcp", s.Handler())
	}
	return mux, nil
}

func text(about string) map[string]any {
	return map[string]any{"type": "string", "description": about}
}

func args(required []string, props map[string]any) map[string]any {
	req := make([]any, 0, len(required))
	for _, r := range required {
		req = append(req, r)
	}
	return map[string]any{"type": "object", "required": req, "properties": props}
}

// hint returns the annotations of a tool that only reads, or of one that
// destroys, or of neither.
func hint(kind string) *mcp.ToolAnnotations {
	yes, no := true, false
	switch kind {
	case "read":
		return &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &no}
	case "destroy":
		return &mcp.ToolAnnotations{DestructiveHint: &yes, OpenWorldHint: &no}
	default:
		return &mcp.ToolAnnotations{DestructiveHint: &no, OpenWorldHint: &no}
	}
}

func tool(name, title, about, kind string, input map[string]any) *mcp.Tool {
	return &mcp.Tool{Name: name, Title: title, Description: about, InputSchema: input, Annotations: hint(kind)}
}

// sets are the made-up servers: tools with names, titles, arguments and
// hints like a real server's.
var sets = map[string][]*mcp.Tool{
	"notes": {
		tool("search_notes", "Search notes", "Finds the notes whose title or text holds the words given.", "read",
			args([]string{"query"}, map[string]any{"query": text("The words to look for."), "limit": map[string]any{"type": "integer", "description": "The most notes to return.", "default": 20}})),
		tool("read_note", "Read a note", "Returns a note's title and text.", "read",
			args([]string{"id"}, map[string]any{"id": text("The note's id.")})),
		tool("write_note", "Write a note", "Writes a new note, or replaces the text of one that exists.", "",
			args([]string{"title", "text"}, map[string]any{"id": text("The note to replace. A new note when left out."), "title": text("The note's title."), "text": text("The note's text, in Markdown.")})),
		tool("delete_note", "Delete a note", "Deletes a note. It cannot be brought back.", "destroy",
			args([]string{"id"}, map[string]any{"id": text("The note's id.")})),
	},
	"tickets": {
		tool("list_tickets", "List tickets", "Lists the tickets of a project, newest first.", "read",
			args([]string{"project"}, map[string]any{"project": text("The project's key, such as WEB."), "state": map[string]any{"type": "string", "description": "Which tickets.", "enum": []any{"open", "closed", "all"}, "default": "open"}})),
		tool("open_ticket", "Open a ticket", "Opens a ticket in a project. Everyone who follows the project is told.", "",
			args([]string{"project", "title"}, map[string]any{"project": text("The project's key."), "title": text("What is wrong, in a line."), "body": text("More about it, in Markdown.")})),
		tool("comment", "Comment on a ticket", "Adds a comment to a ticket. Everyone who follows the ticket is told.", "",
			args([]string{"ticket", "text"}, map[string]any{"ticket": text("The ticket, such as WEB-12."), "text": text("The comment, in Markdown.")})),
		tool("close_ticket", "Close a ticket", "Closes a ticket, saying why.", "",
			args([]string{"ticket", "reason"}, map[string]any{"ticket": text("The ticket, such as WEB-12."), "reason": map[string]any{"type": "string", "enum": []any{"done", "duplicate", "wont-do"}}})),
	},
	"calendar": {
		tool("list_events", "List events", "Lists the events between two times.", "read",
			args([]string{"from", "to"}, map[string]any{"from": text("The start, as an RFC 3339 time."), "to": text("The end, as an RFC 3339 time.")})),
		tool("create_event", "Create an event", "Creates an event and invites the people named. They are sent an invitation.", "",
			args([]string{"title", "start", "minutes"}, map[string]any{
				"title": text("The event's title."), "start": text("When it starts, as an RFC 3339 time."),
				"minutes": map[string]any{"type": "integer", "description": "How long it lasts."},
				"invite":  map[string]any{"type": "array", "description": "Who to invite, by address.", "items": map[string]any{"type": "string"}},
			})),
		tool("cancel_event", "Cancel an event", "Cancels an event and tells everyone invited.", "destroy",
			args([]string{"id"}, map[string]any{"id": text("The event's id."), "message": text("What to tell those invited.")})),
	},
	"files": {
		tool("list_files", "List files", "Lists the files in a folder.", "read",
			args([]string{"folder"}, map[string]any{"folder": text("The folder, such as /reports.")})),
		tool("read_file", "Read a file", "Returns a file's content as text.", "read",
			args([]string{"path"}, map[string]any{"path": text("The file's path.")})),
		tool("write_file", "Write a file", "Writes a file, replacing one that is there.", "",
			args([]string{"path", "content"}, map[string]any{"path": text("The file's path."), "content": text("What to write.")})),
		tool("delete_file", "Delete a file", "Deletes a file. It cannot be brought back.", "destroy",
			args([]string{"path"}, map[string]any{"path": text("The file's path.")})),
	},
}
