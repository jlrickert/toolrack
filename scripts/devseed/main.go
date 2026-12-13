// Command devseed fills a development server with something to try. The
// compose stack runs it; it is never part of a release.
//
//	devseed account    make a managing token for the person TOOLRACK_DEV_USER names,
//	                   straight in the database at TOOLRACK_DATABASE_URL
//	devseed rack       as that person, at TOOLRACK_SERVER: add the connections the
//	                   relay offers, make the rack "dev", and write a managing
//	                   token for the development shell; then seed the fixture
//
// The relay's token is written to DEVSEED_RELAY_TOKEN_FILE, for the relay
// and for `devseed rack`, and the shell's to DEVSEED_TOKEN_FILE. With
// DEVSEED_WAIT_FOR_PERSON set to a duration, such as 10m, `devseed account`
// waits that long for the person to sign in for the first time, at
// DEVSEED_SIGN_IN_URL.
//
// The fixture is the one TOOLRACK_DEV_FIXTURE names, or else the one seeded
// last, kept in DEVSEED_STATE_DIR, or else solo. Any but solo makes up
// people in the database at TOOLRACK_DATABASE_URL, and connects them to the
// made-up servers at DEVSEED_FIXTURES_URL.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/db"
	"github.com/jlrickert/toolrack/internal/devseed"
	"github.com/jlrickert/toolrack/internal/gateway"
)

const (
	envUser      = "TOOLRACK_DEV_USER"
	envBootstrap = "TOOLRACK_BOOTSTRAP_ADMIN_USER"
	envDatabase  = "TOOLRACK_DATABASE_URL"
	envServer    = "TOOLRACK_SERVER"
	envRelay     = "DEVSEED_RELAY_TOKEN_FILE" //nolint:gosec // the name of a setting, not a secret
	envToken     = "DEVSEED_TOKEN_FILE"       //nolint:gosec // the name of a setting, not a secret
	envFixture   = "TOOLRACK_DEV_FIXTURE"
	envState     = "DEVSEED_STATE_DIR"
	envServers   = "DEVSEED_FIXTURES_URL"
	envWait      = "DEVSEED_WAIT_FOR_PERSON"
	envSignIn    = "DEVSEED_SIGN_IN_URL"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "devseed:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("want one command: account or rack")
	}
	switch args[0] {
	case "account":
		return account(ctx)
	case "rack":
		return rack(ctx)
	}
	return fmt.Errorf("unknown command %q: want account or rack", args[0])
}

// need returns the value of a setting, or says it is missing.
func need(name string) (string, error) {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return "", fmt.Errorf("%s is not set", name)
	}
	return v, nil
}

// person is who the seeded things belong to: the one named, or else the
// first administrator, who is there before anyone has signed in.
func person() string {
	for _, name := range []string{envUser, envBootstrap} {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			return v
		}
	}
	return "admin"
}

func account(ctx context.Context) error {
	url, err := need(envDatabase)
	if err != nil {
		return err
	}
	path, err := need(envRelay)
	if err != nil {
		return err
	}
	pool, err := db.Open(ctx, url)
	if err != nil {
		return err
	}
	defer pool.Close()
	svc, err := auth.New(pool, auth.Options{})
	if err != nil {
		return err
	}
	if v := strings.TrimSpace(os.Getenv(envWait)); v != "" {
		wait, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("%s: %w", envWait, err)
		}
		at := ""
		if url := strings.TrimSpace(os.Getenv(envSignIn)); url != "" {
			at = " at " + url
		}
		say := func(s string) { fmt.Printf("devseed: %s%s\n", s, at) }
		if err := devseed.WaitForPerson(ctx, svc, person(), wait, say); err != nil {
			return err
		}
	}
	if err := devseed.Account(ctx, svc, person(), path); err != nil {
		return fmt.Errorf("%w (%s names the person)", err, envUser)
	}
	fmt.Printf("devseed: the relay runs as %s\n", person())
	return nil
}

func rack(ctx context.Context) error {
	server, err := need(envServer)
	if err != nil {
		return err
	}
	relayToken, err := need(envRelay)
	if err != nil {
		return err
	}
	path, err := need(envToken)
	if err != nil {
		return err
	}
	secret, err := os.ReadFile(relayToken) //nolint:gosec // the path is the operator's own setting
	if err != nil {
		return err
	}
	state, err := need(envState)
	if err != nil {
		return err
	}
	fixture, err := devseed.Choose(os.Getenv(envFixture), filepath.Join(state, "fixture"))
	if err != nil {
		return fmt.Errorf("%w (%s names it)", err, envFixture)
	}
	plan := devseed.Default()
	c := &api.Client{Server: server, UserAgent: "devseed", Credential: strings.TrimSpace(string(secret))}
	if err := devseed.Rack(ctx, c, plan, path); err != nil {
		return err
	}
	fmt.Printf("devseed: the rack %s is ready\n", plan.Rack)
	if fixture.Name == devseed.Solo {
		fmt.Printf("devseed: the fixture is %s\n", fixture.Name)
		return nil
	}
	return seed(ctx, c, fixture)
}

// seed makes up the fixture's people and what they have.
func seed(ctx context.Context, c *api.Client, fixture devseed.Fixture) error {
	url, err := need(envDatabase)
	if err != nil {
		return err
	}
	servers, err := need(envServers)
	if err != nil {
		return err
	}
	pool, err := db.Open(ctx, url)
	if err != nil {
		return err
	}
	defer pool.Close()
	accounts, err := auth.New(pool, auth.Options{})
	if err != nil {
		return err
	}
	gw := gateway.New(pool, gateway.Options{})
	defer gw.Close()
	if err := devseed.Seed(ctx, devseed.Seeder{Accounts: accounts, Gateway: gw, You: c, Servers: servers}, fixture); err != nil {
		return fmt.Errorf("the fixture %s: %w", fixture.Name, err)
	}
	fmt.Printf("devseed: the fixture is %s; its people %s sign in with the password %s\n",
		fixture.Name, strings.Join(fixture.People, ", "), devseed.FixturePassword)
	return nil
}
