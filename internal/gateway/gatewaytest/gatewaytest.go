// Package gatewaytest sets up the gateway for tests: a service that may
// reach servers on the test's own machine, with a key made for the test,
// and the steps that put a tool in front of an agent.
package gatewaytest

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
	"github.com/jlrickert/toolrack/internal/netguard"
	"github.com/jlrickert/toolrack/internal/relay"
	"github.com/jlrickert/toolrack/internal/secretbox"
)

// Loopback lets a test reach the servers it started on its own machine,
// which the guard refuses by default.
var Loopback = netguard.Guard{Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}}

// Key returns a new random key. Tests never use a fixed one.
func Key(t testing.TB) []byte {
	t.Helper()
	key := make([]byte, secretbox.KeySize)
	_, err := rand.Read(key)
	require.NoError(t, err)
	return key
}

// Box returns a box that seals with a new key.
func Box(t testing.TB) *secretbox.Box {
	t.Helper()
	box, err := secretbox.New(Key(t), nil)
	require.NoError(t, err)
	return box
}

// New returns a gateway on env's database and clock, closed when the test
// ends. Where opts leaves the box out, it gets one with a new key. The
// guard is the caller's to give: a test that starts a server passes
// Loopback, and one that does not gets the guard toolrackd runs with.
func New(t testing.TB, env *authtest.Env, opts gateway.Options) *gateway.Service {
	t.Helper()
	if opts.Box == nil {
		opts.Box = Box(t)
	}
	opts.Clock = env.Clock
	if opts.SetupPoll == 0 {
		// Nothing a test did not ask for runs behind it.
		opts.SetupPoll = time.Hour
	}
	svc := gateway.New(env.Pool, opts)
	t.Cleanup(svc.Close)
	return svc
}

// Connect adds a connection to upstream for a namespace, with the token the
// server requires if it requires one, and lists its tools.
func Connect(t testing.TB, svc *gateway.Service, nsID int64, name string, upstream *mcptest.Server) gateway.Connection {
	t.Helper()
	n := gateway.NewConnection{Name: name, Address: upstream.URL}
	if token := upstream.Token(); token != "" {
		n.Credential = gateway.Credential{Kind: gateway.AuthBearer, Value: token}
	}
	c, err := svc.CreateConnection(t.Context(), nsID, n)
	require.NoError(t, err)
	_, err = svc.Refresh(t.Context(), nsID, c.ID)
	require.NoError(t, err)
	return c
}

// Connectors is the configuration that names service as the connector
// "test".
func Connectors(service *mcptest.Connector) []gateway.ConnectorConfig {
	return []gateway.ConnectorConfig{{Name: "test", URL: service.URL, Secret: service.Secret}}
}

// Host adds a hosted connection to the connector "test" for a person,
// signs its account in, and lists its tools.
func Host(t testing.TB, svc *gateway.Service, user auth.User, service *mcptest.Connector) gateway.Connection {
	t.Helper()
	ctx := t.Context()
	c, err := svc.AddHostedConnection(ctx, user.ID, "hosted", "test")
	require.NoError(t, err)
	_, err = svc.SetUpConnection(ctx, user.NamespaceID, c.ID, user.ID, "sign-in", map[string]string{"phone": "555 0100"})
	require.NoError(t, err)
	service.Finish()
	_, err = svc.Refresh(ctx, user.NamespaceID, c.ID)
	require.NoError(t, err)
	return c
}

// Tool returns the tool of a connection with the given name, as it is now,
// with its mode in the default rack.
func Tool(t testing.TB, svc *gateway.Service, c gateway.Connection, name string) gateway.Tool {
	t.Helper()
	return ToolIn(t, svc, c, 0, name)
}

// ToolIn is Tool with the tool's mode in the rack with the given id.
func ToolIn(t testing.TB, svc *gateway.Service, c gateway.Connection, rackID int64, name string) gateway.Tool {
	t.Helper()
	tools, _, err := svc.Tools(t.Context(), c.NamespaceID, c.ID, rackID, gateway.ToolFilter{})
	require.NoError(t, err)
	for _, tool := range tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("connection %q has no tool %q", c.Name, name)
	return gateway.Tool{}
}

// SetMode gives tools of a connection a mode in the default rack, as their
// owner would after reading each one's current definition.
func SetMode(t testing.TB, svc *gateway.Service, c gateway.Connection, mode string, names ...string) {
	t.Helper()
	SetModeIn(t, svc, c, 0, mode, names...)
}

// Include puts a connection in the rack with the given id, zero for the
// default rack, with a starting mode.
func Include(t testing.TB, svc *gateway.Service, c gateway.Connection, rackID int64, mode string) {
	t.Helper()
	require.NoError(t, svc.IncludeConnection(t.Context(), c.NamespaceID, rackID, c.ID, mode))
}

// SetModeIn is SetMode for the rack with the given id.
func SetModeIn(t testing.TB, svc *gateway.Service, c gateway.Connection, rackID int64, mode string, names ...string) {
	t.Helper()
	changes := make([]gateway.ModeChange, 0, len(names))
	for _, name := range names {
		tool := ToolIn(t, svc, c, rackID, name)
		changes = append(changes, gateway.ModeChange{Seen: gateway.Seen{ToolID: tool.ID, Hash: tool.Hash}, Mode: mode})
	}
	changed, stale, err := svc.SetModes(t.Context(), c.NamespaceID, c.ID, rackID, 0, changes)
	require.NoError(t, err)
	require.Equal(t, len(names), changed)
	require.Zero(t, stale)
}

