package relayclient

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParse(t *testing.T) {
	c, err := Parse([]byte(`
name: laptop
servers:
  files:
    command: npx
    args: ["-y", "server"]
    cwd: ~/src
    env: {MODE: plain}
    env_from: [GITHUB_TOKEN]
    max_concurrent: 2
  notes:
    url: http://127.0.0.1:3000/mcp
    headers_from_env: {Authorization: NOTES_AUTH}
    tools: {allow: ["read_*"], deny: ["read_secret"]}
`))
	require.NoError(t, err)
	require.Equal(t, "laptop", c.Name)
	require.Equal(t, []string{"files", "notes"}, c.Names())
	require.Equal(t, 2, c.Servers["files"].concurrent())
	require.Equal(t, defaultConcurrent, c.Servers["notes"].concurrent())
	require.Equal(t, "/home/tester/src", c.Servers["files"].directory("/home/tester"))

	f := c.Servers["notes"].Tools
	require.True(t, f.Offers("read_note"))
	require.False(t, f.Offers("read_secret"), "deny wins")
	require.False(t, f.Offers("write_note"), "not allowed")
	require.True(t, Filter{}.Offers("anything"))
	require.False(t, Filter{Deny: []string{"*"}}.Offers("anything"))
}

func TestParseRefuses(t *testing.T) {
	//nolint:gosec // files that are refused, not credentials
	for name, file := range map[string]string{
		"nothing":            ``,
		"no servers":         `name: laptop`,
		"an unknown key":     "servers:\n  a: {command: x, shell: true}",
		"an unknown top key": "servers:\n  a: {command: x}\nserver: b",
		"a bad relay name":   "name: My Laptop\nservers:\n  a: {command: x}",
		"a bad server name":  "servers:\n  My_Server: {command: x}",
		"neither":            "servers:\n  a: {}",
		"both":               "servers:\n  a: {command: x, url: http://127.0.0.1/}",
		"headers on command": "servers:\n  a: {command: x, headers_from_env: {A: B}}",
		"args on url":        "servers:\n  a: {url: http://127.0.0.1/, args: [x]}",
		"a file url":         "servers:\n  a: {url: file:///etc/passwd}",
		"a password in url":  "servers:\n  a: {url: http://me:secret@127.0.0.1/}",
		"a bad variable":     "servers:\n  a: {command: x, env_from: [A=B]}",
		"a bad header":       "servers:\n  a: {url: http://127.0.0.1/, headers_from_env: {\"A: B\": C}}",
		"a bad pattern":      "servers:\n  a: {command: x, tools: {deny: [\"[\"]}}",
		"too many at once":   "servers:\n  a: {command: x, max_concurrent: 1000}",
	} {
		_, err := Parse([]byte(file))
		require.Error(t, err, name)
	}

	var many strings.Builder
	many.WriteString("servers:\n")
	for i := range 33 {
		many.WriteString("  s" + strings.Repeat("a", i) + ": {command: x}\n")
	}
	_, err := Parse([]byte(many.String()))
	require.ErrorContains(t, err, "at most 32")
}

// A program gets what it needs to run and what the file names, and nothing
// else the relay was started with.
func TestEnvironmentIsScrubbed(t *testing.T) {
	s := Server{Env: map[string]string{"MODE": "plain", "PATH": "/opt/bin"}, EnvFrom: []string{"GITHUB_TOKEN", "NOT_SET"}}
	env := s.environment([]string{
		"PATH=/usr/bin", "HOME=/home/tester", "LC_ALL=C", "LANG=en",
		"GITHUB_TOKEN=passed-on", "TOOLRACK_TOKEN=kept-back", "AWS_SECRET_ACCESS_KEY=kept-back", "malformed",
	})
	require.Equal(t, []string{
		"GITHUB_TOKEN=passed-on", "HOME=/home/tester", "LANG=en", "LC_ALL=C", "MODE=plain", "PATH=/opt/bin",
	}, env)
}

func TestHostname(t *testing.T) {
	for host, want := range map[string]string{
		"laptop":                  "laptop",
		"Pats-MacBook-Pro.local":  "pats-macbook-pro",
		"work_station 2":          "work-station-2",
		"":                        "relay",
		"...":                     "relay",
		strings.Repeat("a", 40):   strings.Repeat("a", 32),
		"--x--":                   "x",
		"büro":                    "b-ro",
		strings.Repeat("ab-", 20): "ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab",
	} {
		require.Equal(t, want, Hostname(host), host)
	}
}
