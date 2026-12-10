// Package boot holds the process setup both binaries share: the runtime, the
// logger, and signal handling.
package boot

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/jlrickert/cli-toolkit/mylog"
	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/spf13/cobra"
)

// VendorDir is the directory, under each of the user's configuration, state
// and cache directories, that holds what toolrack keeps there.
const VendorDir = "foldwise"

// Run builds a runtime, hands it to newRoot, and executes the resulting
// command. It returns the process exit code.
func Run(name string, newRoot func(rt *toolkit.Runtime) *cobra.Command) int {
	rt, err := toolkit.NewRuntime()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: create runtime: %v\n", name, err)
		return 1
	}
	// The runtime's default logger discards output. Logs go to stderr so
	// stdout stays free for command output and the stdio MCP transport.
	if err := rt.SetLogger(NewLogger(os.Stderr, rt.Get("TOOLRACK_LOG_FORMAT"), rt.Get("TOOLRACK_LOG_LEVEL"))); err != nil {
		fmt.Fprintf(os.Stderr, "%s: set logger: %v\n", name, err)
		return 1
	}

	// SIGINT and SIGTERM cancel the command context so long-running commands can drain.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := newRoot(rt).ExecuteContext(ctx); err != nil {
		return 1
	}
	return 0
}

// NewLogger returns a logger writing to w. Format "json" selects JSON lines;
// anything else selects logfmt-style text. Level is the least severe level to
// log: "debug", "info", "warn", or "error". Anything else means "info".
func NewLogger(w io.Writer, format, level string) *slog.Logger {
	opts := &slog.HandlerOptions{Level: mylog.ParseLevel(level)}
	if format == "json" {
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}

// VersionCmd returns a `version` subcommand that prints name and version.
func VersionCmd(name, version string) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s %s\n", name, version)
			return err
		},
	}
}
