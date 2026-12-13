package devseed

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/gateway"
)

// SeedTokenName is what the access token a made-up person is seeded with
// is called. It lasts a few minutes and is revoked when seeding ends.
const SeedTokenName = "dev seed"

// seedTokenLifetime bounds a made-up person's seeding token, should
// seeding stop before it revokes it.
const seedTokenLifetime = 15 * time.Minute

// Seeder is what Seed works with.
type Seeder struct {
	// Accounts makes people, shared namespaces and their members, and the
	// tokens made-up people are seeded with.
	Accounts *auth.Service
	// Gateway turns publishing on.
	Gateway *gateway.Service
	// You acts as the person seeding, with a token that manages.
	You *api.Client
	// Servers is the address of the fixture server, which serves each
	// made-up server at /NAME/mcp.
	Servers string
}

// Seed makes what a fixture holds, after Rack. What is there already is
// left as it is, so running it again changes nothing a person has since
// set. The made-up people's tokens are revoked before it returns.
func Seed(ctx context.Context, s Seeder, f Fixture) (err error) {
	you, err := s.You.Whoami(ctx)
	if err != nil {
		return err
	}
	if slices.Contains(f.People, you.Username) {
		return fmt.Errorf("the fixture %q makes up a person named %q, who is the person seeding. Name another one in TOOLRACK_DEV_USER", f.Name, you.Username)
	}
	me, err := s.Accounts.UserByUsername(ctx, you.Username)
	if err != nil {
		return err
	}

	people, err := s.people(ctx, f.People)
	if err != nil {
		return err
	}
	clients := map[string]*api.Client{"": s.You}
	defer func() {
		// Revoked even when seeding stopped, and whatever ctx says.
		ctx := context.WithoutCancel(ctx)
		for _, p := range people {
			if p.token != 0 {
				err = errors.Join(err, s.Accounts.RevokeToken(ctx, p.id, p.token))
			}
		}
	}()
	for name, p := range people {
		secret, t, err := s.Accounts.MakeToken(ctx, p.id, auth.NewToken{Name: SeedTokenName, Lifetime: seedTokenLifetime, Manage: true})
		if err != nil {
			return err
		}
		p.token = t.ID
		people[name] = p
		as := *s.You
		as.Credential = secret
		clients[name] = &as
	}

	if err := s.switches(ctx, f); err != nil {
		return err
	}
	for _, who := range sortedKeys(f.Own) {
		for _, c := range f.Own[who] {
			if err := s.custom(ctx, clients[who], "", c); err != nil {
				return fmt.Errorf("%s's %s: %w", who, c.Set, err)
			}
		}
	}
	for _, sh := range f.Shared {
		if err := s.shared(ctx, me.ID, people, sh); err != nil {
			return fmt.Errorf("the namespace %s: %w", sh.Name, err)
		}
	}
	for _, p := range f.Publish {
		if err := publish(ctx, clients[p.Publisher], p); err != nil {
			return fmt.Errorf("publishing %s: %w", p.Connection, err)
		}
	}
	for _, a := range f.Add {
		if err := add(ctx, clients[a.Who], a); err != nil {
			return fmt.Errorf("adding %s: %w", a.Published, err)
		}
	}
	return nil
}

type person struct{ id, token int64 }

// people makes the made-up people who are not there yet.
func (s Seeder) people(ctx context.Context, names []string) (map[string]person, error) {
	out := map[string]person{}
	for _, name := range names {
		u, err := s.Accounts.UserByUsername(ctx, name)
		if errors.Is(err, auth.ErrNotFound) {
			u, err = s.Accounts.CreateUser(ctx, auth.NewUser{Username: name, DisplayName: strings.ToUpper(name[:1]) + name[1:], Password: FixturePassword})
		}
		if err != nil {
			return nil, fmt.Errorf("the person %s: %w", name, err)
		}
		out[name] = person{id: u.ID}
	}
	return out, nil
}

// switches turns on what the fixture needs. It turns nothing off.
func (s Seeder) switches(ctx context.Context, f Fixture) error {
	if f.Sharing {
		sh, err := s.Accounts.Sharing(ctx)
		if err != nil {
			return err
		}
		if !sh.PeopleMayMake {
			sh.PeopleMayMake = true
			if err := s.Accounts.SetSharing(ctx, sh); err != nil {
				return err
			}
		}
	}
	if f.Publishing {
		p, err := s.Gateway.Publishing(ctx)
		if err != nil {
			return err
		}
		if !p.PeopleMayPublish {
			if err := s.Gateway.SetPublishing(ctx, true); err != nil {
				return err
			}
		}
	}
	return nil
}

// custom adds a connection to one of the fixture server's made-up servers,
// unless the namespace has one of that name, and has its default rack
// include it.
func (s Seeder) custom(ctx context.Context, c *api.Client, ns string, want Custom) error {
	have, err := c.Namespace(ctx, ns)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(have.Connections, func(h api.Connection) bool { return h.Name == want.Set }) {
		n := api.NewConnection{Name: want.Set, Address: strings.TrimSuffix(s.Servers, "/") + "/" + want.Set + "/mcp"}
		if want.Set == "calendar" {
			n.Credential = &api.Credential{Kind: "bearer", Value: CalendarToken}
		}
		added, err := c.AddConnection(ctx, ns, n)
		if err != nil {
			return err
		}
		if added.ListError != "" {
			return fmt.Errorf("it was added, but its tools could not be listed: %s", added.ListError)
		}
	}
	return include(ctx, c, ns, gateway.DefaultRack, Connection{Server: want.Set, Start: want.Start, Tools: want.Tools})
}

