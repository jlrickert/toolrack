package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/api"
)

func (a *app) useCmd() *cobra.Command {
	var none bool
	cmd := &cobra.Command{
		Use:   "use [rack]",
		Short: "Choose the rack agents are given in this directory",
		Long: `Choose the rack agents are given in this directory.

"toolrack use review" writes your rack "review" into ` + ProjectFile + ` in the
directory you are in. "toolrack mcp" started there or below gives its agent
that rack. An agent that is already running follows within a few seconds,
with no restart.

The file is below what you say for yourself: --rack, ` + EnvRack + `, and a
directories: entry in your config file each outrank it. It is above rack: in
your config file.

Without a rack, it says which rack applies here and why. With --none, it
removes the file from this directory.

Anyone who can write in the directory can write the file, an agent working
there included. Give an agent that must stay in one rack an access token
made for that rack: the server holds such a token to it.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: a.completeRacks,
		RunE: func(cmd *cobra.Command, args []string) error {
			switch {
			case none && len(args) > 0:
				return errors.New("name a rack, or pass --none, not both")
			case none:
				return a.useNone(cmd)
			case len(args) == 0:
				return a.useShow(cmd)
			}
			return a.use(cmd, args[0])
		},
	}
	cmd.Flags().BoolVar(&none, "none", false, "remove "+ProjectFile+" from this directory")
	return cmd
}

// use writes the rack into the working directory's project file. It makes
// nothing on the server, so it needs no more than the credential that
// lists racks, and works without one.
func (a *app) use(cmd *cobra.Command, rack string) error {
	if err := checkRack(rack, "as given"); err != nil {
		return err
	}
	wd, err := a.workingDir()
	if err != nil {
		return err
	}
	// A name the server does not know would leave the agent with nothing.
	// When the server cannot be asked, the file is written all the same:
	// `toolrack mcp` says so when the rack is not there.
	if !strings.HasPrefix(rack, "@") {
		if names, ok := a.rackNames(cmd.Context()); ok && !contains(names, rack) {
			return fmt.Errorf("you have no rack %q. `toolrack racks` lists yours", rack)
		}
	}
	path := filepath.Join(wd, ProjectFile)
	if err := a.rt.AtomicWriteFile(path, []byte("rack: "+rack+"\n"), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	out := cmd.OutOrStdout()
	if _, err := fmt.Fprintf(out, "Wrote %s. `toolrack mcp` here and below gives its agent the rack %s.\nAn agent already running there follows within a few seconds.\n", path, rack); err != nil {
		return err
	}
	// Something the person said for themselves may still decide.
	now, err := a.resolveRack()
	if err != nil {
		return err
	}
	if now.Source != rackFromProject(path) {
		_, err = fmt.Fprintf(out, "Here, though, the rack is %s (%s), which outranks the file.\n", now.Rack, now.Source)
	}
	return err
}

func (a *app) useShow(cmd *cobra.Command) error {
	rack, err := a.resolveRack()
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if rack.Rack == "" {
		_, err = fmt.Fprintln(out, "Nothing names a rack here. An agent started here is given your default rack, or the rack its token was made for.")
		return err
	}
	_, err = fmt.Fprintf(out, "An agent started here is given the rack %s (%s).\n", rack.Rack, rack.Source)
	return err
}

func (a *app) useNone(cmd *cobra.Command) error {
	wd, err := a.workingDir()
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	path := filepath.Join(wd, ProjectFile)
	switch err := a.rt.Remove(path, false); {
	case errors.Is(err, fs.ErrNotExist):
		// One above still applies, and is not this directory's to remove.
		if above, err := a.findProject(wd); err == nil && above != nil {
			_, err = fmt.Fprintf(out, "There is no %s in %s. The one at %s applies here: run this there to remove it.\n", ProjectFile, wd, above.Path)
			return err
		}
		_, err = fmt.Fprintf(out, "There is no %s here.\n", ProjectFile)
		return err
	case err != nil:
		return fmt.Errorf("remove %s: %w", path, err)
	}
	if _, err := fmt.Fprintf(out, "Removed %s.\n", path); err != nil {
		return err
	}
	return a.useShow(cmd)
}

func (a *app) racksCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "racks",
		Short: "List your racks",
		Long: `List your racks: each one's name, how many tools it offers an agent, and
its address. The rack an agent started in this directory is given is marked.

"toolrack use <rack>" chooses one for a directory.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, _, err := a.client()
			if err != nil {
				return err
			}
			if c.Credential == "" {
				return fmt.Errorf("not signed in to %s. Run `toolrack login`", c.Server)
			}
			ctx := cmd.Context()
			list, err := c.Racks(ctx, "")
			if err != nil {
				// Only a failure asks what the server offers: it may be why.
				err = c.Explain(ctx, api.CapRacks, err)
				if errors.Is(err, api.ErrNotSignedIn) {
					return fmt.Errorf("not signed in to %s, or the sign-in has ended. Run `toolrack login`", c.Server)
				}
				return err
			}
			here, source := a.rackHere(ctx, c)
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "\tRACK\tTOOLS\tADDRESS")
			for _, r := range list.Racks {
				mark := ""
				if r.Name == here || r.Address == here {
					mark = "*"
				}
				_, _ = fmt.Fprintf(w, "%s\t%s\t%d\t%s\n", mark, r.Name, r.Tools, r.Address)
			}
			if err := w.Flush(); err != nil {
				return err
			}
			if source != "" {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "\n* an agent started here is given this rack (%s)\n", source)
			}
			return err
		},
	}
}

// rackHere returns the rack an agent started in the working directory is
// given, and why, for marking it in a list. Empty means it cannot be told.
func (a *app) rackHere(ctx context.Context, c *api.Client) (rack, source string) {
	chosen, err := a.resolveRack()
	if err != nil {
		return "", ""
	}
	if chosen.Rack != "" {
		return chosen.Rack, chosen.Source
	}
	// Nothing here names one: a token that cannot manage has its own, and
	// anyone else is given the default.
	if who, err := c.Whoami(ctx); err == nil && who.Credential != nil && who.Credential.Rack != "" && !who.Manage {
		return who.Credential.Rack, "the rack this token was made for"
	}
	return defaultRack, "your default rack"
}

// completionTimeout bounds what a shell waits for when it completes a
// rack's name.
const completionTimeout = 3 * time.Second

// rackNames asks the server for the names of the person's racks. It
// reports false when the server could not be asked or did not say.
func (a *app) rackNames(ctx context.Context) ([]string, bool) {
	c, _, err := a.client()
	if err != nil || c.Credential == "" {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, completionTimeout)
	defer cancel()
	list, err := c.Racks(ctx, "")
	if err != nil {
		return nil, false
	}
	names := make([]string, 0, len(list.Racks))
	for _, r := range list.Racks {
		names = append(names, r.Name)
	}
	return names, true
}

// completeRacks completes a rack's name from the server, for a shell. It
// offers nothing, and says nothing, when nobody is signed in or the server
// does not answer.
func (a *app) completeRacks(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	names, _ := a.rackNames(cmd.Context())
	return names, cobra.ShellCompDirectiveNoFileComp
}

// completeRackFlag is completeRacks for a --rack flag.
func (a *app) completeRackFlag(cmd *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	names, _ := a.rackNames(cmd.Context())
	return names, cobra.ShellCompDirectiveNoFileComp
}

func contains(all []string, s string) bool {
	for _, v := range all {
		if v == s {
			return true
		}
	}
	return false
}