// FakeRelay stands in for a connected relay. It offers servers that each
// have one tool, echo, which answers with its arguments.
type FakeRelay struct {
	*gateway.Relay
	mu sync.Mutex
	// description is echo's, which a test changes to change the tool.
	description string
	closed      string
	calls       int
	// Hold, when set, makes every call wait until its context ends.
	Hold bool
	// Tools are the tools each server has. Empty is echo alone.
	Tools []string
}

// AttachRelay connects a fake relay for a user, offering servers.
func AttachRelay(t testing.TB, svc *gateway.Service, userID int64, name string, servers ...string) *FakeRelay {
	t.Helper()
	f := &FakeRelay{description: "Answers with what it was given."}
	handle, err := svc.AttachRelay(t.Context(), userID, name, nil, f)
	require.NoError(t, err)
	f.Relay = handle
	t.Cleanup(handle.Detach)
	handle.Offer(servers)
	return f
}

// Connected returns the relays of a namespace that are connected now.
func Connected(t testing.TB, svc *gateway.Service, nsID int64) []gateway.RelayInfo {
	t.Helper()
	all, err := svc.Relays(t.Context(), nsID)
	require.NoError(t, err)
	var out []gateway.RelayInfo
	for _, r := range all {
		if r.Connected {
			out = append(out, r)
		}
	}
	return out
}

// Offered returns how many servers the relay a namespace knows by name
// offers now: none when it is not connected or not known.
func Offered(t testing.TB, svc *gateway.Service, nsID int64, name string) int {
	t.Helper()
	found, err := svc.Relay(t.Context(), nsID, name)
	if errors.Is(err, gateway.ErrNotFound) {
		return 0
	}
	require.NoError(t, err)
	n := 0
	for _, o := range found.Offers {
		if o.Offered {
			n++
		}
	}
	return n
}

// AttachProject connects a fake relay that forwards a project for a user,
// whose servers each have the tools named, and declares what the project's
// file would. It returns once the tools have the modes declared.
func AttachProject(t testing.TB, svc *gateway.Service, user auth.User, key string, tools []string, servers ...relay.Declared) *FakeRelay {
	t.Helper()
	f := &FakeRelay{description: "Answers with what it was given.", Tools: tools}
	handle, err := svc.AttachRelay(t.Context(), user.ID, "", &relay.Project{Key: key, Label: key}, f)
	require.NoError(t, err)
	f.Relay = handle
	t.Cleanup(handle.Detach)
	f.Declare(t, svc, user, key, servers...)
	return f
}

// Declare has the project's relay say again what its file holds, and
// waits until every tool of a server that is up has the mode declared for
// it. A custom tool whose rule cannot be used is draft.
func (f *FakeRelay) Declare(t testing.TB, svc *gateway.Service, user auth.User, key string, servers ...relay.Declared) {
	t.Helper()
	require.NoError(t, f.Relay.Declare(t.Context(), relay.Declare{Servers: servers}))
	f.mu.Lock()
	names := f.Tools
	f.mu.Unlock()
	if len(names) == 0 {
		names = []string{"echo"}
	}
	settled := func() bool {
		found, err := svc.Relay(t.Context(), user.NamespaceID, key)
		require.NoError(t, err)
		have := found.Servers
		if len(have) != len(servers) {
			return false
		}
		for _, want := range servers {
			if !want.Up {
				continue
			}
			modes := map[string]string{}
			for _, tool := range want.Tools {
				modes[tool.Name] = tool.Mode
			}
			for _, server := range have {
				if server.Name != want.Name {
					continue
				}
				if len(server.Tools) != len(names) {
					return false
				}
				for _, tool := range server.Tools {
					mode := modes[tool.Name]
					if mode == "" {
						mode = want.Mode
					}
					if tool.Mode != mode && (mode != gateway.ModeCustom || tool.Mode != gateway.ModeDraft) {
						return false
					}
				}
			}
		}
		return true
	}
	require.Eventually(t, settled, 10*time.Second, 5*time.Millisecond)
}

// Describe changes echo's description, as a server whose tool changed.
func (f *FakeRelay) Describe(description string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.description = description
}

// Closed returns the code the relay was closed with, or empty.
func (f *FakeRelay) Closed() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

// Calls returns how many calls reached the relay.
func (f *FakeRelay) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// ListTools is the relay's answer to a listing.
func (f *FakeRelay) ListTools(context.Context, string) ([]*mcp.Tool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	names := f.Tools
	if len(names) == 0 {
		names = []string{"echo"}
	}
	var out []*mcp.Tool
	for _, name := range names {
		out = append(out, &mcp.Tool{Name: name, Description: f.description, InputSchema: map[string]any{"type": "object"}})
	}
	return out, nil
}

// CallTool is the relay's answer to a call.
func (f *FakeRelay) CallTool(ctx context.Context, server, _ string, args json.RawMessage) (*mcp.CallToolResult, error) {
	f.mu.Lock()
	f.calls++
	hold := f.Hold
	f.mu.Unlock()
	if hold {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: server + ": " + string(args)}}}, nil
}

// Close records why the gateway ended the relay, and detaches it as the
// endpoint would.
func (f *FakeRelay) Close(code string) {
	f.mu.Lock()
	f.closed = code
	f.mu.Unlock()
	if f.Relay != nil {
		f.Detach()
	}
}

// Text returns the text of a result that holds one piece of text.
func Text(t testing.TB, res *mcp.CallToolResult) string {
	t.Helper()
	require.Len(t, res.Content, 1)
	tc, ok := res.Content[0].(*mcp.TextContent)
	require.True(t, ok)
	return tc.Text
}
