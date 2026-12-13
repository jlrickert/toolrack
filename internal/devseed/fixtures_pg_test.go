package devseed_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/devseed"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// servers starts the made-up servers a fixture connects to.
func servers(t *testing.T) string {
	t.Helper()
	h, err := mcptest.SetsHandler(mcptest.Sets(), map[string]string{"calendar": devseed.CalendarToken})
	require.NoError(t, err)
	srv := httptest.NewServer(h)
	// The gateway keeps a stream open to each; Close would wait for them.
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	return srv.URL
}

// seeded seeds a fixture for ada, as the stack does: her relay's rack,
// then the fixture. It returns her client and what Seed is given.
func seeded(t *testing.T, w *world, name string) (*api.Client, devseed.Seeder, devseed.Fixture) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	signIn := filepath.Join(dir, "relay", "token")
	plan := devseed.Default()
	plan.Wait = 30 * time.Second
	require.NoError(t, devseed.Account(ctx, w.env.Auth, "ada", signIn))
	ada := &api.Client{Server: w.url, Credential: secret(t, signIn)}
	w.relay(t, plan, ada.Credential)
	require.NoError(t, devseed.Rack(ctx, ada, plan, filepath.Join(dir, "shell", "token")))

	f, err := devseed.Named(name)
	require.NoError(t, err)
	s := devseed.Seeder{Accounts: w.env.Auth, Gateway: w.gw, You: ada, Servers: servers(t)}
	require.NoError(t, devseed.Seed(ctx, s, f))
	return ada, s, f
}

// names returns the names of a namespace's connections.
func names(t *testing.T, c *api.Client, ns string) []string {
	t.Helper()
	have, err := c.Namespace(t.Context(), ns)
	require.NoError(t, err)
	var out []string
	for _, conn := range have.Connections {
		out = append(out, conn.Name)
	}
	slices.Sort(out)
	return out
}

// as signs in as a made-up person with the fixture's password, through
// the account's own sign-in, and returns a client with a token of theirs.
func as(t *testing.T, w *world, username string) *api.Client {
	t.Helper()
	ctx := t.Context()
	_, err := w.env.Auth.Login(ctx, username, devseed.FixturePassword, "127.0.0.1")
	require.NoError(t, err, "%s signs in with the fixture's password", username)
	u, err := w.env.Auth.UserByUsername(ctx, username)
	require.NoError(t, err)
	secret, _, err := w.env.Auth.MakeToken(ctx, u.ID, auth.NewToken{Name: "test", Manage: true})
	require.NoError(t, err)
	return &api.Client{Server: w.url, Credential: secret}
}

// Rule: every fixture seeds, and seeding it again makes nothing twice.
func TestEveryFixtureSeedsAndSeedsAgain(t *testing.T) {
	for _, name := range devseed.Fixtures() {
		t.Run(name, func(t *testing.T) {
			w := newWorldOf(t, "ada")
			ada, s, f := seeded(t, w, name)
			before := names(t, ada, "")
			require.NoError(t, devseed.Seed(t.Context(), s, f), "seeding again")
			require.Equal(t, before, names(t, ada, ""))
			for _, person := range f.People {
				u, err := w.env.Auth.UserByUsername(t.Context(), person)
				require.NoError(t, err)
				tokens, err := w.env.Auth.Tokens(t.Context(), u.ID)
				require.NoError(t, err)
				require.Empty(t, tokens, "%s's seeding token is revoked", person)
			}
		})
	}
}

