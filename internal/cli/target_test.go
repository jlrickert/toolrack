package cli

import (
	"testing"

	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
)

func TestNormalizeServer(t *testing.T) {
	for in, want := range map[string]string{
		"https://mcp.example.com":        "https://mcp.example.com",
		"HTTPS://MCP.Example.com/":       "https://mcp.example.com",
		"mcp.example.com":                "https://mcp.example.com",
		"mcp.example.com:8443//":         "https://mcp.example.com:8443",
		" http://127.0.0.1:8080/ ":       "http://127.0.0.1:8080",
		"https://example.com/toolrack/":  "https://example.com/toolrack",
		"https://example.com/?x=1#there": "https://example.com",
		"":                               "",
	} {
		require.Equal(t, want, normalizeServer(in), in)
	}
}

func TestServerWhenNothingNamesOne(t *testing.T) {
	rt, err := toolkit.NewTestRuntime(t.TempDir(), "/home/tester", "tester")
	require.NoError(t, err)
	a := &app{rt: rt}
	server, source, err := a.resolveServer()
	require.NoError(t, err)
	require.Equal(t, api.DefaultServer, server)
	require.Equal(t, fromDefault, source)
	require.Equal(t, "https://toolrack.foldwise.ai", api.DefaultServer)

	// A saved file from before the server was remembered, keyed by an
	// address in another form, still loads, and its sign-in is found.
	require.NoError(t, rt.Mkdir("/home/tester/.local/state/foldwise/toolrack", 0o700, true))
	require.NoError(t, rt.WriteFile("/home/tester/.local/state/foldwise/toolrack/credentials.json",
		[]byte(`{"servers":{"https://MCP.example.com/":{"secret":"t","username":"ada"}}}`), 0o600))
	server, source, err = a.resolveServer()
	require.NoError(t, err)
	require.Equal(t, api.DefaultServer, server)
	require.Equal(t, fromDefault, source)
	require.Equal(t, "t", a.token("https://mcp.example.com"))

	// An empty config file names nothing.
	require.NoError(t, rt.Mkdir("/home/tester/.config/foldwise", 0o700, true))
	require.NoError(t, rt.WriteFile("/home/tester/.config/foldwise/toolrack.yaml", []byte("# nothing yet\n"), 0o600))
	_, source, err = a.resolveServer()
	require.NoError(t, err)
	require.Equal(t, fromDefault, source)
	require.NoError(t, rt.WriteFile("/home/tester/.config/foldwise/toolrack.yaml", []byte("server: MCP.example.com\n"), 0o600))
	server, source, err = a.resolveServer()
	require.NoError(t, err)
	require.Equal(t, "https://mcp.example.com", server)
	require.Equal(t, fromConfig, source)
}

func TestCheckBrowserURL(t *testing.T) {
	const server = "https://mcp.example.com"
	require.NoError(t, checkBrowserURL(server, "https://mcp.example.com/device"))
	require.NoError(t, checkBrowserURL(server, "https://MCP.example.com/device"))
	for _, bad := range []string{
		"http://mcp.example.com/device",          // another scheme
		"https://mcp.example.com.evil.example/",  // another host
		"https://mcp.example.com:8443/device",    // another port
		"https://mcp.example.com@evil.example/",  // a user, and another host
		"https://user@mcp.example.com/device",    // a user
		"file:///etc/passwd",                     // not the web
		"javascript:alert(1)",                    // not the web
		"https://mcp.example.com/device\nrm -rf", // a control character
		"--help",                                 // an option to the opener
		"",
	} {
		require.Error(t, checkBrowserURL(server, bad), "%q", bad)
	}
}
