// Command e2eserver serves toolrack to the browser tests in e2e/: the real
// `toolrackd serve` on a loopback port, over a fresh copy of the migrated
// test database, with made-up MCP servers, the development relay, and a
// fixture of made-up people seeded through devseed. With -oidc it also runs
// a made-up sign-in provider and signs in through it.
//
// It prints one line of JSON to standard output once the server is ready:
// its address and the made-up people who sign in to it. It logs to standard
// error. It serves until it is interrupted or its standard input ends, then
// drops its database. A line of JSON on standard input of the form
// {"signInAs": {...}} says who is at the provider's keyboard.
//
// It is test tooling and is never built into a release.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jlrickert/cli-toolkit/toolkit"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/auth/oidctest"
	"github.com/jlrickert/toolrack/internal/db"
	"github.com/jlrickert/toolrack/internal/devseed"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
	"github.com/jlrickert/toolrack/internal/relayclient"
	"github.com/jlrickert/toolrack/internal/testutil"
	"github.com/jlrickert/toolrack/pkg/daemon"
)

// asServer makes this program the made-up MCP server on its standard input
// and output: what the relay starts for each of its servers.
const asServer = "TOOLRACK_E2E_STDIO_SERVER"

// The administrator every server is made with. These are made-up values for
// a database that lives as long as one test run.
const (
	adminName     = "admin"
	adminPassword = "toolrack-e2e-admin" //nolint:gosec // a made-up test value, not a credential
)

// Ready is what the program prints once the server is ready.
type Ready struct {
	URL string `json:"url"`
	// Admin is the server's administrator, who seeded it.
	Admin Person `json:"admin"`
	// People are the fixture's made-up people; they all sign in with
	// Password.
	People   []string `json:"people"`
	Password string   `json:"password"`
	// Token is an access token of the administrator's that may manage.
	Token string `json:"token"`
	// Issuer is the made-up sign-in provider's address, with -oidc.
	Issuer string `json:"issuer,omitempty"`
}

// Person is someone who signs in with a password.
type Person struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// command is a line of standard input.
type command struct {
	SignInAs *oidctest.Person `json:"signInAs"`
}

