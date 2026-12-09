package daemon

import (
	"fmt"

	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/config"
	"github.com/jlrickert/toolrack/internal/db"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/secretbox"
)

// newBox builds the box credentials are sealed in from the configured keys.
// Without a key it is a box that stores nothing.
func newBox(keys config.Keys) (*secretbox.Box, error) {
	parse := func(name string, s config.Secret) ([]byte, error) {
		if s.Empty() {
			return nil, nil
		}
		key, err := secretbox.ParseKey(s.Reveal())
		if err != nil {
			// The cause could quote the key; the setting's name is enough.
			return nil, fmt.Errorf("%s must be %d random bytes in base64, such as the output of `openssl rand -base64 32`", name, secretbox.KeySize)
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
			"When it reports nothing left, remove " + config.EnvSecretKeyOld + ".",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			database, err := config.LoadDatabase(rt)
			if err != nil {
				return err
			}
			if database.URL.Empty() {
				return fmt.Errorf("set %s (or %s_FILE)", config.EnvDatabaseURL, config.EnvDatabaseURL)
			}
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
			pool, err := db.Open(ctx, database.URL.Reveal())
			if err != nil {
				return err
			}
			defer pool.Close()
			svc := gateway.New(pool, gateway.Options{Box: box, Logger: rt.Logger(), Clock: rt.Clock()})
			defer svc.Close()
			n, err := svc.Reseal(ctx)
			if err != nil {
				return fmt.Errorf("after %d credentials: %w", n, err)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "sealed %d credentials again with the current key\n", n)
			return err
		},
	})
	return cmd
}
