// Package gatewaytest sets up the gateway for tests: a service that may
// reach servers on the test's own machine, with a key made for the test,
// and the steps that put a tool in front of an agent.
package gatewaytest

import (
	"crypto/rand"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
	"github.com/jlrickert/toolrack/internal/netguard"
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
	svc := gateway.New(env.Pool, opts)
	t.Cleanup(svc.Close)
	return svc
}

// Connect adds a connection to upstream for a user, with the token the
// server requires if it requires one, and lists its tools.
func Connect(t testing.TB, svc *gateway.Service, userID int64, name string, upstream *mcptest.Server) gateway.Connection {
	t.Helper()
	n := gateway.NewConnection{Name: name, Address: upstream.URL}
	if token := upstream.Token(); token != "" {
		n.Credential = gateway.Credential{Kind: gateway.AuthBearer, Value: token}
	}
	c, err := svc.CreateConnection(t.Context(), userID, n)
	require.NoError(t, err)
	_, err = svc.Refresh(t.Context(), userID, c.ID)
	require.NoError(t, err)
	return c
}

// Tool returns the tool of a connection with the given name, as it is now.
func Tool(t testing.TB, svc *gateway.Service, c gateway.Connection, name string) gateway.Tool {
	t.Helper()
	tools, _, err := svc.Tools(t.Context(), c.UserID, c.ID, gateway.ToolFilter{})
	require.NoError(t, err)
	for _, tool := range tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("connection %q has no tool %q", c.Name, name)
	return gateway.Tool{}
}

// SetMode gives tools of a connection a mode, as their owner would after
// reading each one's current definition.
func SetMode(t testing.TB, svc *gateway.Service, c gateway.Connection, mode string, names ...string) {
	t.Helper()
	changes := make([]gateway.ModeChange, 0, len(names))
	for _, name := range names {
		tool := Tool(t, svc, c, name)
		changes = append(changes, gateway.ModeChange{Seen: gateway.Seen{ToolID: tool.ID, Hash: tool.Hash}, Mode: mode})
	}
	changed, stale, err := svc.SetModes(t.Context(), c.UserID, c.ID, changes)
	require.NoError(t, err)
	require.Equal(t, len(names), changed)
	require.Zero(t, stale)
}
