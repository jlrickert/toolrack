package cli

import (
	"encoding/json"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

// A harness can ask a program before it runs a tool. `toolrack hook` is that
// program for the toolrack plugin: it turns an agent away from running the
// toolrack command and toward the tools it was given. It is a nudge for an
// agent that means well, in the harness's own permission system, and
// confines nothing.

// hookRefusal is what the agent reads in place of the command's output.
const hookRefusal = "The toolrack command is for the person, at their own terminal. " +
	"Use the tools the toolrack MCP server gives you: a call that needs a draft goes into a draft with the draft tools, and the person applies it. " +
	"For anything that manages toolrack (signing in, choosing a rack, a tool's mode, raising a tool), ask the person to do it."

// maxHookInput bounds what a harness sends about one tool call.
const maxHookInput = 1 << 20

// hookInput is what a harness sends before a tool runs, as far as it is
// read: the command of a shell tool, under the names harnesses use for it.
type hookInput struct {
	ToolInput struct {
		Command string `json:"command"`
		Cmd     string `json:"cmd"`
	} `json:"tool_input"`
}

func (a *app) hookCmd() *cobra.Command {
	hook := &cobra.Command{
		Use:   "hook",
		Short: "Answer a harness that asks before it runs a tool",
		Long: `Answers a harness that asks before it runs a tool. The toolrack plugin for
a harness runs it; it is not for a person to run.`,
		Annotations: map[string]string{quietAnnotation: "true", unattendedAnnotation: "true"},
	}
	hook.AddCommand(&cobra.Command{
		Use:   "pre-tool-use",
		Short: "Turn an agent away from running the toolrack command",
		Long: `Reads what a harness sends before a tool call, on standard input, and
refuses a shell command that would run toolrack, with words that send the
agent to its tools. Every other call is let through, and so is anything
it cannot read: it never stops a harness from working.

It keeps an agent that means well on the tools it was given. It is not a
boundary: what an agent may do is decided by the rack it is served.`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{quietAnnotation: "true", unattendedAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			data, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), maxHookInput))
			if err != nil {
				return nil //nolint:nilerr // what cannot be read is let through
			}
			var in hookInput
			if json.Unmarshal(data, &in) != nil {
				return nil
			}
			if !runsToolrack(in.ToolInput.Command) && !runsToolrack(in.ToolInput.Cmd) {
				return nil
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{
				"hookSpecificOutput": map[string]string{
					"hookEventName":            "PreToolUse",
					"permissionDecision":       "deny",
					"permissionDecisionReason": hookRefusal,
				},
			})
		},
	})
	return hook
}

// agentCommands are the toolrack commands an agent or a harness may start.
var agentCommands = []string{"mcp", "hook", "version", "help", "--help", "-h", "--version", "-v"}

// wrappers are the words that may stand before a command and run it.
var wrappers = []string{"sudo", "env", "command", "exec", "time", "nohup", "nice", "builtin"}

// runsToolrack reports whether a shell command line would run the toolrack
// command for something other than what an agent may start. It reads the
// line as words: each part between the shell's separators, past variable
// assignments and the words that only run another command. It is not a
// shell: a line built to hide the name gets past it, and what the rack
// offers is the limit then, as it always is.
func runsToolrack(line string) bool {
	for _, sep := range []string{"&&", "||", ";", "|", "&", "\n", "$(", "`", "(", ")", "{", "}"} {
		line = strings.ReplaceAll(line, sep, "\x00")
	}
	for _, part := range strings.Split(line, "\x00") {
		words := strings.Fields(part)
		for len(words) > 0 {
			w := words[0]
			name, _, assigned := strings.Cut(w, "=")
			if (assigned && !strings.ContainsAny(name, "/.")) || slices.Contains(wrappers, w) || strings.HasPrefix(w, "-") {
				words = words[1:]
				continue
			}
			break
		}
		if len(words) == 0 || path.Base(strings.Trim(words[0], `"'`)) != "toolrack" {
			continue
		}
		// The first word after the name that is not a flag with its value
		// is the command. With none, the name alone prints usage.
		sub := ""
		for _, w := range words[1:] {
			if w == "--server" || strings.HasPrefix(w, "--server=") {
				continue
			}
			sub = w
			break
		}
		if sub == "" || !slices.Contains(agentCommands, sub) {
			return true
		}
	}
	return false
}
