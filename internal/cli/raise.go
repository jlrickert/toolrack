package cli

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/api"
)

// defaultRack is the rack every person has, which an agent is given when
// nothing names another.
const defaultRack = "default"

// raiseRack returns a client that acts as the person and the rack a raise
// command is about: the one --rack names, or the one an agent started in
// this directory is given. Raising is a managing act: the server refuses
// it to a token that cannot manage.
func (a *app) raiseRack(rack string) (*api.Client, string, error) {
	c, _, err := a.client()
	if err != nil {
		return nil, "", err
	}
	if !c.SignedIn() {
		return nil, "", fmt.Errorf("not signed in to %s. Run `toolrack login`", c.Server)
	}
	if rack == "" {
		chosen, err := a.resolveRack()
		if err != nil {
			return nil, "", err
		}
		rack = chosen.Rack
	}
	if rack == "" {
		rack = defaultRack
	}
	if err := checkRack(rack, "as the rack"); err != nil {
		return nil, "", err
	}
	if strings.HasPrefix(rack, "@") {
		return nil, "", errors.New("a raise is of a tool in one of your own racks: name the rack alone")
	}
	return c, rack, nil
}

// explain turns a failure of a raise command into what the person can do
// about it.
func explain(cmd *cobra.Command, c *api.Client, err error) error {
	if err == nil {
		return nil
	}
	// Only a failure asks what the server offers: it may be why.
	err = c.Explain(cmd.Context(), api.CapRaises, err)
	if errors.Is(err, api.ErrNotSignedIn) {
		return fmt.Errorf("not signed in to %s, or the sign-in has ended. Run `toolrack login`", c.Server)
	}
	return err
}

// rackFlag gives a raise command its --rack.
func (a *app) rackFlag(cmd *cobra.Command, rack *string) {
	cmd.Flags().StringVar(rack, "rack", "", "the rack, by its name (default: the one an agent started here is given)")
	_ = cmd.RegisterFlagCompletionFunc("rack", a.completeRackFlag)
}

func printRaises(cmd *cobra.Command, rack string, live api.Raises) error {
	out := cmd.OutOrStdout()
	if len(live.Raises) == 0 {
		_, err := fmt.Fprintf(out, "Nothing is raised in the rack %s.\n", rack)
		return err
	}
	if _, err := fmt.Fprintf(out, "Raised in the rack %s:\n", rack); err != nil {
		return err
	}
	for _, r := range live.Raises {
		if _, err := fmt.Fprintf(out, "  %s  until %s\n", r.Tool, r.Until.Local().Format("2006-01-02 15:04 MST")); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) raiseCmd() *cobra.Command {
	var (
		rack string
		d    time.Duration
	)
	cmd := &cobra.Command{
		Use:   "raise <tool>...",
		Short: "Let calls to draft tools run at once for a while",
		Long: `Let calls to draft tools run at once for a while.

A tool that is draft in a rack is not run when an agent calls it: the call
goes into a draft for you to apply. "toolrack raise notes__write" lifts that
for thirty minutes: until then a call to the tool runs at once, as a direct
tool's does. A custom tool that is raised runs whatever its rule says.

A tool is named as an agent sees it: its connection and its name, joined by
two underscores. The rack is the one an agent started in this directory is
given, or the one --rack names. A raise lasts from one minute to eight
hours; for longer, set the tool's mode. It never turns on a tool that is off.

"toolrack raises" lists what is raised, and "toolrack lower" ends a raise.

Raising is a managing act. The server refuses it to a token made for an
agent, so an agent given such a token does not raise its own tools.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, rack, err := a.raiseRack(rack)
			if err != nil {
				return err
			}
			live, err := c.Raise(cmd.Context(), "", rack, api.NewRaise{Tools: args, For: int64(d / time.Second)})
			if err := explain(cmd, c, err); err != nil {
				return err
			}
			return printRaises(cmd, rack, live)
		},
	}
	a.rackFlag(cmd, &rack)
	cmd.Flags().DurationVar(&d, "for", 30*time.Minute, "how long the raise lasts, such as 10m or 2h; at most 8h")
	return cmd
}

func (a *app) raisesCmd() *cobra.Command {
	var rack string
	cmd := &cobra.Command{
		Use:   "raises",
		Short: "List the tools that are raised in a rack",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, rack, err := a.raiseRack(rack)
			if err != nil {
				return err
			}
			live, err := c.Raises(cmd.Context(), "", rack)
			if err := explain(cmd, c, err); err != nil {
				return err
			}
			return printRaises(cmd, rack, live)
		},
	}
	a.rackFlag(cmd, &rack)
	return cmd
}

func (a *app) lowerCmd() *cobra.Command {
	var (
		rack string
		all  bool
	)
	cmd := &cobra.Command{
		Use:   "lower <tool>...",
		Short: "End a raise before its time",
		Long: `End a raise before its time.

"toolrack lower notes__write" ends that tool's raise in the rack: its calls
need a draft again. --all ends every raise in the rack.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if all == (len(args) > 0) {
				return errors.New("name the tools to lower, or pass --all, not both")
			}
			c, rack, err := a.raiseRack(rack)
			if err != nil {
				return err
			}
			ended, err := c.EndRaises(cmd.Context(), "", rack, args)
			if err := explain(cmd, c, err); err != nil {
				return err
			}
			noun := "raises"
			if ended == 1 {
				noun = "raise"
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Ended %d %s in the rack %s.\n", ended, noun, rack)
			return err
		},
	}
	a.rackFlag(cmd, &rack)
	cmd.Flags().BoolVar(&all, "all", false, "end every raise in the rack")
	return cmd
}
