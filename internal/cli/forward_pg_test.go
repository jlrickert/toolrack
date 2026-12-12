package cli_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/cli"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
	"github.com/jlrickert/toolrack/internal/relayclient"
)

// answered runs a command for a person who types answer when asked.
func (h *harness) answered(answer string, args ...string) (stdout, stderr string, err error) {
	h.t.Helper()
	root := cli.NewRootCmd(h.rt, h.version, h.opts)
	var out, errOut strings.Builder
	root.SetIn(strings.NewReader(answer))
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	err = root.ExecuteContext(h.t.Context())
	return out.String(), errOut.String(), err
}

// forwarding is a person with one tool in their default rack, test__echo,
// and a project directory their CLI is in. The test binary is the MCP
// server a project's file starts.
type forwarding struct {
	site
	h       *harness
	exe     string
	project string
	secret  string
}

func newForwarding(t *testing.T) forwarding {
	t.Helper()
	f := forwarding{site: newSite(t, true), project: "/home/tester/work/app"}
	pat := f.env.User(t, "pat", false)
	f.secret, _ = f.env.CLISignIn(t, pat.ID, "laptop")
	c := gatewaytest.Connect(t, f.gw, pat.NamespaceID, "test", mcptest.New(t))
	gatewaytest.SetMode(t, f.gw, c, gateway.ModeDirect, "echo")
	var err error
	f.exe, err = os.Executable()
	require.NoError(t, err)
	f.h = newHarness(t, "1.0.0")
	f.h.opts.ForwardTimes = relayclient.Times{RestartMin: 10 * time.Millisecond, RestartMax: 50 * time.Millisecond, RedialMin: 10 * time.Millisecond, RedialMax: 50 * time.Millisecond}
	require.NoError(t, f.h.rt.Set(cli.EnvServer, f.srv.URL))
	require.NoError(t, f.h.rt.Set(cli.EnvToken, f.secret))
	require.NoError(t, f.h.rt.Set(asServer, "1"))
	require.NoError(t, f.h.rt.Mkdir(f.project, 0o755, true))
	require.NoError(t, f.h.rt.Setwd(f.project))
	return f
}

func (f forwarding) write(t *testing.T, name, content string) {
	t.Helper()
	require.NoError(t, f.h.rt.WriteFile(f.project+"/"+name, []byte(content), 0o644))
}

// local is a project file's entry for the test server, with the modes
// given under it.
func (f forwarding) local(modes string) string {
	return "servers:\n  local:\n    command: " + f.exe + "\n    env_from: [" + asServer + "]\n" + modes
}

// sees waits until the agent is offered exactly these tools. Each time it
// asks, the command reads the project's files again.
func sees(t *testing.T, session *mcp.ClientSession, want ...string) {
	t.Helper()
	var got []string
	ok := func() bool {
		got = offered(t, session)
		return strings.Join(got, " ") == strings.Join(want, " ")
	}
	if !waitFor(ok, 30*time.Second, 50*time.Millisecond) {
		require.Equal(t, want, got)
	}
}

func waitFor(ok func() bool, total, step time.Duration) bool {
	for end := time.Now().Add(total); time.Now().Before(end); time.Sleep(step) {
		if ok() {
			return true
		}
	}
	return ok()
}

