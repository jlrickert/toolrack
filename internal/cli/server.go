package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

func (a *app) serverCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Inspect the toolrack server this CLI talks to",
	}
	var asJSON bool
	info := &cobra.Command{
		Use:   "info",
		Short: "Show the server's version and what it offers",
		Long: `Show the server's version, its extensions, and the capabilities it offers.

A capability is a name for something the server can do for this CLI. The CLI
works with any toolrack server; a command that needs a capability the server
does not list says so instead of failing in some other way.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, source, err := a.client()
			if err != nil {
				return err
			}
			info, err := c.Info(cmd.Context())
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(info)
			}
			list := func(names []string) string {
				if len(names) == 0 {
					return "none"
				}
				return strings.Join(names, ", ")
			}
			_, err = fmt.Fprintf(out, "server:       %s\nversion:      %s\nextensions:   %s\ncapabilities: %s\n",
				c.Server+" ("+source+")", info.Version, list(info.Extensions), list(info.Capabilities))
			return err
		},
	}
	info.Flags().BoolVar(&asJSON, "json", false, "print the server's description as JSON")
	cmd.AddCommand(info)
	return cmd
}
