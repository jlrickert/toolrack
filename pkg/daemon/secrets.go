package daemon

import (
	"fmt"

	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/config"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/secretbox"
)

// keyAdvice says what a secret key is and how to make one.
var keyAdvice = fmt.Sprintf("%d random bytes in base64, such as the output of `openssl rand -base64 %d`", secretbox.KeySize, secretbox.KeySize)

// newBox builds the box credentials are sealed in from the configured keys.
// Without a key it is a box that stores nothing.
func newBox(keys config.Keys) (*secretbox.Box, error) {
	parse := func(name string, s config.Secret) ([]byte, error) {
		if s.Empty() {
			return nil, nil
		}
		key, err := secretbox.ParseKey(s.Reveal())
		if err != nil {
			// The setting's name and what it should hold are enough.
			return nil, fmt.Errorf("%s must be %s", name, keyAdvice)
		}
		return key, nil
	}
	current, err := parse(config.EnvSecretKey, keys.Current)
	if err != nil {
		return nil, err
	}
	old, err := parse(config.EnvSecretKeyOld, keys.Old)
	if err != nil {
		return nil, err
	}
	return secretbox.New(current, old)
}

// secretsCmd manages the key that seals the credentials of connections.
func secretsCmd(rt *toolkit.Runtime) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "secrets",
		Short: "Manage the key that seals stored credentials",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "rotate",
		Short: "Seal every stored credential again with the current key",
		Long: "Seal every stored credential again with the current key.\n\n" +
			"To replace the key: set " + config.EnvSecretKeyOld + " to the key in use and\n" +
			config.EnvSecretKey + " to a new one, restart toolrackd, and run this command.\n" +
			"When it has run, remove " + config.EnvSecretKeyOld + " and restart toolrackd once more.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			keys, err := config.LoadKeys(rt)
			if err != nil {
				return err
			}
			if keys.Current.Empty() {
				return fmt.Errorf("set %s (or %s_FILE) to the key to seal with", config.EnvSecretKey, config.EnvSecretKey)
			}
			box, err := newBox(keys)
			if err != nil {
				return err
			}
			pool, err := openDatabase(ctx, rt)
			if err != nil {
				return err
			}
			defer pool.Close()
			svc := gateway.New(pool, gateway.Options{Box: box, Logger: rt.Logger(), Clock: rt.Clock()})
			defer svc.Close()
			done, err := svc.Reseal(ctx)
			if err != nil {
				return fmt.Errorf("after %d credentials: %w", done.Changed, err)
			}
			out := cmd.OutOrStdout()
			if _, err := fmt.Fprintf(out, "sealed %d credentials again with the current key\n", done.Changed); err != nil {
				return err
			}
			if done.Unreadable > 0 {
				// Not an error: the rest were sealed, and running it again
				// would not open these.
				_, err = fmt.Fprintf(out, "%d could not be read with either key and were left as they were; their owners have to enter them again\n", done.Unreadable)
			}
			return err
		},
	})
	return cmd
}
