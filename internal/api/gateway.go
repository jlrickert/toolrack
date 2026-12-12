package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/httpauth"
)

// MCPPath is where an agent reaches its owner's tools: an MCP server over
// streamable HTTP.
const MCPPath = "/api/v1/mcp"

// CapGateway: the server answers MCP at MCPPath. `toolrack mcp` needs it.
const CapGateway = "gateway"

// RackHeader names the rack a request to MCPPath asks to be served, as
// @namespace/rack or, for one of the caller's own, the rack's name alone.
// Without it a request is served the rack an access token that cannot
// manage was made for, or the caller's default rack.
//
// It is a header of the HTTP request and not part of an MCP message, so
// nothing an agent says changes the rack it is served: whoever starts the
// agent chooses it.
const RackHeader = "Toolrack-Rack"

// CapRacks: a namespace has racks, managed below NamespacesPath, and
// MCPPath serves the one RackHeader names. `toolrack mcp` needs it to
// serve any rack but the default.
const CapRacks = "racks"

// ProjectHeader names the project the agent works in, by the key the CLI
// that serves it made. The tools of that project's servers are then served
// beside the rack's. Like RackHeader it is the request's, and nothing an
// agent says sets it.
const ProjectHeader = "Toolrack-Project"

// maxProjectKey bounds what is read as a project's key.
const maxProjectKey = 64

// MaxMCPRequest bounds one MCP message from an agent. The CLI holds an
// agent to the same limit, so a message it accepts is one the server takes.
const MaxMCPRequest = 2 << 20

// GatewayOptions configures the agent endpoint.
type GatewayOptions struct {
	Core *core.Service
	// Version is the server's version, which it tells agents.
	Version string
	Logger  *slog.Logger
}

// MountGateway returns a function that registers the agent endpoint.
//
// Every request is answered by a server built for it, holding exactly the
// tools the caller is offered at that moment. Nothing is kept between
// requests, so a tool turned off a second ago is gone from the next one, and a
// revoked token stops working at once.
func MountGateway(opts GatewayOptions) func(chi.Router) {
	e := &agentEndpoint{core: opts.Core, version: opts.Version, log: opts.Logger}
	if e.log == nil {
		e.log = slog.New(slog.DiscardHandler)
	}
	e.mcp = mcp.NewStreamableHTTPHandler(e.serverFor, &mcp.StreamableHTTPOptions{
		Stateless:           true,
		JSONResponse:        true,
		MaxRequestBodyBytes: MaxMCPRequest,
		// That check guards servers anyone on the machine can use. This one
		// answers nobody without a token or a session, and it would refuse
		// every request that comes through a reverse proxy on the same host.
		DisableLocalhostProtection: true,
	})
	return func(r chi.Router) {
		r.With(httpauth.RequireUserNoRedirect).Handle(MCPPath, e)
	}
}

// agentEndpoint answers MCP for whoever a request is from.
type agentEndpoint struct {
	core    *core.Service
	version string
	log     *slog.Logger
	// mcp speaks the protocol. It asks serverFor for the server to answer
	// each request with.
	mcp http.Handler
}

// caller is who a request is from and what they are offered, read once
// when the request arrives.
type caller struct {
	// who is the actor as this endpoint sees everyone: served one rack.
	who     core.Actor
	offered []core.Tool
}

type callerKey struct{}

