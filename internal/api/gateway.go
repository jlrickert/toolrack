package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/gateway"
)

// MCPPath is where an agent reaches its owner's tools: an MCP server over
// streamable HTTP.
const MCPPath = "/api/v1/mcp"

// CapGateway: the server answers MCP at MCPPath. `toolrack mcp` needs it.
const CapGateway = "gateway"

// MaxMCPRequest bounds one MCP message from an agent. The CLI holds an
// agent to the same limit, so a message it accepts is one the server takes.
const MaxMCPRequest = 2 << 20

// GatewayOptions configures the agent endpoint.
type GatewayOptions struct {
	Gateway *gateway.Service
	// Version is the server's version, which it tells agents.
	Version string
	Logger  *slog.Logger
}

type offeredKey struct{}

// MountGateway returns a function that registers the agent endpoint.
//
// Every request is answered by a server built for it, holding exactly the
// tools the caller is offered at that moment. Nothing is kept between
// requests, so a tool hidden a second ago is gone from the next one, and a
// revoked token stops working at once.
func MountGateway(opts GatewayOptions) func(chi.Router) {
	log := opts.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	build := func(req *http.Request) *mcp.Server {
		user, _ := auth.UserFrom(req.Context())
		var tokenID int64
		if tok, ok := auth.TokenFrom(req.Context()); ok {
			tokenID = tok.ID
		}
		offered, _ := req.Context().Value(offeredKey{}).([]gateway.Tool)

		server := mcp.NewServer(&mcp.Implementation{Name: "toolrack", Version: opts.Version},
			&mcp.ServerOptions{
				Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
				// The list is one person's, and changes when they say so:
				// nothing between the server and the agent may keep it.
				SetCacheable: func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) {
					c.TTLMs, c.CacheScope = 0, "private"
				},
			})
		call := func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			res, err := opts.Gateway.Call(ctx, user.ID, tokenID, req.Params.Name, req.Params.Arguments)
			switch {
			case errors.Is(err, gateway.ErrNoSuchTool):
				return nil, fmt.Errorf("unknown tool %q", req.Params.Name)
			case errors.Is(err, gateway.ErrArguments):
				return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil
			case err != nil:
				// The text of this error goes to the agent, so it says nothing.
				log.Error("gateway call", "error", err)
				return nil, errors.New("internal error")
			}
			return res, nil
		}
		for _, t := range offered {
			addTool(server, t, call, log)
		}
		return server
	}

	handler := mcp.NewStreamableHTTPHandler(build, &mcp.StreamableHTTPOptions{
		Stateless:           true,
		JSONResponse:        true,
		MaxRequestBodyBytes: MaxMCPRequest,
		// That check guards servers anyone on the machine can use. This one
		// answers nobody without a token or a session, and it would refuse
		// every request that comes through a reverse proxy on the same host.
		DisableLocalhostProtection: true,
	})

	return func(r chi.Router) {
		// An agent is never sent to the sign-in page, whatever it accepts.
		signedIn := func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if _, ok := auth.UserFrom(req.Context()); !ok {
					w.Header().Set("WWW-Authenticate", "Bearer")
					http.Error(w, "Sign in first: this needs an access token.", http.StatusUnauthorized)
					return
				}
				next.ServeHTTP(w, req)
			})
		}
		r.With(signedIn, auth.RequireUser).Handle(MCPPath, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			user, _ := auth.UserFrom(req.Context())
			offered, err := opts.Gateway.OfferedTools(req.Context(), user.ID)
			if err != nil {
				log.Error("gateway: list offered tools", "error", err)
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			handler.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), offeredKey{}, offered)))
		}))
	}
}

// addTool registers one tool. Its definition is an upstream server's own
// text, checked when it was cataloged; should the SDK still reject it, the
// tool is left out rather than taking the request down.
func addTool(server *mcp.Server, t gateway.Tool, call mcp.ToolHandler, log *slog.Logger) {
	defer func() {
		if r := recover(); r != nil {
			log.Warn("gateway: a tool could not be offered", "connection", t.ConnectionID, "tool", t.ID, "reason", fmt.Sprint(r))
		}
	}()
	server.AddTool(&mcp.Tool{Name: t.FullName, Title: t.Title, Description: t.Description, InputSchema: t.Schema}, call)
}
