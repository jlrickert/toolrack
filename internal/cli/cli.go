// Package cli assembles the toolrack CLI, which is also what an agent runs
// to reach its owner's tools over stdio.
//
// There is one toolrack CLI for every toolrack server, whatever extensions
// the server was built with. The CLI learns what a server offers by asking it
// (see internal/api), so nothing here is specific to one build of the server.
package cli

import (
	"fmt"
	"os"
	"time"

	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/boot"
	"github.com/jlrickert/toolrack/internal/relayclient"
	"github.com/jlrickert/toolrack/internal/update"
)

const (
	// EnvServer names the server the CLI talks to.
	EnvServer = "TOOLRACK_SERVER"
	// EnvReleases names a mirror of toolrack's release page for `update`.
	EnvReleases = "TOOLRACK_RELEASES_URL"
)

// quietAnnotation marks a command that must not be followed by the update
// notice: its output is a protocol, or the notice would be noise.
const quietAnnotation = "toolrack.quiet"

// unattendedAnnotation marks a command that runs with nobody at a terminal:
// one an agent or a service starts, or one that only reads this build. A
// command's subcommands share it. Every other command is for a person.
const unattendedAnnotation = "toolrack.unattended"

// Options are the parts of the CLI a test replaces.
type Options struct {
	// Releases is where `update` and the update notice look for releases.
	// Nil means toolrack's published releases, checked against the release
	// key compiled into this build.
	Releases *update.Source
	// Executable returns the path of the running binary. Nil means
	// os.Executable.
	Executable func() (string, error)
	// Terminal reports whether a person is reading standard error. Nil
	// means asking the operating system.
	Terminal func() bool
	// GOOS and GOARCH select the release build to install. Empty means the
	// ones this binary was built for.
	GOOS, GOARCH string
	// PollInterval overrides how often `login` asks whether the sign-in was
	// approved. Zero means what the server says.
	PollInterval time.Duration
	// WatchInterval overrides how often `mcp` looks whether the rack it
	// serves has changed. Zero means every two seconds.
	WatchInterval time.Duration
	// Interactive reports whether a person is at the terminal. Nil means
	// that standard input and standard error are both terminals.
	Interactive func() bool
	// OpenBrowser opens an address in the person's browser. Nil means
	// asking the operating system.
	OpenBrowser func(address string) error
	// ForwardTimes are the times the relay that forwards a project's
	// servers keeps. Tests shorten them.
	ForwardTimes relayclient.Times
}

// app is what the commands share.
type app struct {
	rt      *toolkit.Runtime
	version string
	opts    Options
	server  string
	// rack is the --rack flag of `toolrack mcp`.
	rack string
}

// Main runs the toolrack CLI and returns the process exit code.
func Main(version string) int {
	return boot.Run("toolrack", func(rt *toolkit.Runtime) *cobra.Command {
		return NewRootCmd(rt, version, Options{})
	})
}

// NewRootCmd returns the root toolrack command.
func NewRootCmd(rt *toolkit.Runtime, version string, opts Options) *cobra.Command {
	a := &app{rt: rt, version: version, opts: opts}
	root := &cobra.Command{
		Use:          "toolrack",
		Short:        "CLI and stdio MCP server for toolrack",
		Version:      version,
		SilenceUsage: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			return a.forPeople(cmd)
		},
		PersistentPostRun: func(cmd *cobra.Command, _ []string) {
			a.notice(cmd)
		},
	}
	streams := rt.Stream()
	root.SetIn(streams.In)
	root.SetOut(streams.Out)
	root.SetErr(streams.Err)
	root.PersistentFlags().StringVar(&a.server, "server", "",
		"address of the toolrack server (overrides "+EnvServer+", the config file, and the server last signed in to; default "+api.DefaultServer+")")

	versionCmd := boot.VersionCmd("toolrack", version)
	versionCmd.Annotations = map[string]string{quietAnnotation: "true", unattendedAnnotation: "true"}
	root.AddCommand(a.mcpCmd(), a.hookCmd(), a.relayCmd(), a.serverCmd(), a.loginCmd(), a.logoutCmd(), a.whoamiCmd(), a.useCmd(), a.trustCmd(), a.racksCmd(), a.tokenCmd(), a.raiseCmd(), a.raisesCmd(), a.lowerCmd(), a.updateCmd(), versionCmd)
	return root
}

// forPeople refuses a command that is a person's to run when nobody is at
// a terminal. It is the one place that decides so: a command is a person's
// unless it, or a command above it, is marked unattended.
//
// What the CLI does for a person (signing in, choosing a rack, raising a tool)
// an agent given a shell must not do for them by running the same command.
// This keeps honest programs out. It does not confine a program that can
// make itself a terminal.
func (a *app) forPeople(cmd *cobra.Command) error {
	for c := cmd; c != nil; c = c.Parent() {
		switch {
		case c.Annotations[unattendedAnnotation] != "":
			return nil
		case !c.HasParent() && c != cmd:
			// The root is above every command, and marks none of them.
		case !c.HasParent(), c.Name() == "help", c.Name() == "completion",
			c.Name() == cobra.ShellCompRequestCmd, c.Name() == cobra.ShellCompNoDescRequestCmd:
			// cobra's own: usage, and what a shell runs to complete a line.
			return nil
		}
	}
	// A token on standard input is how a setup with nobody there signs in.
	if with, err := cmd.Flags().GetBool(withTokenFlag); cmd.Name() == "login" && err == nil && with {
		return nil
	}
	if a.interactive(cmd) {
		return nil
	}
	return fmt.Errorf("`%s` is for a person at a terminal, and nobody is at one. An agent runs `toolrack mcp`; a script uses an access token with the server's API", cmd.CommandPath())
}

// client returns a client for the server resolveServer names, and where
// that server's address came from, worded to follow the address in
// brackets. It is the one place a command gets what it acts with: the
// token in TOOLRACK_TOKEN, or else the saved sign-in. What the credential
// may do is the server's to say, whichever it is.
func (a *app) client() (*api.Client, string, error) {
	server, source, err := a.resolveServer()
	if err != nil {
		return nil, "", err
	}
	c := &api.Client{Server: server, UserAgent: a.userAgent(), Credential: a.token(server)}
	if source == fromDefault {
		c.Unreachable = "This is the server toolrack uses when none is named. To use another, pass --server or set " + EnvServer + "."
	}
	return c, source, nil
}

func (a *app) userAgent() string { return "toolrack/" + a.version }

// executable returns the running binary's path with symbolic links resolved.
func (a *app) executable() (string, error) {
	find := a.opts.Executable
	if find == nil {
		find = os.Executable
	}
	exe, err := find()
	if err != nil {
		return "", err
	}
	return a.rt.ResolvePath(exe, true)
}
