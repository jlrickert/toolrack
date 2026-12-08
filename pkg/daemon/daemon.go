// Package daemon assembles toolrackd.
//
// It is one of toolrack's two extension points (the other is pkg/client). A
// downstream build calls Main with its own extensions to produce a toolrackd
// that carries extra HTTP routes and commands:
//
//	func main() { os.Exit(daemon.Main(version, myExtension{})) }
//
// Everything else in this module lives under internal/ and is not importable.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/boot"
	"github.com/jlrickert/toolrack/internal/config"
	"github.com/jlrickert/toolrack/internal/server"
)

// Extension adds behavior to toolrackd at build time.
type Extension interface {
	// Name identifies the extension in logs. It must be unique within a build.
	Name() string
	// Routes registers HTTP routes on toolrackd's root router. It runs once,
	// after the built-in routes, when `serve` builds its handler.
	Routes(r chi.Router)
	// Commands returns extra subcommands for the toolrackd command.
	Commands(rt *toolkit.Runtime) []*cobra.Command
}

// Main runs toolrackd with the given extensions and returns the process exit code.
func Main(version string, exts ...Extension) int {
	return boot.Run("toolrackd", func(rt *toolkit.Runtime) *cobra.Command {
		return NewRootCmd(rt, version, exts...)
	})
}

// NewRootCmd returns the root toolrackd command.
func NewRootCmd(rt *toolkit.Runtime, version string, exts ...Extension) *cobra.Command {
	root := &cobra.Command{
		Use:          "toolrackd",
		Short:        "The toolrack daemon: an MCP gateway with direct and draft tool access",
		Version:      version,
		SilenceUsage: true,
	}
	streams := rt.Stream()
	root.SetIn(streams.In)
	root.SetOut(streams.Out)
	root.SetErr(streams.Err)

	root.AddCommand(serveCmd(rt, exts), boot.VersionCmd("toolrackd", version))
	for _, ext := range exts {
		root.AddCommand(ext.Commands(rt)...)
	}
	return root
}

func serveCmd(rt *toolkit.Runtime, exts []Extension) *cobra.Command {
	var addr string
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the HTTP server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(rt)
			if err != nil {
				return err
			}
			if addr != "" {
				cfg.Listen = addr
			}
			log := rt.Logger()

			mounts := make([]func(chi.Router), 0, len(exts))
			names := make([]string, 0, len(exts))
			for _, ext := range exts {
				mounts = append(mounts, ext.Routes)
				names = append(names, ext.Name())
			}

			srv := &http.Server{
				Handler:           server.New(server.Options{Logger: log, Mounts: mounts}),
				ReadHeaderTimeout: 10 * time.Second,
			}
			var lc net.ListenConfig
			ln, err := lc.Listen(cmd.Context(), "tcp", cfg.Listen)
			if err != nil {
				return fmt.Errorf("listen on %s: %w", cfg.Listen, err)
			}
			log.Info("toolrackd listening", "addr", ln.Addr().String(), "extensions", names)

			errc := make(chan error, 1)
			go func() { errc <- srv.Serve(ln) }()

			select {
			case err := <-errc:
				if errors.Is(err, http.ErrServerClosed) {
					return nil
				}
				return err
			case <-cmd.Context().Done():
				// The command context is already cancelled; drain on a fresh one.
				ctx, cancel := context.WithTimeout(context.WithoutCancel(cmd.Context()), 15*time.Second)
				defer cancel()
				log.Info("shutting down")
				return srv.Shutdown(ctx)
			}
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "", "host:port to listen on (overrides TOOLRACK_LISTEN, default "+config.DefaultListen+")")
	return cmd
}
