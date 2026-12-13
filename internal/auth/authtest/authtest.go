// Package authtest sets up accounts for tests that need a real database.
package authtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jlrickert/cli-toolkit/clock"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/httpauth"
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
	// Gate is the gate a core built from this Env is given. The zero Gate
	// says yes. Set it before building a core.
	Gate core.Gate
}

// New returns an Env, or skips the test when no test database is configured.
func New(t *testing.T) *Env {
	t.Helper()
	key, setup, err := Migrated()
	require.NoError(t, err)
	pool := testutil.NewPoolFrom(t, key, setup)
	clk := clock.NewTestClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	svc, err := auth.New(pool, auth.Options{Clock: clk, Hash: FastHash})
	require.NoError(t, err)
	return &Env{Pool: pool, Auth: svc, Clock: clk}
}

// Migrated returns the template key and the setup of a migrated database,
// for testutil.Template. Every program that copies one uses these, since
// making a template drops every other: two keys for the same database would
// drop each other's.
func Migrated() (string, func(context.Context, *pgxpool.Pool) error, error) {
	key, err := migrated()
	if err != nil {
		return "", nil, err
	}
	return key, setupMigrated, nil
}

func setupMigrated(ctx context.Context, pool *pgxpool.Pool) error {
	if err := migrations.Up(ctx, pool, migrations.Core()); err != nil {
		return err
	}
	// A namespace's id never equals a user's here, so a test that passes
	// one for the other fails instead of working by chance.
	_, err := pool.Exec(ctx, `ALTER TABLE toolrack.namespaces ALTER COLUMN id RESTART WITH 1000`)
	return err
}

// migrated names what a migrated database holds: every core migration's name
// and content. A changed migration therefore gets a new template.
func migrated() (string, error) {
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
	if err != nil {
		return "", err
	}
	return "authtest 1 " + hex.EncodeToString(sum.Sum(nil)), nil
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

// Core returns a core over this Env's accounts and, when one is given, a
// gateway and a provider.
func (e *Env) Core(gw *gateway.Service, provider *auth.OIDC) *core.Service {
	return core.New(core.Options{Accounts: e.Auth, Gateway: gw, Provider: provider, Gate: e.Gate})
}

// Guard returns the HTTP sign-in handling for a core: what turns a request
// into an actor.
func Guard(t *testing.T, c *core.Service, opts httpauth.Options) *httpauth.Guard {
	t.Helper()
	g, err := httpauth.New(c, opts)
	require.NoError(t, err)
	return g
}

// Door returns the middleware a test server puts in front of its routes,
// over a core with no gateway.
func (e *Env) Door(t *testing.T) func(http.Handler) http.Handler {
	t.Helper()
	return Guard(t, e.Core(nil, nil), httpauth.Options{}).Middleware
}

// Doors returns a core over this Env's accounts and a gateway (or none),
// with the HTTP sign-in handling in front of it: what a test server needs
// to mount the adapters.
func (e *Env) Doors(t *testing.T, gw *gateway.Service) (*core.Service, *httpauth.Guard) {
	t.Helper()
	lib := e.Core(gw, nil)
	return lib, Guard(t, lib, httpauth.Options{})
}
