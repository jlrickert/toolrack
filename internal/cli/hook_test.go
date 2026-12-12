package cli_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/cli"
)

// hook runs `toolrack hook pre-tool-use` with nobody at a terminal, as a
// harness does, with input on standard input.
func (h *harness) hook(input string) (string, error) {
	h.t.Helper()
	root := cli.NewRootCmd(h.rt, h.version, h.opts)
	var out bytes.Buffer
	root.SetIn(strings.NewReader(input))
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"hook", "pre-tool-use"})
	err := root.ExecuteContext(h.t.Context())
	return out.String(), err
}

// Rule: asked by a harness before a shell command runs, the CLI refuses one
// that would run toolrack for anything but what an agent may start, and
// tells the agent to use its tools and ask the person. Every other tool
// call, and input it cannot read, is let through without a word.
func TestTheHookTurnsAnAgentAwayFromTheCLI(t *testing.T) {
	h := newHarness(t, "1.0.0").unattended()
	ask := func(command string) string {
		t.Helper()
		in, err := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]string{"command": command}})
		require.NoError(t, err)
		out, err := h.hook(string(in))
		require.NoError(t, err, command)
		return out
	}

	for _, command := range []string{
		"toolrack racks", "toolrack use review", "toolrack raise notes__write", "toolrack login --with-token < /tmp/t", "toolrack",
		"cd /work && toolrack whoami", "ls; /opt/homebrew/bin/toolrack lower --all", "TOOLRACK_RACK=other toolrack whoami",
		"sudo toolrack relay", "echo $(toolrack whoami --json)", "toolrack --server https://mcp.example.com racks", "env X=1 toolrack use --none",
	} {
		out := ask(command)
		var answer struct {
			Out struct {
				Event, Decision, Reason string
			} `json:"hookSpecificOutput"`
		}
		require.NoError(t, json.Unmarshal([]byte(strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(out, "hookEventName", "Event"), "permissionDecisionReason", "Reason"), "permissionDecision", "Decision")), &answer), command)
		require.Equal(t, "PreToolUse", answer.Out.Event, command)
		require.Equal(t, "deny", answer.Out.Decision, command)
		require.Contains(t, answer.Out.Reason, "ask the person", command)
	}

	for _, command := range []string{
		"ls -la", "git status", "toolrack mcp", "toolrack version", "toolrack --version", "toolrack hook pre-tool-use", "toolrack help",
		"cat docs/toolrack.md", "grep -r toolrack .", "go test ./cmd/toolrack/...", "echo toolrack racks", "",
	} {
		require.Empty(t, ask(command), command)
	}

	// Another tool, and what is not what a harness sends.
	for _, input := range []string{`{"tool_name":"Edit","tool_input":{"file_path":"a.go"}}`, `not json`, ``, `{"tool_input":"toolrack racks"}`} {
		out, err := h.hook(input)
		require.NoError(t, err, input)
		require.Empty(t, out, input)
	}
	// A harness that names the command otherwise.
	out, err := h.hook(`{"tool_name":"exec_command","tool_input":{"cmd":"toolrack racks"}}`)
	require.NoError(t, err)
	require.Contains(t, out, `"permissionDecision":"deny"`)
}
