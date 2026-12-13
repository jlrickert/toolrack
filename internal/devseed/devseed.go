// Package devseed fills a development server with something to try: an
// access token for one person that a relay runs on, the connections that
// relay offers, a rack that includes them, and an access token that the
// development shell signs in with. A fixture adds made-up people beside
// them, with connections of their own, a shared namespace, and connections
// they published and added.
//
// It is development tooling. Account makes a token nobody asked for, and
// Seed makes people and answers invitations for them, which only something
// holding the database can do, so nothing here is part of toolrackd or of
// the release image.
package devseed

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
)

const (
	// RelayTokenName is what the relay's access token is called on the
	// person's account page, and TokenName the one the shell is given.
	RelayTokenName = "dev relay"
	TokenName      = "dev shell"
)

// Account makes an access token that may manage for the person named
// username and writes it to path, for a relay to run on and for Rack to act
// with. A token already there that still works for that person is kept, and
// an older one of the same name is revoked, so there is one.
func Account(ctx context.Context, svc *auth.Service, username, path string) error {
	who, err := svc.UserByUsername(ctx, username)
	if errors.Is(err, auth.ErrNotFound) {
		return fmt.Errorf("there is no user %q here. Sign in once as that person, or name a user that exists", username)
	}
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(path); err == nil { //nolint:gosec // the path is the operator's own setting
		if t, owner, err := svc.AuthenticateToken(ctx, strings.TrimSpace(string(old))); err == nil && owner.ID == who.ID && t.Manage {
			return nil
		}
	}
	had, err := svc.Tokens(ctx, who.ID)
	if err != nil {
		return err
	}
	for _, t := range had {
		if t.Name == RelayTokenName {
			if err := svc.RevokeToken(ctx, who.ID, t.ID); err != nil {
				return err
			}
		}
	}
	secret, _, err := svc.MakeToken(ctx, who.ID, auth.NewToken{Name: RelayTokenName, Manage: true})
	if err != nil {
		return err
	}
	return keep(path, secret)
}

