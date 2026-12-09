package daemon

import (
	"context"
	"fmt"
	"io"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/config"
	"github.com/jlrickert/toolrack/internal/db"
	"github.com/jlrickert/toolrack/internal/migrations"
)

// migrateCmd applies and inspects database migrations: the core's, then each
// extension's. It connects with the migration URL, which is meant for a role
// that owns the schema, and falls back to the runtime URL.
func migrateCmd(rt *toolkit.Runtime, exts []Extension) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Apply or inspect database migrations",
	}

	// run opens the pool and hands it to fn with the build's migration sets.
	run := func(fn func(ctx context.Context, pool *pgxpool.Pool, sets []migrations.Set, out io.Writer) error) func(*cobra.Command, []string) error {
		return func(cmd *cobra.Command, _ []string) error {
			// Only the database settings: a mistake in a setting `serve`
			// uses must not keep the schema from being migrated.
			cfg, err := config.LoadDatabase(rt)
			if err != nil {
				return err
			}
			if cfg.MigrateURL.Empty() {
				return fmt.Errorf("set %s or %s (or their _FILE forms) to run migrations", config.EnvMigrateDatabaseURL, config.EnvDatabaseURL)
			}
			sets, err := migrationSets(exts)
			if err != nil {
				return err
			}
			pool, err := db.Open(cmd.Context(), cfg.MigrateURL.Reveal())
			if err != nil {
				return err
			}
			defer pool.Close()
			return fn(cmd.Context(), pool, sets, cmd.OutOrStdout())
		}
	}

	status := func(ctx context.Context, pool *pgxpool.Pool, sets []migrations.Set, out io.Writer) error {
		statuses, err := migrations.Status(ctx, pool, sets...)
		if err != nil {
			return err
		}
		for _, st := range statuses {
			if _, err := fmt.Fprintf(out, "%s: version %d, %d pending\n", st.Name, st.Version, st.Pending); err != nil {
				return err
			}
		}
		return nil
	}

	cmd.AddCommand(
		&cobra.Command{
			Use:   "up",
			Short: "Apply all pending migrations",
			Args:  cobra.NoArgs,
			RunE: run(func(ctx context.Context, pool *pgxpool.Pool, sets []migrations.Set, out io.Writer) error {
				if err := migrations.Up(ctx, pool, sets...); err != nil {
					return err
				}
				return status(ctx, pool, sets, out)
			}),
		},
		&cobra.Command{
			Use:   "status",
			Short: "Show each migration set's applied version and pending count",
			Args:  cobra.NoArgs,
			RunE:  run(status),
		},
	)
	return cmd
}