// shared makes a shared namespace owned by the person seeding, puts its
// members in it, and gives it its connections, racks, groups and policies.
func (s Seeder) shared(ctx context.Context, ownerID int64, people map[string]person, want Shared) error {
	ns, err := s.Accounts.SharedByName(ctx, want.Name)
	if errors.Is(err, auth.ErrNotFound) {
		var m auth.Membership
		m, err = s.Accounts.MakeNamespace(ctx, want.Name, ownerID, false)
		ns.ID = m.NamespaceID
	}
	if err != nil {
		return err
	}
	members, err := s.Accounts.Members(ctx, ns.ID)
	if err != nil {
		return err
	}
	for _, name := range sortedKeys(want.Members) {
		if slices.ContainsFunc(members, func(m auth.Member) bool { return m.Username == name }) {
			continue
		}
		if err := s.join(ctx, ns.ID, want.Name, ownerID, people[name].id, name, want.Members[name]); err != nil {
			return fmt.Errorf("%s joining: %w", name, err)
		}
	}

	c := s.You
	for _, conn := range want.Connections {
		if err := s.custom(ctx, c, want.Name, conn); err != nil {
			return fmt.Errorf("its %s: %w", conn.Set, err)
		}
	}
	racks, err := c.Racks(ctx, want.Name)
	if err != nil {
		return err
	}
	for _, r := range want.Racks {
		if !slices.ContainsFunc(racks.Racks, func(have api.Rack) bool { return have.Name == r.Name }) {
			if _, err := c.AddRack(ctx, want.Name, r.Name); err != nil {
				return err
			}
		}
		for _, conn := range sortedKeys(r.Includes) {
			if err := include(ctx, c, want.Name, r.Name, Connection{Server: conn, Start: r.Includes[conn]}); err != nil {
				return err
			}
		}
	}

	groups, err := c.Groups(ctx, want.Name)
	if err != nil {
		return err
	}
	for _, g := range sortedKeys(want.Groups) {
		i := slices.IndexFunc(groups.Groups, func(have api.Group) bool { return have.Name == g })
		var in []string
		if i < 0 {
			if _, err := c.AddGroup(ctx, want.Name, g); err != nil {
				return err
			}
		} else {
			in = groups.Groups[i].Members
		}
		for _, who := range want.Groups[g] {
			if !slices.Contains(in, who) {
				if err := c.AddGroupMember(ctx, want.Name, g, who); err != nil {
					return err
				}
			}
		}
	}

	policies, err := c.Policies(ctx, want.Name)
	if err != nil {
		return err
	}
	for _, r := range want.Racks {
		var given api.Policy
		if i := slices.IndexFunc(policies.Policies, func(p api.Policy) bool { return p.Rack == r.Name }); i >= 0 {
			given = policies.Policies[i]
		}
		for _, g := range r.Groups {
			if !slices.Contains(given.Groups, g) {
				if err := c.GiveRack(ctx, want.Name, r.Name, api.Grantee{Group: g}); err != nil {
					return err
				}
			}
		}
		for _, m := range r.Members {
			if !slices.Contains(given.Members, m) {
				if err := c.GiveRack(ctx, want.Name, r.Name, api.Grantee{Member: m}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// join invites a person to a shared namespace and accepts for them, which
// only something holding the database can do: an invitation is its
// person's own to answer.
func (s Seeder) join(ctx context.Context, nsID int64, ns string, byID, userID int64, username, role string) error {
	if err := s.Accounts.Invite(ctx, nsID, username, role, byID); err != nil {
		return err
	}
	waiting, err := s.Accounts.InvitationsFor(ctx, userID)
	if err != nil {
		return err
	}
	for _, inv := range waiting {
		if inv.Namespace == ns {
			_, err := s.Accounts.AnswerInvitation(ctx, userID, inv.ID, true)
			return err
		}
	}
	return errors.New("the invitation was not found")
}

// publish publishes a connection of its publisher's own, unless it is.
func publish(ctx context.Context, c *api.Client, p Publication) error {
	have, err := c.Namespace(ctx, "")
	if err != nil {
		return err
	}
	i := slices.IndexFunc(have.Connections, func(h api.Connection) bool { return h.Name == p.Connection })
	if i < 0 {
		return fmt.Errorf("there is no connection %q to publish", p.Connection)
	}
	if have.Connections[i].Published {
		return nil
	}
	return c.Publish(ctx, p.Connection, p.Description)
}

// add adds a published connection, unless one of its name is there, and
// has the namespace's default rack include it.
func add(ctx context.Context, c *api.Client, a Addition) error {
	have, err := c.Namespace(ctx, a.Into)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(have.Connections, func(h api.Connection) bool { return h.Name == a.Name }) {
		if _, err := c.AddConnection(ctx, a.Into, api.NewConnection{Name: a.Name, Published: a.Published}); err != nil {
			return err
		}
	}
	return include(ctx, c, a.Into, gateway.DefaultRack, Connection{Server: a.Name, Start: a.Start})
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
