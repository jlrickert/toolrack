package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/api"
)

// pinsFile holds the racks a person pinned with `toolrack use`, beside the
// saved sign-ins.
const pinsFile = "pins.json"

// pins is what the CLI keeps of them: for each server, by address, the
// directories pinned there.
type pins struct {
	Servers map[string]map[string]pin `json:"servers"`
}

// pin is one directory's rack, and the access token the server made for
// it. `toolrack mcp` in that directory or below runs on the token, so the
// server gives the agent that rack and refuses it any other.
type pin struct {
	Rack string `json:"rack"`
	// Token is the token's id, to revoke it by.
	Token  int64  `json:"token"`
	Secret string `json:"secret"`
}

func (a *app) loadPins() (pins, error) {
	var p pins
	// A record this CLI cannot read pins nothing.
	if ok, err := a.readState(pinsFile, &p); err != nil || !ok || p.Servers == nil {
		return pins{Servers: map[string]map[string]pin{}}, err
	}
	return p, nil
}

func (a *app) savePins(p pins) error {
	return a.writeState(pinsFile, p)
}

// pinFor returns the pin that applies in wd on the server the CLI talks
// to: the one for wd or for the nearest directory above it. An empty dir
// means there is none.
func (a *app) pinFor(wd string) (dir string, found pin, err error) {
	server, _, err := a.resolveServer()
	if err != nil {
		return "", pin{}, err
	}
	all, err := a.loadPins()
	if err != nil {
		return "", pin{}, err
	}
	for d, p := range all.Servers[server] {
		if p.Rack == "" || p.Secret == "" || !within(wd, d) {
			continue
		}
		if len(d) > len(dir) {
			dir, found = d, p
		}
	}
	return dir, found, nil
}

func (a *app) useCmd() *cobra.Command {
	var none bool
	cmd := &cobra.Command{
		Use:   "use [rack]",
		Short: "Pin the rack agents are given in this directory",
		Long: `Pin the rack agents are given in this directory.

"toolrack use review" pins your rack "review" for the directory you are in
and every directory below it. "toolrack mcp" started there gives its agent
that rack, on an access token the server made for it: the server gives that
token the one rack and refuses it any other. An agent that is already
running follows within a few seconds, with no restart.

A pin is above a directories: entry in your config file and above the
project's ` + ProjectFile + `, and below --rack and ` + EnvRack + `.

Without a rack, it says what is pinned here. With --none, it removes the pin
and revokes its token.

Run it yourself, at a terminal. It needs the sign-in "toolrack login" makes.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Pinning is a person's decision, and the root command has seen
			// that one is at the terminal.
			switch {
			case none && len(args) > 0:
				return errors.New("name a rack, or pass --none, not both")
			case none:
				return a.unpin(cmd)
			case len(args) == 0:
				return a.showPin(cmd)
			}
			return a.pin(cmd, args[0])
		},
	}
	cmd.Flags().BoolVar(&none, "none", false, "remove this directory's pin and revoke its token")
	return cmd
}

// signedIn returns a client that acts with the person's saved sign-in,
// which is what makes and revokes tokens. A token in the environment was
// made for an agent and does neither.
func (a *app) signedIn() (*api.Client, error) {
	if a.rt.Get(EnvToken) != "" {
		return nil, fmt.Errorf("%s is set, and an access token cannot pin a rack. Unset it and sign in with `toolrack login`", EnvToken)
	}
	c, _, err := a.client()
	if err != nil {
		return nil, err
	}
	if c.Credential == "" {
		return nil, fmt.Errorf("not signed in to %s. Run `toolrack login`", c.Server)
	}
	return c, nil
}

func (a *app) pin(cmd *cobra.Command, rack string) error {
	ctx := cmd.Context()
	if err := checkRack(rack, "as given"); err != nil {
		return err
	}
	if strings.HasPrefix(rack, "@") {
		return errors.New("`toolrack use` takes one of your own racks, by its name alone")
	}
	c, err := a.signedIn()
	if err != nil {
		return err
	}
	wd, err := a.workingDir()
	if err != nil {
		return err
	}
	name := "use: " + filepath.Base(wd)
	if len(name) > 100 {
		name = name[:100]
	}
	made, err := c.CreateToken(ctx, api.NewToken{Name: name, Rack: rack})
	if err != nil {
		// Only a failure asks what the server offers: it may be why.
		err = c.Explain(ctx, api.CapRacks, err)
		if errors.Is(err, api.ErrNotSignedIn) {
			return fmt.Errorf("the sign-in to %s has ended. Run `toolrack login`", c.Server)
		}
		return fmt.Errorf("pin the rack %s: %w", rack, err)
	}
	all, err := a.loadPins()
	if err != nil {
		return err
	}
	if all.Servers[c.Server] == nil {
		all.Servers[c.Server] = map[string]pin{}
	}
	old, had := all.Servers[c.Server][wd]
	all.Servers[c.Server][wd] = pin{Rack: rack, Token: made.ID, Secret: made.Secret}
	if err := a.savePins(all); err != nil {
		// The token is of no use to anyone without the pin.
		_ = c.RevokeToken(ctx, made.ID)
		return err
	}
	out := cmd.OutOrStdout()
	if _, err := fmt.Fprintf(out, "Pinned. `toolrack mcp` in %s and below gives its agent the rack %s.\nAn agent already running there follows within a few seconds.\n", wd, rack); err != nil {
		return err
	}
	if had && old.Token != 0 {
		if err := c.RevokeToken(ctx, old.Token); err != nil && !gone(err) {
			return fmt.Errorf("pinned, but the token of the pin before it could not be revoked (revoke %q on your account page): %w", name, err)
		}
	}
	return nil
}

func (a *app) showPin(cmd *cobra.Command) error {
	rack, err := a.resolveRack()
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	switch {
	case rack.PinnedAt != "":
		_, err = fmt.Fprintf(out, "%s is pinned to the rack %s.\n", rack.PinnedAt, rack.Rack)
	case rack.Rack != "":
		_, err = fmt.Fprintf(out, "Nothing is pinned here. An agent started here is given the rack %s (%s).\n", rack.Rack, rack.Source)
	default:
		_, err = fmt.Fprintln(out, "Nothing is pinned here. An agent started here is given your default rack.")
	}
	return err
}

func (a *app) unpin(cmd *cobra.Command) error {
	ctx := cmd.Context()
	wd, err := a.workingDir()
	if err != nil {
		return err
	}
	dir, old, err := a.pinFor(wd)
	if err != nil {
		return err
	}
	if dir == "" {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), "Nothing is pinned here.")
		return err
	}
	c, err := a.signedIn()
	if err != nil {
		return err
	}
	all, err := a.loadPins()
	if err != nil {
		return err
	}
	delete(all.Servers[c.Server], dir)
	if err := a.savePins(all); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s is no longer pinned to the rack %s.\n", dir, old.Rack); err != nil {
		return err
	}
	if err := c.RevokeToken(ctx, old.Token); err != nil && !gone(err) {
		return fmt.Errorf("the pin is removed, but its token could not be revoked (revoke it on your account page): %w", err)
	}
	return nil
}

// gone reports whether the server said the thing asked about is not there,
// which for a token to revoke is as good as done.
func gone(err error) bool {
	var problem *api.Error
	return errors.As(err, &problem) && problem.Status == 404
}
