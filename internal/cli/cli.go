// Package cli assembles the toolrack CLI, which also runs the stdio MCP
// server that agents connect to.
//
// There is one toolrack CLI for every toolrack server, whatever extensions
// the server was built with. The CLI learns what a server offers by asking it
// (see internal/api), so nothing here is specific to one build of the server.
package cli

import (
	"io"
	"os"
	"strings"
	"time"

	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/boot"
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
}

// app is what the commands share.
type app struct {
	rt      *toolkit.Runtime
	version string
	opts    Options
	server  string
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
		PersistentPostRun: func(cmd *cobra.Command, _ []string) {
			a.notice(cmd)
		},
	}
	streams := rt.Stream()
	root.SetIn(streams.In)
	root.SetOut(streams.Out)
	root.SetErr(streams.Err)
	root.PersistentFlags().StringVar(&a.server, "server", "",
		"address of the toolrack server (overrides "+EnvServer+", default "+api.DefaultServer+")")

	versionCmd := boot.VersionCmd("toolrack", version)
	versionCmd.Annotations = map[string]string{quietAnnotation: "true"}
	root.AddCommand(a.mcpCmd(), a.serverCmd(), a.loginCmd(), a.logoutCmd(), a.whoamiCmd(), a.updateCmd(), versionCmd)
	return root
}

// client returns a client for the configured server.
func (a *app) client() *api.Client {
	server := a.server
	if server == "" {
		server = toolkit.GetDefault(a.rt.Env(), EnvServer, api.DefaultServer)
	}
	server = strings.TrimRight(server, "/")
	return &api.Client{Server: server, UserAgent: a.userAgent(), Token: a.token(server)}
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

func (a *app) mcpCmd() *cobra.Command {
	return &cobra.Command{
		Use:         "mcp",
		Short:       "Run the stdio MCP server (no tools yet)",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{quietAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			streams := a.rt.Stream()
			return NewMCPServer(a.version).Run(cmd.Context(), &mcp.IOTransport{
				Reader: io.NopCloser(streams.In),
				Writer: nopWriteCloser{streams.Out},
			})
		},
	}
}

// NewMCPServer returns the MCP server the `mcp` command serves. It registers
// no tools yet; it advertises the tools capability so clients can list them.
func NewMCPServer(version string) *mcp.Server {
	return mcp.NewServer(
		&mcp.Implementation{Name: "toolrack", Version: version},
		&mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}}},
	)
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
