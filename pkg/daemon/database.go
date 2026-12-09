package daemon

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jlrickert/cli-toolkit/toolkit"

	"github.com/jlrickert/toolrack/internal/config"
	"github.com/jlrickert/toolrack/internal/db"
)

// errNoDatabase says which setting names the database.
func errNoDatabase() error {
	return fmt.Errorf("set %s (or %s_FILE)", config.EnvDatabaseURL, config.EnvDatabaseURL)
}

// openDatabase opens the database from the database settings alone. The
// commands that mend things (user, secrets) use it, so that a mistake in
// any other setting cannot keep them from running. The caller closes the
// pool.
func openDatabase(ctx context.Context, rt *toolkit.Runtime) (*pgxpool.Pool, error) {
	cfg, err := config.LoadDatabase(rt)
	if err != nil {
		return nil, err
	}
	if cfg.URL.Empty() {
		return nil, errNoDatabase()
	}
	return db.Open(ctx, cfg.URL.Reveal())
}