// WaitForPerson waits until there is a user named username, for at most
// wait: on a new database a person who signs in through a provider is not
// there until they first do. say is told once that it waits.
func WaitForPerson(ctx context.Context, svc *auth.Service, username string, wait time.Duration, say func(string)) error {
	deadline := time.Now().Add(wait)
	told := false
	for {
		_, err := svc.UserByUsername(ctx, username)
		if !errors.Is(err, auth.ErrNotFound) {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not sign in within %s", username, wait)
		}
		if !told {
			say(fmt.Sprintf("waiting up to %s for %s to sign in for the first time", wait, username))
			told = true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// keep writes a secret where only its owner reads it.
func keep(path, secret string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(secret+"\n"), 0o600)
}

// Plan is what Rack makes.
type Plan struct {
	// Relay names the relay whose servers become connections, and Rack the
	// rack that includes them.
	Relay, Rack string
	// Connections are the relay's servers to add. Each connection is named
	// as its server is.
	Connections []Connection
	// Wait is how long the relay is given to connect and offer them.
	Wait time.Duration
}

// Connection is one of the relay's servers, and how the rack includes it.
type Connection struct {
	Server string
	// Start is the starting mode: "direct" or "draft".
	Start string
	// Tools are the tools given a mode of their own, by name.
	Tools map[string]Tool
}

// Tool is a tool's own setting in the rack. Rule goes with the mode
// "custom".
type Tool struct{ Mode, Rule string }

// releaseRule is a rule with something in it, for the test server's release
// tool: never production, staging only as a dry run, devel unless all at
// once, a service and a version that look like one, and at most two regions
// of the two it names. It is written as Tidy lays a rule out.
const releaseRule = `args.environment in ["devel", "staging"] && (has(args.dry_run) && args.dry_run == true ||
args.environment == "devel" && args.strategy != "all-at-once") && args.service.matches("^[a-z][a-z0-9-]{1,30}$") &&
args.version.matches("^v[0-9]+\\.[0-9]+\\.[0-9]+$") && (!has(args.regions) ||
args.regions.size() <= 2 && args.regions.all(r, r in ["us-east", "eu-west"]))`

// Default is a rack with every mode in it: a direct connection, a draft
// one, and one with two custom tools, a short rule and a long one, and a
// tool that is off.
func Default() Plan {
	return Plan{
		Relay: "dev", Rack: "dev", Wait: 2 * time.Minute,
		Connections: []Connection{
			{Server: "notes", Start: "direct"},
			{Server: "tickets", Start: "draft"},
			{Server: "deploy", Start: "draft", Tools: map[string]Tool{
				"echo":    {Mode: "custom", Rule: `args.text == "devel"`},
				"release": {Mode: "custom", Rule: releaseRule},
				"hang":    {Mode: "off"},
			}},
		},
	}
}

// Rack makes the plan as the person c acts for, and writes an access
// token to tokenPath for the development shell to sign in with. The token
// may manage, as the person's own sign-in does: the shell is theirs to work
// in. What is already there is left as it is, so running it again
// changes nothing a person has since set: only a tool of the plan that has
// no setting of its own in the rack is given one.
func Rack(ctx context.Context, c *api.Client, p Plan, tokenPath string) error {
	ns, relay, err := offered(ctx, c, p)
	if err != nil {
		return err
	}
	for _, want := range p.Connections {
		if err := connect(ctx, c, ns, relay, want.Server); err != nil {
			return err
		}
	}

	racks, err := c.Racks(ctx, "")
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(racks.Racks, func(r api.Rack) bool { return r.Name == p.Rack }) {
		if _, err := c.AddRack(ctx, "", p.Rack); err != nil {
			return err
		}
	}
	for _, want := range p.Connections {
		if err := include(ctx, c, "", p.Rack, want); err != nil {
			return err
		}
	}
	return token(ctx, c, tokenPath)
}

// include has a namespace's rack include a connection, named as Server
// says, with its starting mode and the tools the plan sets. A connection
// the rack already includes is the person's to change: only a tool they
// gave no setting of its own is given the plan's, one the plan gained
// since, or the server did.
func include(ctx context.Context, c *api.Client, ns, rack string, want Connection) error {
	have, err := c.Rack(ctx, ns, rack)
	if err != nil {
		return err
	}
	had := slices.ContainsFunc(have.Connections, func(have api.Connection) bool { return have.Name == want.Server && have.Start != "" })
	if !had {
		if err := c.IncludeConnection(ctx, ns, rack, want.Server, want.Start); err != nil {
			return err
		}
	}
	return set(ctx, c, ns, rack, want, had)
}

// offered waits until the relay offers every server of the plan, and
// returns the namespace and the relay as they then are.
func offered(ctx context.Context, c *api.Client, p Plan) (api.Namespace, api.RelayDetail, error) {
	deadline := time.Now().Add(p.Wait)
	for {
		ns, err := c.Namespace(ctx, "")
		if err != nil {
			return ns, api.RelayDetail{}, err
		}
		// A relay that never connected is not there yet.
		relay, err := c.Relay(ctx, "", p.Relay)
		var refused *api.Error
		if err != nil && (!errors.As(err, &refused) || refused.Status != http.StatusNotFound) {
			return ns, relay, err
		}
		missing := ""
		for _, want := range p.Connections {
			if o, _ := offer(relay, want.Server); !o.Offered {
				missing = want.Server
				break
			}
		}
		if missing == "" {
			return ns, relay, nil
		}
		if time.Now().After(deadline) {
			return ns, relay, fmt.Errorf("the relay %q does not offer the server %q. Is it running and signed in as this person?", p.Relay, missing)
		}
		select {
		case <-ctx.Done():
			return ns, relay, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func offer(relay api.RelayDetail, server string) (api.RelayOffer, bool) {
	for _, o := range relay.Offers {
		if o.Server == server {
			return o, true
		}
	}
	return api.RelayOffer{}, false
}

// connect adds a connection for one of the relay's servers, named as the
// server is, unless it is there.
func connect(ctx context.Context, c *api.Client, ns api.Namespace, relay api.RelayDetail, server string) error {
	if o, _ := offer(relay, server); o.Connection != "" {
		return nil
	}
	if slices.ContainsFunc(ns.Connections, func(have api.Connection) bool { return have.Name == server }) {
		return fmt.Errorf("a connection named %q is already there and is not the relay's. Remove or rename it", server)
	}
	added, err := c.AddConnection(ctx, "", api.NewConnection{Name: server, Relay: relay.Relay.Name, Server: server})
	if err != nil {
		return err
	}
	if added.ListError != "" {
		return fmt.Errorf("the connection %q was added, but its tools could not be listed: %s", server, added.ListError)
	}
	return nil
}

// set gives the tools the plan names their own setting in the rack. In a
// connection the rack had already, a tool that has a setting keeps it.
func set(ctx context.Context, c *api.Client, ns, rack string, want Connection, had bool) error {
	if len(want.Tools) == 0 {
		return nil
	}
	have, err := c.RackConnection(ctx, ns, rack, want.Server, api.ToolFilter{Limit: 100})
	if err != nil {
		return err
	}
	changes := api.ToolChanges{Rack: rack}
	found := 0
	for _, t := range have.Tools {
		set, ok := want.Tools[t.Name]
		if !ok {
			continue
		}
		found++
		if had && t.Setting != "inherit" {
			continue
		}
		changes.Modes = append(changes.Modes, api.ToolDecision{Tool: t.ID, Hash: t.Hash, Mode: set.Mode, Rule: set.Rule})
	}
	if found != len(want.Tools) {
		return fmt.Errorf("the connection %q does not offer every tool the plan sets", want.Server)
	}
	if len(changes.Modes) == 0 {
		return nil
	}
	_, err = c.ChangeTools(ctx, ns, want.Server, changes)
	return err
}

// token writes an access token that may manage to path, unless the one
// there still does so for the person c acts for: a token left from seeding
// someone else, or one that cannot manage, is replaced. An earlier one is
// left where it is, since a managing token may make tokens and may not read
// or revoke its owner's.
func token(ctx context.Context, c *api.Client, path string) error {
	who, err := c.Whoami(ctx)
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(path); err == nil { //nolint:gosec // the path is the operator's own setting
		with := *c
		with.Credential = strings.TrimSpace(string(old))
		if have, err := with.Whoami(ctx); err == nil && have.Username == who.Username && have.Manage {
			return nil
		}
	}
	made, err := c.CreateToken(ctx, api.NewToken{Name: TokenName, Manage: true})
	if err != nil {
		return err
	}
	return keep(path, made.Secret)
}
