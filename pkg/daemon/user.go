package daemon

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/config"
	"github.com/jlrickert/toolrack/internal/db"
)

// userCmd manages accounts from the server's own shell. It is the way back
// in when nobody can sign in: it needs the database URL, not an account.
func userCmd(rt *toolkit.Runtime) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "user",
		Short: "Manage user accounts from the server",
		Long: "Manage user accounts directly in the database.\n\n" +
			"These commands need only the database URL, so they work when nobody can\n" +
			"sign in. Day to day, use the Users page of the web interface instead.",
	}

	// run opens the database and hands fn the accounts service.
	run := func(fn func(ctx context.Context, cmd *cobra.Command, svc *auth.Service, args []string) error) func(*cobra.Command, []string) error {
		return func(cmd *cobra.Command, args []string) error {
			// Only the database settings: this is the way back in, so no
			// other setting may be able to stop it.
			cfg, err := config.LoadDatabase(rt)
			if err != nil {
				return err
			}
			if cfg.URL.Empty() {
				return fmt.Errorf("set %s (or %s_FILE)", config.EnvDatabaseURL, config.EnvDatabaseURL)
			}
			pool, err := db.Open(cmd.Context(), cfg.URL.Reveal())
			if err != nil {
				return err
			}
			defer pool.Close()
			svc, err := auth.New(pool, auth.Options{Clock: rt.Clock(), Logger: rt.Logger()})
			if err != nil {
				return err
			}
			return fn(cmd.Context(), cmd, svc, args)
		}
	}

	var (
		admin        bool
		name         string
		passwordFile string
	)
	create := &cobra.Command{
		Use:   "create <username>",
		Short: "Create a user, who must choose a new password at first sign-in",
		Long: "Create a user.\n\n" +
			"The password is read from --password-file, or from standard input: typed\n" +
			"without echo at a terminal, or the first line of piped input. It is\n" +
			"temporary: the user must choose their own at the first sign-in.",
		Args: cobra.ExactArgs(1),
		RunE: run(func(ctx context.Context, cmd *cobra.Command, svc *auth.Service, args []string) error {
			password, err := readPassword(rt, cmd, passwordFile)
			if err != nil {
				return err
			}
			u, err := svc.CreateUser(ctx, auth.NewUser{
				Username: args[0], DisplayName: name, Password: password, Admin: admin, MustChangePassword: true,
			})
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "created %s\n", u.Username)
			return err
		}),
	}
	create.Flags().BoolVar(&admin, "admin", false, "make the user an administrator")
	create.Flags().StringVar(&name, "name", "", "the user's display name")
	create.Flags().StringVar(&passwordFile, "password-file", "", "read the password from this file instead of standard input")

	reset := &cobra.Command{
		Use:   "reset-password <username>",
		Short: "Give a user a temporary password, sign them out, and revoke their tokens",
		Long: "Give a user a temporary password.\n\n" +
			"The password is read the way `user create` reads it. The user is signed\n" +
			"out everywhere, their access tokens are revoked, and they must choose\n" +
			"their own password at the next sign-in.",
		Args: cobra.ExactArgs(1),
		RunE: run(func(ctx context.Context, cmd *cobra.Command, svc *auth.Service, args []string) error {
			u, err := svc.UserByUsername(ctx, args[0])
			if err != nil {
				return err
			}
			password, err := readPassword(rt, cmd, passwordFile)
			if err != nil {
				return err
			}
			if err := svc.SetPassword(ctx, u.ID, password, true); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "reset the password of %s\n", u.Username)
			return err
		}),
	}
	reset.Flags().StringVar(&passwordFile, "password-file", "", "read the password from this file instead of standard input")

	// toggle builds the commands that make one change to one user.
	toggle := func(use, short, done string, apply func(ctx context.Context, svc *auth.Service, id int64) error) *cobra.Command {
		return &cobra.Command{
			Use:   use + " <username>",
			Short: short,
			Args:  cobra.ExactArgs(1),
			RunE: run(func(ctx context.Context, cmd *cobra.Command, svc *auth.Service, args []string) error {
				u, err := svc.UserByUsername(ctx, args[0])
				if err != nil {
					return err
				}
				if err := apply(ctx, svc, u.ID); err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s %s\n", done, u.Username)
				return err
			}),
		}
	}

	cmd.AddCommand(
		create,
		&cobra.Command{
			Use:   "list",
			Short: "List users",
			Args:  cobra.NoArgs,
			RunE: run(func(ctx context.Context, cmd *cobra.Command, svc *auth.Service, _ []string) error {
				users, err := svc.Users(ctx)
				if err != nil {
					return err
				}
				tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
				_, _ = fmt.Fprintln(tw, "USERNAME\tROLE\tSTATE")
				for _, u := range users {
					role, state := "user", "active"
					if u.Admin() {
						role = "administrator"
					}
					switch {
					case u.Disabled():
						state = "disabled"
					case u.MustChangePassword:
						state = "must change password"
					}
					_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", u.Username, role, state)
				}
				return tw.Flush()
			}),
		},
		reset,
		toggle("disable", "Disable a user and sign them out everywhere", "disabled",
			func(ctx context.Context, svc *auth.Service, id int64) error { return svc.SetDisabled(ctx, id, true) }),
		toggle("enable", "Enable a disabled user", "enabled",
			func(ctx context.Context, svc *auth.Service, id int64) error { return svc.SetDisabled(ctx, id, false) }),
		toggle("grant-admin", "Make a user an administrator", "made an administrator of",
			func(ctx context.Context, svc *auth.Service, id int64) error { return svc.SetAdmin(ctx, id, true) }),
		toggle("revoke-tokens", "Revoke every access token of a user", "revoked the access tokens of",
			func(ctx context.Context, svc *auth.Service, id int64) error {
				_, err := svc.RevokeTokens(ctx, id)
				return err
			}),
		toggle("revoke-admin", "Remove a user's administrator grant", "removed the administrator grant of",
			func(ctx context.Context, svc *auth.Service, id int64) error { return svc.SetAdmin(ctx, id, false) }),
	)
	return cmd
}

// readPassword returns the password for a user command: the content of
// file when one is named, a line typed without echo when standard input is
// a terminal, and the first line of standard input otherwise.
func readPassword(rt *toolkit.Runtime, cmd *cobra.Command, file string) (string, error) {
	if file != "" {
		data, err := rt.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("read the password file: %w", err)
		}
		return strings.TrimRight(string(data), "\r\n"), nil
	}
	in := cmd.InOrStdin()
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) { //nolint:gosec // a file descriptor fits an int
		_, _ = fmt.Fprint(cmd.ErrOrStderr(), "Temporary password: ")
		typed, err := term.ReadPassword(int(f.Fd())) //nolint:gosec // as above
		_, _ = fmt.Fprintln(cmd.ErrOrStderr())
		if err != nil {
			return "", fmt.Errorf("read the password: %w", err)
		}
		return string(typed), nil
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read the password: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}
