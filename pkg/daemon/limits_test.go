package daemon_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/server"
)

// Three packages each wait for the next one in. Each has to give up before
// whoever is waiting on it does, or a slow tool is reported as a broken
// connection instead of as a slow tool.
func TestTimeoutsNest(t *testing.T) {
	require.Less(t, gateway.DefaultListTimeout, gateway.DefaultCallTimeout)
	require.Less(t, gateway.DefaultCallTimeout, server.RequestTimeout,
		"a call ends before the request that carries it")
	require.Less(t, server.RequestTimeout, api.MCPTimeout,
		"the server answers before the CLI stops waiting")
}

// What the server takes from an agent, an agent's call fits in.
func TestSizesNest(t *testing.T) {
	require.Less(t, gateway.MaxArguments, api.MaxMCPRequest)
}
