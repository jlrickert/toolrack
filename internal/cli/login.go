package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/api"
)

// defaultPollInterval is how often `login` asks when the server names no
// interval (RFC 8628, section 3.2).
const defaultPollInterval = 5 * time.Second

func (a *app) loginCmd() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to the toolrack server through your browser",
		Long: `Sign in to the toolrack server.

The command prints an address and a short code. Open the address in a browser
where you are signed in to toolrack, check that the code matches, and approve.
The CLI then holds an access token for that server, saved in a file only you
can read. The token acts as you, but cannot administer toolrack.

Set ` + EnvToken + ` to use a token without signing in, for a script or an agent.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			c := a.client()
			if err := c.Require(ctx, api.CapDeviceLogin); err != nil {
				return err
			}
			if name == "" {
				name, _ = os.Hostname()
			}
			start, err := c.StartDevice(ctx, name)
			if err != nil {
				return err
			}
			// To standard error: standard output stays free for a caller.
			errOut := cmd.ErrOrStderr()
			_, _ = fmt.Fprintf(errOut, "To sign in, open this address in your browser:\n\n  %s\n\nand check that it shows this code:\n\n  %s\n\nWaiting for approval...\n",
				start.VerificationURIComplete, start.UserCode)

			token, err := a.awaitApproval(ctx, c, start)
			if err != nil {
				return err
			}
			c.Token = token
			who, err := c.Whoami(ctx)
			if err != nil {
				return fmt.Errorf("signed in, but the server did not say as whom: %w", err)
			}
			creds, err := a.loadCredentials()
			if err != nil {
				return err
			}
			// A sign-in this one replaces is ended on the server, so it
			// does not linger as a token nobody holds.
			if old := creds.Servers[c.Server].Token; old != "" && old != token {
				stale := *c
				stale.Token = old
				_ = stale.RevokeToken(ctx)
			}
			creds.Servers[c.Server] = credential{Token: token, Username: who.Username}
			if err := a.saveCredentials(creds); err != nil {
				return fmt.Errorf("signed in, but the sign-in could not be saved: %w", err)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Signed in to %s as %s.\n", c.Server, who.Username)
			return err
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "what to call this machine on the approval page (default: its hostname)")
	return cmd
}

// awaitApproval polls until the sign-in is approved, refused, or expired.
func (a *app) awaitApproval(ctx context.Context, c *api.Client, start api.DeviceAuthorization) (string, error) {
	interval := time.Duration(start.Interval) * time.Second
	if interval <= 0 {
		interval = defaultPollInterval
	}
	if a.opts.PollInterval > 0 {
		interval = a.opts.PollInterval
	}
	lifetime := time.Duration(start.ExpiresIn) * time.Second
	if lifetime <= 0 {
		lifetime = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, lifetime)
	defer cancel()

	for {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return "", errors.New("the sign-in was not approved in time. Run `toolrack login` again")
			}
			return "", ctx.Err()
		case <-time.After(interval):
		}
		token, code, err := c.PollDevice(ctx, start.DeviceCode)
		if err != nil {
			if ctx.Err() != nil {
				continue
			}
			return "", err
		}
		switch code {
		case "":
			return token, nil
		case "authorization_pending":
		case "slow_down":
			// RFC 8628, section 3.5: wait 5 seconds longer from now on.
			interval += 5 * time.Second
		case "access_denied":
			return "", errors.New("the sign-in was denied in the browser")
		case "expired_token":
			return "", errors.New("the sign-in was not approved in time. Run `toolrack login` again")
		default:
			return "", fmt.Errorf("the server refused the sign-in: %s", code)
		}
	}
}

func (a *app) logoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Sign out of the toolrack server",
		Long: `Sign out of the toolrack server: revoke the saved access token on the
server and forget it here.

A token set in ` + EnvToken + ` is not touched; unset the variable instead.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c := a.client()
			creds, err := a.loadCredentials()
			if err != nil {
				return err
			}
			saved, ok := creds.Servers[c.Server]
			if !ok {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "Not signed in to %s.\n", c.Server)
				return err
			}
			c.Token = saved.Token
			// Forget the token here even when the server cannot be told.
			revokeErr := c.RevokeToken(cmd.Context())
			delete(creds.Servers, c.Server)
			if err := a.saveCredentials(creds); err != nil {
				return err
			}
			if revokeErr != nil && !errors.Is(revokeErr, api.ErrNotSignedIn) {
				return fmt.Errorf("signed out here, but the server could not be told to revoke the token (revoke it on your account page): %w", revokeErr)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Signed out of %s.\n", c.Server)
			return err
		},
	}
}

func (a *app) whoamiCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "whoami",
		Short: "Show who this CLI is signed in as",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			c := a.client()
			if err := c.Require(ctx, api.CapTokens); err != nil {
				return err
			}
			who, err := c.Whoami(ctx)
			if errors.Is(err, api.ErrNotSignedIn) {
				if a.rt.Get(EnvToken) != "" {
					return fmt.Errorf("the token in %s is not valid for %s", EnvToken, c.Server)
				}
				return fmt.Errorf("not signed in to %s. Run `toolrack login`", c.Server)
			}
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(who)
			}
			role := "user"
			if who.Admin {
				role = "administrator (an access token cannot administer)"
			}
			_, err = fmt.Fprintf(out, "server:   %s\nusername: %s\nrole:     %s\n", c.Server, who.Username, role)
			if err == nil && who.Token != nil {
				_, err = fmt.Fprintf(out, "token:    %s (%s…)\n", who.Token.Name, who.Token.Prefix)
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the answer as JSON")
	return cmd
}
