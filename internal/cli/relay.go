package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/boot"
	"github.com/jlrickert/toolrack/internal/relay"
	"github.com/jlrickert/toolrack/internal/relayclient"
)

// relayFlags are the flags `relay` and `relay check` share.
type relayFlags struct {
	config, name string
	verbose      bool
}

func (a *app) relayCmd() *cobra.Command {
	var f relayFlags
	cmd := &cobra.Command{
		Use:   "relay",
		Short: "Offer the MCP servers on this machine to your agents",
		Long: `Offer the MCP servers on this machine to your agents.

A toolrack server reaches an MCP server by its address. One that exists only
on your machine, such as a program an agent would start, has none. This
command starts the servers listed in a file, connects to the toolrack server
you are signed in to, and offers them there. On the server's Connections
page you add the ones you want, and choose which of their tools your agents
may call.

It runs until you stop it, and connects again by itself when the connection
is lost. The toolrack server can ask it only for the tools of a server in
the file, or for one of those tools to be called. What a server is, the
command, its directory, its environment, never leaves this machine.

The file is toolrack-relay.yaml under foldwise in your configuration directory:

  name: laptop              # optional; the default is this machine's name
  servers:
    files:                  # a program to start
      command: npx
      args: ["-y", "@modelcontextprotocol/server-filesystem", "."]
      cwd: ~/src
      env: {MODE: plain}
      env_from: [GITHUB_TOKEN]   # variables of yours to pass on, by name
    notes:                  # a server that is already running
      url: http://127.0.0.1:3000/mcp
      headers_from_env: {Authorization: NOTES_AUTH}
      tools: {allow: ["read_*"], deny: ["delete_*"]}

A program gets PATH, HOME and a few other ordinary variables, the ones
env_from names, and the values env gives. It gets nothing else this command
was started with.

Sign in first with "toolrack login". Where nobody can, such as in a
container, set TOOLRACK_TOKEN to an access token made to manage. "toolrack
relay check" tries the file without connecting.`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{quietAnnotation: "true", unattendedAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			c, _, err := a.client()
			if err != nil {
				return err
			}
			if err := c.Require(ctx, api.CapRelay); err != nil {
				return err
			}
			if c.Credential == "" {
				return fmt.Errorf("not signed in to %s. Run `toolrack login`", c.Server)
			}
			opts, err := a.relayOptions(cmd, f)
			if err != nil {
				return err
			}
			opts.Server, opts.Credential = c.Server, c.Credential
			err = relayclient.New(opts).Run(ctx)
			if errors.Is(err, relayclient.ErrStopped) {
				// Its owner's doing, said and done.
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "toolrack: "+err.Error())
				return nil
			}
			return err
		},
	}
	check := &cobra.Command{
		Use:   "check",
		Short: "Try the relay's file without connecting",
		Long: `Try the relay's file without connecting.

It starts each server in the file, lists the tools the relay would offer
for it, and stops it again. Nothing is sent to a toolrack server.`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{quietAnnotation: "true", unattendedAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts, err := a.relayOptions(cmd, f)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			failed := 0
			_, _ = fmt.Fprintf(out, "relay %s\n", opts.Name)
			for _, c := range relayclient.New(opts).Check(cmd.Context()) {
				if c.Err != nil {
					failed++
					_, _ = fmt.Fprintf(out, "%s: could not be started: %v\n", c.Server, c.Err)
					continue
				}
				_, _ = fmt.Fprintf(out, "%s: %d tools\n", c.Server, len(c.Tools))
				for _, tool := range c.Tools {
					_, _ = fmt.Fprintf(out, "  %s\n", tool)
				}
			}
			if failed > 0 {
				return fmt.Errorf("%d of the servers could not be started", failed)
			}
			return nil
		},
	}
	for _, c := range []*cobra.Command{cmd, check} {
		c.Flags().StringVar(&f.config, "config", "", "the relay's file (default: toolrack-relay.yaml under foldwise in your configuration directory)")
		c.Flags().StringVar(&f.name, "name", "", "this relay's name (default: the file's, or this machine's name)")
		c.Flags().BoolVar(&f.verbose, "verbose", false, "also log what the servers write to standard error")
	}
	cmd.AddCommand(check)
	return cmd
}

// relayConfigPath is where the relay's file is unless a flag says
// otherwise.
func (a *app) relayConfigPath() (string, error) {
	dir, err := toolkit.UserConfigPath(a.rt.Env())
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, boot.VendorDir, relayclient.ConfigFile), nil
}

// relayOptions reads the relay's file and settles the relay's name.
func (a *app) relayOptions(cmd *cobra.Command, f relayFlags) (relayclient.Options, error) {
	var opts relayclient.Options
	path := f.config
	if path == "" {
		var err error
		if path, err = a.relayConfigPath(); err != nil {
			return opts, err
		}
	}
	data, err := a.rt.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return opts, fmt.Errorf("there is no %s. Write one that lists the servers to offer; `toolrack relay --help` shows how", path)
	}
	if err != nil {
		return opts, err
	}
	cfg, err := relayclient.Parse(data)
	if err != nil {
		return opts, fmt.Errorf("%s: %w", path, err)
	}

	name := strings.TrimSpace(f.name)
	if name == "" {
		name = cfg.Name
	}
	if name == "" {
		host, _ := os.Hostname()
		name = relayclient.Hostname(host)
	}
	if !relay.ValidName(name) {
		return opts, fmt.Errorf("%q cannot be a relay's name: lower-case letters and digits, in groups joined by single hyphens, at most %d characters", name, relay.MaxNameLen)
	}

	level := slog.LevelInfo
	if f.verbose {
		level = slog.LevelDebug
	}
	home, _ := a.rt.GetHome()
	return relayclient.Options{
		UserAgent: a.userAgent(), Version: a.version, Name: name, Config: cfg,
		Environ: a.rt.Environ(), Home: home,
		Logger: slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: level})),
	}, nil
}
