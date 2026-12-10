package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/jlrickert/toolrack/internal/api"
)

// defaultPollInterval is how often `login` asks when the server names no
// interval (RFC 8628, section 3.2).
const defaultPollInterval = 5 * time.Second

func (a *app) loginCmd() *cobra.Command {
	var (
		name      string
		noBrowser bool
		withToken bool
	)
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to the toolrack server through your browser",
		Long: `Sign in to the toolrack server.

The command shows an address and a short code. At a terminal, press Enter to
open the address in your browser; anywhere else, or with --no-browser, open it
yourself. Sign in to toolrack there, type the code, and approve. The code is
never part of the address.
This machine is then signed in to that server: the CLI holds a secret for it,
saved in a file only you can read. The sign-in acts as you, but cannot
administer toolrack. It lasts while it is used, and ends after 14 days
without use; your account page lists it and can end it.

The server signed in to is remembered: later commands talk to it without
--server or ` + EnvServer + `.

For a script or another setup with nobody to approve, give an access token
on standard input:

  toolrack login --with-token < token-file

The token is checked with the server and saved in place of a sign-in. Or set
` + EnvToken + `, which saves nothing. An access token cannot run a relay.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			c, _, err := a.client()
			if err != nil {
				return err
			}
			if withToken {
				return a.loginWithToken(cmd, c)
			}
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
			interactive := !noBrowser && a.interactive(cmd)
			// To standard error: standard output stays free for a caller.
			errOut := cmd.ErrOrStderr()
			var wait *waitLine
			if interactive {
				wait = a.prompt(cmd, c.Server, start)
				defer wait.stop()
			} else {
				_, _ = fmt.Fprintf(errOut, "To sign in, open this address in your browser:\n\n  %s\n\nand enter this code there:\n\n  %s\n\nWaiting for approval...\n",
					start.VerificationURI, start.UserCode)
			}

			token, err := a.awaitApproval(ctx, c, start)
			if wait != nil {
				wait.stop()
			}
			if err != nil {
				return err
			}
			who, err := a.saveSignIn(ctx, c, token)
			if err != nil {
				return err
			}
			if _, err = fmt.Fprintf(cmd.OutOrStdout(), "Signed in to %s as %s.\n", c.Server, who.Username); err != nil {
				return err
			}
			if interactive && who.Credential != nil {
				_, _ = fmt.Fprintf(errOut, "Your account page lists this machine as %q, and can sign it out.\n", who.Credential.Name)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "what to call this machine on the approval page (default: its hostname)")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "never offer to open a browser: print the address and wait")
	cmd.Flags().BoolVar(&withToken, "with-token", false, "sign in with an access token read from standard input")
	cmd.MarkFlagsMutuallyExclusive("with-token", "name")
	cmd.MarkFlagsMutuallyExclusive("with-token", "no-browser")
	return cmd
}

// saveSignIn checks a new credential with the server, saves it as that
// server's sign-in, and remembers the server as the one to talk to. It
// returns who the credential acts as. Nothing is saved for a credential the
// server refuses: that is api.ErrNotSignedIn, for the caller to word.
func (a *app) saveSignIn(ctx context.Context, c *api.Client, token string) (api.Whoami, error) {
	c.Credential = token
	who, err := c.Whoami(ctx)
	if errors.Is(err, api.ErrNotSignedIn) {
		return who, err
	}
	if err != nil {
		return who, fmt.Errorf("signed in, but the server did not say as whom: %w", err)
	}
	creds, err := a.loadCredentials()
	if err != nil {
		return who, err
	}
	// A sign-in this one replaces is ended on the server, so it does not
	// linger as a credential nobody holds.
	if old := creds.Servers[c.Server].Secret; old != "" && old != token {
		stale := *c
		stale.Credential = old
		_ = stale.SignOut(ctx)
	}
	creds.Servers[c.Server] = credential{Secret: token, Username: who.Username}
	creds.Server = c.Server
	if err := a.saveCredentials(creds); err != nil {
		return who, fmt.Errorf("signed in, but the sign-in could not be saved: %w", err)
	}
	return who, nil
}

// maxTokenBytes bounds what --with-token reads. A token is far shorter.
const maxTokenBytes = 4096

// loginWithToken saves an access token read from standard input as the
// server's sign-in, once the server has accepted it.
func (a *app) loginWithToken(cmd *cobra.Command, c *api.Client) error {
	ctx := cmd.Context()
	if err := c.Require(ctx, api.CapTokens); err != nil {
		return err
	}
	token, err := readToken(cmd)
	if err != nil {
		return err
	}
	if token == "" {
		return errors.New("no token on standard input. Pipe one in: toolrack login --with-token < token-file")
	}
	who, err := a.saveSignIn(ctx, c, token)
	if errors.Is(err, api.ErrNotSignedIn) {
		return fmt.Errorf("%s refused the token. Nothing was saved", c.Server)
	}
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintf(cmd.OutOrStdout(), "Signed in to %s as %s.\n", c.Server, who.Username); err != nil {
		return err
	}
	if who.Credential != nil && who.Credential.Kind != api.KindCLI {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "An access token cannot run a relay. For that, sign in with `toolrack login`.")
	}
	return nil
}

// readToken reads one token from standard input. At a terminal it is typed
// without being shown.
func readToken(cmd *cobra.Command) (string, error) {
	in := cmd.InOrStdin()
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) { //nolint:gosec // a file descriptor fits an int
		_, _ = fmt.Fprint(cmd.ErrOrStderr(), "Access token: ")
		typed, err := term.ReadPassword(int(f.Fd())) //nolint:gosec // as above
		_, _ = fmt.Fprintln(cmd.ErrOrStderr())
		return strings.TrimSpace(string(typed)), err
	}
	data, err := io.ReadAll(io.LimitReader(in, maxTokenBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxTokenBytes {
		return "", errors.New("standard input is too long to be a token")
	}
	return strings.TrimSpace(string(data)), nil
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
	ctx, cancel := context.WithTimeout(ctx, deviceLifetime(start))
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
		Long: `Sign out of the toolrack server: end this machine's sign-in on the server
and forget it here. If it is the server the CLI remembered, commands go back
to the default server.

A token set in ` + EnvToken + ` is not touched; unset the variable instead.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, _, err := a.client()
			if err != nil {
				return err
			}
			creds, err := a.loadCredentials()
			if err != nil {
				return err
			}
			saved, ok := creds.Servers[c.Server]
			if !ok {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "Not signed in to %s.\n", c.Server)
				return err
			}
			// The server stops being the one commands talk to.
			if creds.Server == c.Server {
				creds.Server = ""
			}
			c.Credential = saved.Secret
			// Forget the token here even when the server cannot be told.
			revokeErr := c.SignOut(cmd.Context())
			delete(creds.Servers, c.Server)
			if err := a.saveCredentials(creds); err != nil {
				return err
			}
			if revokeErr != nil && !errors.Is(revokeErr, api.ErrNotSignedIn) {
				return fmt.Errorf("signed out here, but the server could not be told (sign this machine out on your account page): %w", revokeErr)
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
			c, source, err := a.client()
			if err != nil {
				return err
			}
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
				role = "administrator (the CLI and access tokens cannot administer)"
			}
			_, err = fmt.Fprintf(out, "server:   %s\nusername: %s\nrole:     %s\n", c.Server+" ("+source+")", who.Username, role)
			if err == nil && who.Credential != nil {
				label := "token:   "
				if who.Credential.Kind == api.KindCLI {
					label = "sign-in: "
				}
				_, err = fmt.Fprintf(out, "%s %s (%s…)\n", label, who.Credential.Name, who.Credential.Prefix)
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the answer as JSON")
	return cmd
}
