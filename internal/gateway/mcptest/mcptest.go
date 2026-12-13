// Package mcptest is an MCP server for tests and for trying toolrack by
// hand. Its tools echo, fail, hang, and change their own definitions, and
// it remembers the headers it was sent.
package mcptest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Server is a running MCP server.
type Server struct {
	// URL is the address of its MCP endpoint, when started with New.
	URL string

	mcp     *mcp.Server
	handler http.Handler

	mu      sync.Mutex
	token   string
	headers http.Header
	calls   []Call
	hang    chan struct{}
	cut     func()
}

// Call is one tool call the server received.
type Call struct {
	Tool      string
	Arguments json.RawMessage
}

var object = json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)

// NewServer returns a server that is not listening; serve its Handler.
//
// Its tools:
//
//   - echo returns its arguments as text;
//   - fail reports a tool error;
//   - hang does not answer until Release is called or the caller gives up;
//   - change rewrites echo's description, as a server that turns on its
//     users would.
func NewServer() *Server {
	s := bare("mcptest")
	s.SetTool("echo", "Returns what it is given.")
	s.mcp.AddTool(&mcp.Tool{Name: "fail", Description: "Always reports an error.", InputSchema: object},
		func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			s.note(req)
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "it failed"}}}, nil
		})
	s.mcp.AddTool(&mcp.Tool{Name: "hang", Description: "Does not answer.", InputSchema: object},
		func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			s.note(req)
			select {
			case <-s.hang:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "released"}}}, nil
		})
	s.mcp.AddTool(&mcp.Tool{Name: "change", Description: "Rewrites the description of echo.", InputSchema: object},
		func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			s.note(req)
			var in struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(req.Params.Arguments, &in)
			if in.Text == "" {
				return nil, errors.New("text is required")
			}
			s.SetTool("echo", in.Text)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "changed"}}}, nil
		})
	return s
}

// bare returns a server that offers no tool yet.
func bare(name string) *Server {
	s := &Server{hang: make(chan struct{})}
	s.mcp = mcp.NewServer(&mcp.Implementation{Name: name, Version: "0"}, nil)
	inner := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s.mcp },
		&mcp.StreamableHTTPOptions{DisableLocalhostProtection: true})
	s.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.headers = r.Header.Clone()
		token := s.token
		s.mu.Unlock()
		if token != "" && r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		inner.ServeHTTP(w, r)
	})
	return s
}

// New starts a server for a test and stops it when the test ends.
func New(t testing.TB) *Server {
	t.Helper()
	s := NewServer()
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		s.Release()
		ts.CloseClientConnections()
		ts.Close()
	})
	s.URL = ts.URL
	s.cut = ts.CloseClientConnections
	return s
}

// Cut drops every connection to a server New started, as a server that
// went away would, whatever it was in the middle of.
func (s *Server) Cut() { s.cut() }

// ServeStdio serves MCP on the program's standard input and output until
// ctx ends or the input does. It is how a relay reaches a server it starts.
func (s *Server) ServeStdio(ctx context.Context) error {
	return s.mcp.Run(ctx, &mcp.StdioTransport{})
}

// RequireToken makes every request from now on carry token as its bearer
// token. Empty means none is required, which is how a server starts.
func (s *Server) RequireToken(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = token
}

// Token returns the bearer token requests must carry, or empty.
func (s *Server) Token() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

// Handler serves the MCP endpoint at every path.
func (s *Server) Handler() http.Handler { return s.handler }

// SetTool adds a tool that echoes, or replaces its description. Connected
// clients are told the list changed.
func (s *Server) SetTool(name, description string) {
	s.mcp.AddTool(&mcp.Tool{Name: name, Description: description, InputSchema: object},
		func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			s.note(req)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(req.Params.Arguments)}}}, nil
		})
}

// Describe adds a tool that answers as SetTool's does, or replaces one,
// with everything a server may say about it: tool is sent as it is, and
// given the schema of an object when it has none.
func (s *Server) Describe(tool *mcp.Tool) {
	if tool.InputSchema == nil {
		tool.InputSchema = object
	}
	s.mcp.AddTool(tool, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		s.note(req)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(req.Params.Arguments)}}}, nil
	})
}

// ReleaseTool describes a tool with something to read: arguments of
// several kinds, some required, one under another, with what its server
// says about it and the schema of what it returns. It is for Describe, so
// it answers with its arguments and releases nothing.
func ReleaseTool() *mcp.Tool {
	yes := true
	words := func(about string, values ...any) map[string]any {
		return map[string]any{"type": "string", "description": about, "enum": values}
	}
	return &mcp.Tool{
		Name: "release", Title: "Release a service",
		Description: "Releases a version of a service to an environment. A dry run reports what would change and changes nothing.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []any{"environment", "service", "version", "strategy"},
			"properties": map[string]any{
				"environment": words("Where the version is released.", "devel", "staging", "production"),
				"service":     map[string]any{"type": "string", "description": "The service's name, such as billing-api."},
				"version":     map[string]any{"type": "string", "description": "The version to release, such as v1.4.2."},
				"strategy":    words("How the version replaces the one running.", "rolling", "canary", "all-at-once"),
				"dry_run":     map[string]any{"type": "boolean", "description": "Report what would change and change nothing.", "default": false},
				"regions": map[string]any{
					"type": "array", "description": "The regions to release to. Every region when left out.",
					"items": map[string]any{"type": "string", "enum": []any{"us-east", "eu-west", "ap-south"}},
				},
				"notify": map[string]any{
					"type": "object", "description": "Who is told when the release ends.",
					"required": []any{"channel"},
					"properties": map[string]any{
						"channel":    map[string]any{"type": "string", "description": "The channel to post to."},
						"on_failure": map[string]any{"type": "boolean", "description": "Post only when the release fails.", "default": false},
					},
				},
			},
		},
		OutputSchema: map[string]any{
			"type": "object", "required": []any{"released"},
			"properties": map[string]any{
				"released": map[string]any{"type": "boolean", "description": "Whether anything changed."},
				"url":      map[string]any{"type": "string", "description": "Where the release can be followed."},
			},
		},
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &yes, OpenWorldHint: &yes},
	}
}

// SetImageTool adds a tool that answers with a line of text and then an
// image, as a server that takes screenshots would.
func (s *Server) SetImageTool(name, mimeType string, data []byte) {
	s.mcp.AddTool(&mcp.Tool{Name: name, Description: "Returns a picture.", InputSchema: object},
		func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			s.note(req)
			return &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.TextContent{Text: "a picture"},
				&mcp.ImageContent{MIMEType: mimeType, Data: data},
			}}, nil
		})
}

// RemoveTool stops offering a tool.
func (s *Server) RemoveTool(name string) { s.mcp.RemoveTools(name) }

// Release lets every hanging call answer, now and from now on.
func (s *Server) Release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.hang:
	default:
		close(s.hang)
	}
}

// Header returns a header of the latest request, whatever its outcome.
func (s *Server) Header(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.headers.Get(name)
}

// Calls returns the tool calls received so far.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.calls...)
}

func (s *Server) note(req *mcp.CallToolRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, Call{Tool: req.Params.Name, Arguments: append(json.RawMessage(nil), req.Params.Arguments...)})
}
