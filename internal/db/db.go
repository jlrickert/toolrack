// Package db opens toolrackd's PostgreSQL connection pool.
package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// connectTimeout bounds the first connection, so a wrong address fails at
// start instead of hanging.
const connectTimeout = 10 * time.Second

// errInvalidURL replaces pgx's parse error, which can quote the URL and with
// it the password.
var errInvalidURL = errors.New("db: the database URL is not a valid PostgreSQL connection string")

// Open returns a pool for url after checking that the database answers. The
// caller closes the pool. Errors never contain url.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errInvalidURL
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("db: create pool: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("db: connect to %s:%d: %w", cfg.ConnConfig.Host, cfg.ConnConfig.Port, err)
	}
	return pool, nil
}