// Rule: `toolrack mcp` forwards the servers its project's file lists, to
// the agent it serves there and to no agent anywhere else, with the modes
// the file gives; and it follows the file when the file changes.
func TestMCPForwardsItsProjectsServers(t *testing.T) {
	f := newForwarding(t)
	ctx := t.Context()
	f.write(t, cli.ProjectFile, f.local("    mode: draft\n    modes:\n      echo: direct\n      hang: off\n      fail: {rule: 'args.env == \"devel\"'}\n"))

	session := agentOver(t, f.h)
	sees(t, session, "local__change", "local__echo", "local__fail", "test__echo")
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "local__echo", Arguments: map[string]any{"text": "hi"}})
	require.NoError(t, err)
	require.False(t, res.IsError)
	// change is draft: it needs a draft, and runs nowhere.
	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "local__change", Arguments: map[string]any{}})
	require.NoError(t, err)
	require.True(t, res.IsError)

	// An agent of the same person started anywhere else is not offered
	// them, and neither is one held to a rack by its token.
	elsewhere := f.h
	other := *elsewhere
	other.rt = elsewhere.rt.Clone()
	require.NoError(t, other.rt.Mkdir("/home/tester/work/other", 0o755, true))
	require.NoError(t, other.rt.Setwd("/home/tester/work/other"))
	require.Equal(t, []string{"test__echo"}, offered(t, agentOver(t, &other)))
	person, err := f.lib.Authenticate(ctx, f.secret)
	require.NoError(t, err)
	token, _, err := f.lib.CreateToken(ctx, person, core.NewToken{Name: "agent"})
	require.NoError(t, err)
	held := *elsewhere
	held.rt = elsewhere.rt.Clone()
	require.NoError(t, held.rt.Set(cli.EnvToken, token))
	require.Equal(t, []string{"test__echo"}, offered(t, agentOver(t, &held)))

	// The file changes, and the agent's tools follow.
	f.write(t, cli.ProjectFile, f.local("    mode: off\n    modes:\n      fail: direct\n"))
	sees(t, session, "local__fail", "test__echo")

	// Choosing a rack keeps what the file forwards.
	review, err := f.lib.AddRack(ctx, person, core.Own, "review")
	require.NoError(t, err)
	require.Equal(t, "review", review.Name)
	_, _, err = f.h.run("use", "review")
	require.NoError(t, err)
	data, err := f.h.rt.ReadFile(f.project + "/" + cli.ProjectFile)
	require.NoError(t, err)
	require.Contains(t, string(data), "rack: review")
	require.Contains(t, string(data), "fail: direct")

	// A file that asks for what cannot be forwarded stops the command, and
	// says where.
	for content, why := range map[string]string{
		f.local("    mode: custom\n"):                                                "mode is off, direct or draft",
		f.local("    modes: {echo: sometimes}\n"):                                    "the mode of echo",
		"servers:\n  local:\n    command: x\n    env_from: [" + cli.EnvToken + "]\n": "is toolrack's own",
		"servers:\n  Not A Name:\n    command: x\n":                                  "a name is lower-case",
		"servers:\n  local:\n    command: x\n    shell: yes\n":                       "shell",
	} {
		f.write(t, cli.ProjectFile, content)
		out, _, err := f.h.run("mcp")
		require.ErrorContains(t, err, why, content)
		require.Empty(t, out)
	}
}

// Rule: the servers of a project's .mcp.json are forwarded only when the
// project's file takes them in and its person has trusted the .mcp.json
// as it is now, with `toolrack trust`, at a terminal. One that changed
// since is not forwarded until it is trusted again; the rack and the
// project file's own servers work throughout. The entry that starts
// toolrack itself is never forwarded, and the CLI's token is never handed
// to a server.
func TestAnMCPJSONIsForwardedOnlyWhileItIsTrusted(t *testing.T) {
	f := newForwarding(t)
	mcpJSON := func(extra string) string {
		data, err := json.Marshal(map[string]any{"mcpServers": map[string]any{
			"Files":    map[string]any{"command": f.exe, "env": map[string]string{asServer: "1", cli.EnvToken: "${" + cli.EnvToken + "}", "NOTE": extra}},
			"toolrack": map[string]any{"command": "toolrack", "args": []string{"mcp"}},
			"remote":   map[string]any{"type": "sse", "url": "https://mcp.example.com/sse"},
		}})
		require.NoError(t, err)
		return string(data)
	}
	f.write(t, cli.ProjectFile, f.local("    mode: off\n    modes: {echo: direct}\n")+"mcp_json:\n  mode: off\n  servers:\n    Files: {modes: {echo: direct}}\n")
	f.write(t, cli.MCPJSONFile, mcpJSON("one"))

	session := agentOver(t, f.h)
	sees(t, session, "local__echo", "test__echo")

	// Trusting is a person's act, at a terminal, and shows what would run.
	_, _, err := f.h.answered("y\n", "trust")
	require.NoError(t, err)
	sees(t, session, "files__echo", "local__echo", "test__echo")
	out, _, err := f.h.answered("", "trust")
	require.NoError(t, err)
	require.Contains(t, out, "already trusted")

	// The file changes: its servers go, and the rest stays.
	f.write(t, cli.MCPJSONFile, mcpJSON("two"))
	sees(t, session, "local__echo", "test__echo")
	_, shown, err := f.h.answered("n\n", "trust")
	require.ErrorContains(t, err, "not trusted")
	require.Contains(t, shown, `"Files": `)
	require.Contains(t, shown, `"toolrack": "toolrack mcp"`)
	require.Equal(t, []string{"local__echo", "test__echo"}, offered(t, session))
	_, _, err = f.h.answered("yes\n", "trust")
	require.NoError(t, err)
	sees(t, session, "files__echo", "local__echo", "test__echo")

	// A program cannot trust a file for its person.
	f.write(t, cli.MCPJSONFile, mcpJSON("three"))
	program := *f.h
	program.unattended()
	_, _, err = program.answered("y\n", "trust")
	require.ErrorContains(t, err, "is for a person at a terminal")
	sees(t, session, "local__echo", "test__echo")
}