func main() {
	if os.Getenv(asServer) != "" {
		s := mcptest.NewServer()
		s.Describe(mcptest.ReleaseTool())
		_ = s.ServeStdio(context.Background())
		return
	}
	fixture := flag.String("fixture", devseed.Solo, "the fixture to seed: "+strings.Join(devseed.Fixtures(), ", "))
	withOIDC := flag.Bool("oidc", false, "sign in through a made-up provider too")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, stop, *fixture, *withOIDC); err != nil {
		fmt.Fprintln(os.Stderr, "e2eserver:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, stop context.CancelFunc, name string, withOIDC bool) error {
	fixture, err := devseed.Named(name)
	if err != nil {
		return err
	}
	admin := strings.TrimSpace(os.Getenv(testutil.TestDSNEnv))
	if admin == "" {
		return fmt.Errorf("%s is not set", testutil.TestDSNEnv)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	// The same template go test copies: making a template drops every other.
	key, setup, err := authtest.Migrated()
	if err != nil {
		return err
	}
	template, err := testutil.Template(ctx, admin, key, setup)
	if err != nil {
		return fmt.Errorf("prepare the template database: %w", err)
	}
	dsn, drop, err := testutil.CreateDB(ctx, admin, template, "toolrack_e2e_")
	if err != nil {
		return fmt.Errorf("create the database: %w", err)
	}
	defer func() {
		if err := drop(context.Background()); err != nil {
			log.Warn("drop the database", "error", err)
		}
	}()

	pool, err := db.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	accounts, err := auth.New(pool, auth.Options{})
	if err != nil {
		return err
	}
	// The administrator is made here, not by serve's bootstrap, so that they
	// are not asked to change their password first.
	if _, err := accounts.CreateUser(ctx, auth.NewUser{Username: adminName, Password: adminPassword, Admin: true}); err != nil {
		return fmt.Errorf("make the administrator: %w", err)
	}

	sets, err := mcptest.SetsHandler(mcptest.Sets(), map[string]string{"calendar": devseed.CalendarToken})
	if err != nil {
		return err
	}
	servers, err := listen(sets)
	if err != nil {
		return err
	}
	defer func() { _ = servers.Close() }()

	var issuer *oidctest.Issuer
	if withOIDC {
		if issuer, err = oidctest.Start(); err != nil {
			return err
		}
		defer issuer.Close()
	}

	serving, cancel := context.WithCancel(ctx)
	defer cancel()
	url, done, err := serve(serving, dsn, issuer, log)
	if err != nil {
		return err
	}
	defer func() { cancel(); <-done }()

	home, err := os.MkdirTemp("", "toolrack-e2e-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(home) }()
	ready, stopRelay, err := seed(ctx, accounts, pool, url, "http://"+servers.Addr, home, fixture, log)
	if err != nil {
		return err
	}
	defer stopRelay()
	if issuer != nil {
		ready.Issuer = issuer.URL
	}

	go follow(stop, issuer, log)
	// The passwords are the made-up ones of this test database.
	if err := json.NewEncoder(os.Stdout).Encode(ready); err != nil { //nolint:gosec // made-up test values
		return err
	}
	<-ctx.Done()
	return nil
}

// served is a server on a loopback port.
type served struct {
	*http.Server
	Addr string
}

// listen serves h on a loopback port.
func listen(h http.Handler) (*served, error) {
	l, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.Serve(l) }()
	return &served{Server: s, Addr: l.Addr().String()}, nil
}

// serve runs `toolrackd serve` on a free loopback port with a setting of
// its own and nothing inherited, and returns its address once it is ready.
// done is closed when serve has returned.
func serve(ctx context.Context, dsn string, issuer *oidctest.Issuer, log *slog.Logger) (string, <-chan struct{}, error) {
	for attempt := 0; ; attempt++ {
		addr, err := freePort()
		if err != nil {
			return "", nil, err
		}
		url := "http://" + addr
		rt, err := toolkit.NewRuntime(
			toolkit.WithRuntimeLogger(log),
			toolkit.WithRuntimeStream(&toolkit.Stream{In: strings.NewReader(""), Out: os.Stderr, Err: os.Stderr}),
		)
		if err != nil {
			return "", nil, err
		}
		for _, kv := range os.Environ() {
			if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "TOOLRACK_") {
				rt.Unset(name)
			}
		}
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return "", nil, err
		}
		settings := map[string]string{
			"TOOLRACK_DATABASE_URL":   dsn,
			"TOOLRACK_BASE_URL":       url,
			"TOOLRACK_SECRET_KEY":     base64.StdEncoding.EncodeToString(secret),
			"TOOLRACK_UPSTREAM_ALLOW": "127.0.0.1",
			"TOOLRACK_DEV_GALLERY":    "1",
			"TOOLRACK_LOG_LEVEL":      "warn",
		}
		if issuer != nil {
			settings["TOOLRACK_OIDC_ISSUER"] = issuer.URL
			settings["TOOLRACK_OIDC_CLIENT_ID"] = issuer.ClientID
		}
		for k, v := range settings {
			if err := rt.Set(k, v); err != nil {
				return "", nil, err
			}
		}

		root := daemon.NewRootCmd(rt, "e2e")
		root.SetArgs([]string{"serve", "--addr", addr})
		done := make(chan struct{})
		failed := make(chan error, 1)
		go func() {
			defer close(done)
			failed <- root.ExecuteContext(ctx)
		}()
		err = waitReady(ctx, url, failed)
		if err == nil {
			return url, done, nil
		}
		// Another program may have taken the port between choosing and
		// binding it.
		if attempt < 3 && strings.Contains(err.Error(), "address already in use") {
			continue
		}
		return "", nil, err
	}
}