// Rule: the full fixture holds what its tables say: a shared namespace
// owned by the person seeding, with members in their roles, a group, and
// racks given by policy; connections of each made-up person's own; three
// published connections; and published connections others added.
func TestTheFullFixtureHoldsWhatItSays(t *testing.T) {
	w := newWorldOf(t, "ada")
	ctx := t.Context()
	ada, _, _ := seeded(t, w, "full")

	team, err := w.env.Auth.SharedByName(ctx, "team")
	require.NoError(t, err)
	members, err := w.env.Auth.Members(ctx, team.ID)
	require.NoError(t, err)
	roles := map[string]string{}
	for _, m := range members {
		roles[m.Username] = m.Role
	}
	require.Equal(t, map[string]string{"ada": "owner", "pat": "administrator", "sam": "member", "lee": "member"}, roles)

	groups, err := ada.Groups(ctx, "team")
	require.NoError(t, err)
	require.Len(t, groups.Groups, 1)
	require.ElementsMatch(t, []string{"sam", "lee"}, groups.Groups[0].Members)

	policies, err := ada.Policies(ctx, "team")
	require.NoError(t, err)
	given := map[string]api.Policy{}
	for _, p := range policies.Policies {
		given[p.Rack] = p
	}
	require.True(t, given["default"].Everyone)
	require.Equal(t, []string{"reviewers"}, given["review"].Groups)
	require.Equal(t, []string{"lee"}, given["ops"].Members)
	require.Equal(t, []string{"files", "kims-files", "tickets"}, names(t, ada, "team"))

	// The racks a member is given are the ones the policies say.
	sam := as(t, w, "sam")
	racks, err := sam.Racks(ctx, "team")
	require.NoError(t, err)
	var samHas []string
	for _, r := range racks.Racks {
		samHas = append(samHas, r.Name)
	}
	require.ElementsMatch(t, []string{"default", "review"}, samHas)

	// Each person's own connections, and what they added.
	require.Equal(t, []string{"notes", "pats-calendar"}, names(t, sam, ""))
	require.Equal(t, []string{"calendar"}, names(t, as(t, w, "pat"), ""))
	require.Equal(t, []string{"tickets"}, names(t, as(t, w, "lee"), ""))
	require.Equal(t, []string{"files"}, names(t, as(t, w, "kim"), ""))
	require.Equal(t, []string{"deploy", "kims-files", "notes", "tickets"}, names(t, ada, ""))

	added, err := sam.Connection(ctx, "", "pats-calendar", api.ToolFilter{Limit: 100})
	require.NoError(t, err)
	require.Equal(t, "@pat/calendar", added.Connection.Source)
	require.NotEmpty(t, added.Tools, "an added connection lists its publisher's tools")

	// Anybody reads what is published, signed in or not.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.url+api.PublicPath, nil)
	require.NoError(t, err)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	require.Equal(t, http.StatusOK, res.StatusCode)
	var public api.PublishedConnections
	require.NoError(t, json.NewDecoder(res.Body).Decode(&public))
	var published []string
	for _, p := range public.Connections {
		published = append(published, p.Publisher+"/"+p.Name)
	}
	require.ElementsMatch(t, []string{"ada/tickets", "kim/files", "pat/calendar"}, published)

	// pat's calendar was added with its credential.
	calendar, err := as(t, w, "pat").Connection(ctx, "", "calendar", api.ToolFilter{Limit: 100})
	require.NoError(t, err)
	require.True(t, calendar.Connection.HasCredential)
	require.NotEmpty(t, calendar.Tools)
}

// Rule: a fixture that makes up the person seeding stops, and says so.
func TestSeedingRefusesAMadeUpPersonAsTheOneSeeding(t *testing.T) {
	w := newWorldOf(t, "pat")
	ctx := t.Context()
	signIn := filepath.Join(t.TempDir(), "relay-token")
	require.NoError(t, devseed.Account(ctx, w.env.Auth, "pat", signIn))
	f, err := devseed.Named("team")
	require.NoError(t, err)
	err = devseed.Seed(ctx, devseed.Seeder{Accounts: w.env.Auth, Gateway: w.gw, You: &api.Client{Server: w.url, Credential: secret(t, signIn)}}, f)
	require.ErrorContains(t, err, `named "pat", who is the person seeding`)
}