func (e *agentEndpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Whoever a request here is from, it is served one rack, and reads and
	// calls and no more: this is the door agents use.
	//
	// The rack is named once, here, by the request and by nothing in it.
	named := r.Header.Values(RackHeader)
	if len(named) > 1 {
		e.problem(w, http.StatusBadRequest, ProblemInvalid, "A request names one rack: "+RackHeader+" was sent more than once.")
		return
	}
	var address string
	if len(named) == 1 {
		// A header that is there and names nothing is a mistake where the
		// agent was started, and is not read as "the default".
		if address = strings.TrimSpace(named[0]); address == "" {
			e.problem(w, http.StatusBadRequest, ProblemInvalid, RackHeader+" names no rack.")
			return
		}
	}
	projects := r.Header.Values(ProjectHeader)
	if len(projects) > 1 || (len(projects) == 1 && len(projects[0]) > maxProjectKey) {
		e.problem(w, http.StatusBadRequest, ProblemInvalid, "A request names one project: "+ProjectHeader+" was sent more than once, or is too long.")
		return
	}
	project := ""
	if len(projects) == 1 {
		project = strings.TrimSpace(projects[0])
	}
	who, err := e.core.ServeProject(r.Context(), actor(r), address, project)
	switch {
	case errors.Is(err, core.ErrFrozen):
		e.problem(w, http.StatusForbidden, ProblemRefused, "This rack's namespace is frozen. No agent is served from it until it is thawed.")
		return
	case errors.Is(err, core.ErrRefused):
		e.problem(w, http.StatusForbidden, ProblemRefused, "This access token was made for another rack, and is served no other.")
		return
	case errors.Is(err, core.ErrNotFound):
		e.problem(w, http.StatusNotFound, ProblemNotFound, "There is no such rack here.")
		return
	case err != nil:
		e.log.Error("choose the rack to serve", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	c := caller{who: who}
	if c.offered, err = e.core.OfferedTools(r.Context(), c.who); err != nil {
		e.log.Error("list offered tools", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	e.mcp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, c)))
}

// problem answers a request that is served no rack, as the REST API says
// what went wrong.
func (e *agentEndpoint) problem(w http.ResponseWriter, code int, name, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(Problem{Error: name, Message: message})
}

// serverFor builds the MCP server that answers one request: the caller's
// tools, and nothing else.
// agentInstructions is what an agent is told when it connects. The words
// are toolrack's own and the same for everyone: nothing of a rack, a
// person, or an upstream server is in them.
const agentInstructions = "These tools come from toolrack, which a person set up for you. " +
	"The list is what that person offers this session, and it can change while you work. " +
	"Some calls run at once. A call that is answered as needing a draft did not run: put it into a draft with the draft tools, and tell the person, who reads the draft and applies it. " +
	"Do not run the `toolrack` command or call toolrack's API yourself: signing in, choosing a rack, setting a tool's mode and raising a tool are the person's to do. Ask them."

func (e *agentEndpoint) serverFor(r *http.Request) *mcp.Server {
	c, _ := r.Context().Value(callerKey{}).(caller)
	server := mcp.NewServer(&mcp.Implementation{Name: "toolrack", Version: e.version},
		&mcp.ServerOptions{
			Instructions: agentInstructions,
			Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
			// The list is one person's, and changes when they say so:
			// nothing between the server and the agent may keep it.
			SetCacheable: func(_ context.Context, _ mcp.Request, cache *mcp.Cacheable) {
				cache.TTLMs, cache.CacheScope = 0, "private"
			},
		})
	call := func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return e.call(ctx, c, req)
	}
	for _, t := range c.offered {
		e.addTool(server, t, call)
	}
	return server
}

// call runs one tool for the caller. An error it returns is shown to the
// agent, so it says nothing of the cause.
func (e *agentEndpoint) call(ctx context.Context, c caller, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	res, err := e.core.CallTool(ctx, c.who, req.Params.Name, req.Params.Arguments)
	switch {
	case errors.Is(err, core.ErrNoSuchTool):
		return nil, fmt.Errorf("unknown tool %q", req.Params.Name)
	case errors.Is(err, core.ErrArguments):
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil
	case err != nil:
		e.log.Error("call a tool", "error", err)
		return nil, errors.New("internal error")
	}
	return res, nil
}

// addTool registers one tool. Its definition is an upstream server's own
// text, checked when it was cataloged; should the SDK still reject it, the
// tool is left out rather than taking the request down.
func (e *agentEndpoint) addTool(server *mcp.Server, t core.Tool, call mcp.ToolHandler) {
	defer func() {
		if r := recover(); r != nil {
			e.log.Warn("a tool could not be offered", "connection", t.ConnectionID, "tool", t.ID, "reason", fmt.Sprint(r))
		}
	}()
	server.AddTool(&mcp.Tool{Name: t.FullName, Title: t.Title, Description: t.Description, InputSchema: t.Schema}, call)
}
