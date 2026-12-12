package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/api"
)

// The token commands make, list and end access tokens. They run with
// nobody at a terminal, because what starts agents is often a script: it
// makes a token for each one, held to a rack and soon expired, and ends it
// when the agent is done. The server says who may: a person's sign-in or a
// token they let manage, and never a token made for an agent.

func (a *app) tokenCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "token",
		Short: "Make, list and revoke access tokens",
		Long: `Make, list and revoke access tokens.

An access token is what an agent, or a program, acts with. One made for a
rack is served that rack and no other, and can change nothing. Give each
agent a token of its own, for the rack it needs and no longer than it
needs: what a token may do is what protects you from the agent holding it.

These commands run in a script as well as at a terminal. They act with
your sign-in, or with the token in ` + EnvToken + ` when it may manage. A token
made for an agent can do none of this.`,
		Annotations: map[string]string{unattendedAnnotation: "true"},
	}
	cmd.AddCommand(a.tokenCreateCmd(), a.tokenListCmd(), a.tokenRevokeCmd())
	return cmd
}

// tokenClient returns the client a token command acts with.
func (a *app) tokenClient() (*api.Client, error) {
	c, _, err := a.client()
	if err != nil {
		return nil, err
	}
	if !c.SignedIn() {
		return nil, fmt.Errorf("not signed in to %s. Run `toolrack login`, or set %s to a token that may manage", c.Server, EnvToken)
	}
	return c, nil
}

// explainToken turns a failure of a token command into what can be done
// about it.
func explainToken(cmd *cobra.Command, c *api.Client, err error) error {
	if err == nil {
		return nil
	}
	// Only a failure asks what the server offers: it may be why.
	err = c.Explain(cmd.Context(), api.CapAccounts, err)
	if errors.Is(err, api.ErrNotSignedIn) {
		return fmt.Errorf("not signed in to %s, or the sign-in has ended. Run `toolrack login`", c.Server)
	}
	return err
}

// tokenLife reads --expires: a duration such as 24h, a number of days such
// as 30d, or never. Zero is never.
func tokenLife(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "never" {
		return 0, nil
	}
	var d time.Duration
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n > 36500 {
			return 0, fmt.Errorf("--expires %q is not a time: write a duration such as 24h, days such as 30d, or never", s)
		}
		d = time.Duration(n) * 24 * time.Hour
	} else {
		var err error
		if d, err = time.ParseDuration(s); err != nil {
			return 0, fmt.Errorf("--expires %q is not a time: write a duration such as 24h, days such as 30d, or never", s)
		}
	}
	if d < time.Second {
		return 0, errors.New("--expires is at least a second. To make a token that does not expire, write never")
	}
	return d, nil
}

func (a *app) tokenCreateCmd() *cobra.Command {
	var (
		rack, expires string
		manage        bool
		asJSON        bool
	)
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Make an access token and print it",
		Long: `Make an access token and print it.

The token is printed alone on standard output, this once: the server does
not keep it and cannot show it again. What the token is goes to standard
error, so a script can keep the token and nothing else:

  TOOLRACK_TOKEN=$(toolrack token create build-7 --rack review --expires 24h)

The name is yours to choose and says what the token is for in lists.
Without --rack the token is for your default rack. It lasts 90 days unless
--expires says otherwise.

With --manage the token may change what your namespace holds, make tokens
and end them. Such a token is not held to one rack, so it takes no --rack.
Do not give one to an agent.

--json prints the token with its id, which "toolrack token revoke" takes.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			life, err := tokenLife(expires)
			if err != nil {
				return err
			}
			if rack != "" {
				if err := checkRack(rack, "as the rack"); err != nil {
					return err
				}
				if strings.HasPrefix(rack, "@") {
					return errors.New("a token is made for one of your own racks: name the rack alone")
				}
				if manage && rack != defaultRack {
					return errors.New("a token that may manage is not held to one rack: leave --rack out, or leave --manage out")
				}
			}
			c, err := a.tokenClient()
			if err != nil {
				return err
			}
			made, err := c.CreateToken(cmd.Context(), api.NewToken{Name: args[0], ExpiresIn: int64(life / time.Second), Manage: manage, Rack: rack})
			if err := explainToken(cmd, c, err); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(made) //nolint:gosec // printing the new token is what the command is for
			}
			what := "for the rack " + made.Rack
			if made.Manage {
				what = "which may manage"
			}
			until := "does not expire"
			if made.ExpiresAt != nil {
				until = "expires " + made.ExpiresAt.UTC().Format(time.RFC3339)
			}
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Made token %d, %q, %s. It %s. It is shown this once.\n", made.ID, made.Name, what, until)
			_, err = fmt.Fprintln(out, made.Secret)
			return err
		},
	}
	cmd.Flags().StringVar(&rack, "rack", "", "the rack the token is for, by its name (default: your default rack)")
	_ = cmd.RegisterFlagCompletionFunc("rack", a.completeRackFlag)
	cmd.Flags().StringVar(&expires, "expires", "90d", "how long the token lasts: a duration such as 24h, days such as 30d, or never")
	cmd.Flags().BoolVar(&manage, "manage", false, "let the token change what your namespace holds, and make and end tokens")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the token and what it is as JSON")
	return cmd
}

func (a *app) tokenListCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List your access tokens",
		Long: `List your access tokens that still work, the newest first: each one's id,
name, the start of the token itself, what it is for, when it expires and
when it was last used. A token itself is never shown again.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.tokenClient()
			if err != nil {
				return err
			}
			list, err := c.Tokens(cmd.Context())
			if err := explainToken(cmd, c, err); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(list)
			}
			if len(list.Tokens) == 0 {
				_, err := fmt.Fprintln(out, "You have no access tokens. `toolrack token create <name>` makes one.")
				return err
			}
			when := func(t *time.Time, none string) string {
				if t == nil {
					return none
				}
				return t.UTC().Format("2006-01-02 15:04")
			}
			w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "ID\tNAME\tTOKEN\tFOR\tEXPIRES (UTC)\tLAST USED (UTC)")
			for _, t := range list.Tokens {
				what := t.Rack
				switch {
				case t.Manage:
					what = "managing"
				case what == "":
					what = "a rack that is gone"
				}
				_, _ = fmt.Fprintf(w, "%d\t%s\t%s…\t%s\t%s\t%s\n", t.ID, t.Name, t.Prefix, what, when(t.ExpiresAt, "never"), when(t.LastUsed, "not yet"))
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the list as JSON")
	return cmd
}

func (a *app) tokenRevokeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "revoke <id>",
		Short: "End an access token",
		Long: `End an access token, at once. Whatever holds it is refused from then on.
The id is the number "toolrack token list" shows, and "toolrack token
create --json" prints.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil || id <= 0 {
				return fmt.Errorf("%q is not a token's id: it is the number `toolrack token list` shows", args[0])
			}
			c, err := a.tokenClient()
			if err != nil {
				return err
			}
			err = c.RevokeToken(cmd.Context(), id)
			var failed *api.Error
			if errors.As(err, &failed) && failed.Status == http.StatusNotFound {
				return fmt.Errorf("you have no token %d that still works", id)
			}
			if err := explainToken(cmd, c, err); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Token %d is revoked.\n", id)
			return err
		},
	}
}
