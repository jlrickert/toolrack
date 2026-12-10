// Package authtest sets up accounts for tests that need a real database.
package authtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jlrickert/cli-toolkit/clock"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/migrations"
	"github.com/jlrickert/toolrack/internal/testutil"
)

// Password is a password that passes the rules, for test users.
const Password = "correct horse battery"

// FastHash makes password hashing cheap enough for tests.
var FastHash = auth.HashParams{Memory: 64, Time: 1, Threads: 1}

// Env is a migrated database with an auth service on a clock the test
// controls.
type Env struct {
	Pool  *pgxpool.Pool
	Auth  *auth.Service
	Clock *clock.TestClock
}

// New returns an Env, or skips the test when no test database is configured.
func New(t *testing.T) *Env {
	t.Helper()
	pool := testutil.NewPoolFrom(t, migrated(t), func(ctx context.Context, pool *pgxpool.Pool) error {
		if err := migrations.Up(ctx, pool, migrations.Core()); err != nil {
			return err
		}
		// A namespace's id never equals a user's here, so a test that passes
		// one for the other fails instead of working by chance.
		_, err := pool.Exec(ctx, `ALTER TABLE toolrack.namespaces ALTER COLUMN id RESTART WITH 1000`)
		return err
	})
	clk := clock.NewTestClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	svc, err := auth.New(pool, auth.Options{Clock: clk, Hash: FastHash})
	require.NoError(t, err)
	return &Env{Pool: pool, Auth: svc, Clock: clk}
}

// migrated names what a migrated database holds: every core migration's name
// and content. A changed migration therefore gets a new template.
func migrated(t *testing.T) string {
	t.Helper()
	sum := sha256.New()
	fsys := migrations.Core().FS
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(sum, "%s %d\n", path, len(data))
		_, _ = sum.Write(data)
		return nil
	})
	require.NoError(t, err)
	return "authtest 1 " + hex.EncodeToString(sum.Sum(nil))
}

// User creates an account with Password.
func (e *Env) User(t *testing.T, username string, admin bool) auth.User {
	t.Helper()
	u, err := e.Auth.CreateUser(t.Context(), auth.NewUser{Username: username, Password: Password, Admin: admin})
	require.NoError(t, err)
	return u
}

// CLISignIn signs a machine's CLI in as a user, the way `toolrack login`
// does: it starts a sign-in, approves it as that user, and collects the
// secret.
func (e *Env) CLISignIn(t *testing.T, userID int64, machine string) (string, auth.CLISession) {
	t.Helper()
	ctx := t.Context()
	start, err := e.Auth.StartDevice(ctx, machine, "192.0.2.10")
	require.NoError(t, err)
	require.NoError(t, e.Auth.DecideDevice(ctx, userID, start.UserCode, true))
	secret, signIn, err := e.Auth.PollDevice(ctx, start.DeviceCode)
	require.NoError(t, err)
	return secret, signIn
}