// freePort returns a loopback address nothing listens on now.
func freePort() (string, error) {
	l, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer func() { _ = l.Close() }()
	return l.Addr().String(), nil
}

// waitReady waits for the server to say it is ready, or for serve to fail.
func waitReady(ctx context.Context, url string, failed <-chan error) error {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-failed:
			if err == nil {
				err = errors.New("serve returned before it was ready")
			}
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		res, err := http.Get(url + "/readyz") //nolint:gosec,noctx // the server this program started
		if err == nil {
			_ = res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return nil
			}
		}
	}
	return errors.New("the server was not ready within 30s")
}

// seed gives the administrator a managing token, runs the development relay
// as them, makes the development rack, and seeds the fixture. stop stops
// the relay.
func seed(ctx context.Context, accounts *auth.Service, pool *pgxpool.Pool, url, servers, home string, fixture devseed.Fixture, log *slog.Logger) (Ready, func(), error) {
	ready := Ready{URL: url, Admin: Person{Username: adminName, Password: adminPassword}, People: fixture.People, Password: devseed.FixturePassword}
	if ready.People == nil {
		ready.People = []string{}
	}
	relayToken := filepath.Join(home, "relay", "token")
	if err := devseed.Account(ctx, accounts, adminName, relayToken); err != nil {
		return ready, nil, err
	}
	secret, err := os.ReadFile(relayToken) //nolint:gosec // a file this program wrote
	if err != nil {
		return ready, nil, err
	}
	ready.Token = strings.TrimSpace(string(secret))

	plan := devseed.Default()
	plan.Wait = 30 * time.Second
	stopRelay, err := relay(url, ready.Token, plan, home, log)
	if err != nil {
		return ready, nil, err
	}
	you := &api.Client{Server: url, UserAgent: "e2eserver", Credential: ready.Token}
	if err := devseed.Rack(ctx, you, plan, filepath.Join(home, "shell", "token")); err != nil {
		stopRelay()
		return ready, nil, err
	}
	if fixture.Name == devseed.Solo {
		return ready, stopRelay, nil
	}
	gw := gateway.New(pool, gateway.Options{})
	defer gw.Close()
	if err := devseed.Seed(ctx, devseed.Seeder{Accounts: accounts, Gateway: gw, You: you, Servers: servers}, fixture); err != nil {
		stopRelay()
		return ready, nil, fmt.Errorf("the fixture %s: %w", fixture.Name, err)
	}
	return ready, stopRelay, nil
}

// relay runs the plan's relay as the token's person, each of its servers
// being this program on its standard input and output.
func relay(url, credential string, p devseed.Plan, home string, log *slog.Logger) (func(), error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cfg := relayclient.Config{Name: p.Relay, Servers: map[string]relayclient.Server{}}
	for _, c := range p.Connections {
		cfg.Servers[c.Server] = relayclient.Server{Command: exe, EnvFrom: []string{asServer}}
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = relayclient.New(relayclient.Options{
			Server: url, Credential: credential, Version: "e2e", Name: p.Relay, Config: cfg,
			Environ: append(os.Environ(), asServer+"=1"), Home: filepath.Join(home, "relay"), Logger: log,
		}).Run(ctx)
	}()
	return func() { stop(); <-done }, nil
}

// follow reads commands from standard input until it ends, then stops the
// program: the test run that started it has gone.
func follow(stop context.CancelFunc, issuer *oidctest.Issuer, log *slog.Logger) {
	defer stop()
	lines := bufio.NewScanner(os.Stdin)
	for lines.Scan() {
		var c command
		if err := json.Unmarshal(lines.Bytes(), &c); err != nil {
			log.Warn("a line of standard input is not a command", "error", err)
			continue
		}
		if c.SignInAs != nil {
			if issuer == nil {
				log.Warn("signInAs needs -oidc")
				continue
			}
			issuer.SignInAs(*c.SignInAs)
			// Said back, so the test goes to the provider only after this.
			_ = json.NewEncoder(os.Stdout).Encode(map[string]string{"done": "signInAs"})
		}
	}
}
