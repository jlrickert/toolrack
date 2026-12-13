package devseed_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/devseed"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
	"github.com/jlrickert/toolrack/internal/relayclient"
	"github.com/jlrickert/toolrack/internal/server"
	"github.com/jlrickert/toolrack/internal/shape"
)

// asServer makes this test binary the test MCP server on its standard
// input and output: the program the relay starts below.
const asServer = "TOOLRACK_DEVSEED_TEST_SERVER"

func TestMain(m *testing.M) {
	if os.Getenv(asServer) != "" {
		s := mcptest.NewServer()
		s.Describe(mcptest.ReleaseTool())
		_ = s.ServeStdio(context.Background())
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// world is a server with one person, pat, and nothing else.
type world struct {
	env *authtest.Env
	gw  *gateway.Service
	url string
}

func newWorld(t *testing.T) *world { return newWorldOf(t, "pat") }

// newWorldOf is a server with one person, the one named. Its connections
// may reach the loopback address, where the made-up servers are.
func newWorldOf(t *testing.T, person string) *world {
	env := authtest.New(t)
	gw := gatewaytest.New(t, env, gateway.Options{Guard: gatewaytest.Loopback})
	lib, guard := env.Doors(t, gw)
	srv := httptest.NewServer(server.New(server.Options{
		Middleware: []func(http.Handler) http.Handler{guard.Middleware},
		Mounts: []func(chi.Router){
			api.Mount(api.ServerInfo{Name: "toolrack", Version: "9.9.9", Capabilities: api.Core}),
			api.MountAccount(api.AccountOptions{Core: lib, Guard: guard}),
			api.MountGateway(api.GatewayOptions{Core: lib, Version: "9.9.9"}),
			api.MountRelay(api.RelayOptions{Core: lib}),
			api.MountREST(api.RESTOptions{Core: lib}),
		},
		LongLived: []string{api.RelayPath},
	}))
	t.Cleanup(srv.Close)
	env.User(t, person, false)
	return &world{env: env, gw: gw, url: srv.URL}
}

// secret reads a file the seeding wrote.
func secret(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // a file this test wrote
	require.NoError(t, err)
	return strings.TrimSpace(string(b))
}

// relay runs the plan's relay, signed in with the secret, until the test
// ends.
func (w *world) relay(t *testing.T, p devseed.Plan, credential string) {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	cfg := relayclient.Config{Name: p.Relay, Servers: map[string]relayclient.Server{}}
	for _, c := range p.Connections {
		cfg.Servers[c.Server] = relayclient.Server{Command: exe, EnvFrom: []string{asServer}}
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = relayclient.New(relayclient.Options{
			Server: w.url, Credential: credential, Version: "9.9.9", Name: p.Relay, Config: cfg,
			Environ: append(os.Environ(), asServer+"=1"), Home: t.TempDir(),
		}).Run(ctx)
	}()
	t.Cleanup(func() { stop(); <-done })
}

// Rule: the seeding makes a managing token for the person it is told, which
// its relay runs on, a rack with every mode in it, and a token for the shell
// that manages as that person's sign-in does. Run again, it makes nothing
// twice. A shell token that cannot manage, left by an older seeding, is
// replaced.
func TestSeedingMakesEachThingOnce(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	dir := t.TempDir()
	signIn, token := filepath.Join(dir, "relay", "token"), filepath.Join(dir, "shell", "token")
	plan := devseed.Default()
	plan.Wait = 30 * time.Second

	require.NoError(t, devseed.Account(ctx, w.env.Auth, "pat", signIn))
	pat := &api.Client{Server: w.url, Credential: secret(t, signIn)}
	w.relay(t, plan, pat.Credential)
	require.NoError(t, devseed.Rack(ctx, pat, plan, token))

	who, err := pat.Whoami(ctx)
	require.NoError(t, err)
	require.Equal(t, "pat", who.Username)

	rack, err := pat.Rack(ctx, "", plan.Rack)
	require.NoError(t, err)
	starts := map[string]string{}
	for _, c := range rack.Connections {
		starts[c.Name] = c.Start
	}
	require.Equal(t, map[string]string{"notes": "direct", "tickets": "draft", "deploy": "draft"}, starts)
	deploy, err := pat.RackConnection(ctx, "", plan.Rack, "deploy", api.ToolFilter{Limit: 100})
	require.NoError(t, err)
	modes, rules := map[string]string{}, map[string]string{}
	for _, tool := range deploy.Tools {
		modes[tool.Name], rules[tool.Name] = tool.Mode, tool.Rule
	}
	require.Equal(t, "custom", modes["echo"])
	require.Equal(t, "custom", modes["release"])
	require.Equal(t, plan.Connections[2].Tools["release"].Rule, rules["release"], "the long rule is kept as it was written")
	require.Equal(t, "off", modes["hang"])
	require.Equal(t, "draft", modes["fail"])

	// The shell's token acts as the person and manages, and is held to no
	// rack.
	shell := &api.Client{Server: w.url, Credential: secret(t, token)}
	who, err = shell.Whoami(ctx)
	require.NoError(t, err)
	require.Equal(t, "pat", who.Username)
	require.True(t, who.Manage)
	_, err = shell.Raise(ctx, "", plan.Rack, api.NewRaise{Tools: []string{"tickets__echo"}, For: 60})
	require.NoError(t, err, "the shell's token raises a tool")
	_, err = shell.EndRaises(ctx, "", plan.Rack, nil)
	require.NoError(t, err)

	// A person turns a tool off and sets another themselves, a tool of the
	// plan loses its setting, and the seeding runs again.
	echo, release := tool(t, pat, plan.Rack, "deploy", "echo"), tool(t, pat, plan.Rack, "deploy", "release")
	_, err = pat.ChangeTools(ctx, "", "deploy", api.ToolChanges{Rack: plan.Rack, Modes: []api.ToolDecision{
		{Tool: echo.ID, Hash: echo.Hash, Mode: "direct"},
		{Tool: release.ID, Hash: release.Hash, Mode: "inherit"},
	}})
	require.NoError(t, err)
	_, err = pat.ChangeTools(ctx, "", "notes", api.ToolChanges{Rack: plan.Rack, Modes: []api.ToolDecision{{
		Tool: tool(t, pat, plan.Rack, "notes", "fail").ID, Hash: tool(t, pat, plan.Rack, "notes", "fail").Hash, Mode: "off",
	}}})
	require.NoError(t, err)
	before := [2]string{secret(t, signIn), secret(t, token)}
	require.NoError(t, devseed.Account(ctx, w.env.Auth, "pat", signIn))
	require.NoError(t, devseed.Rack(ctx, pat, plan, token))
	require.Equal(t, before, [2]string{secret(t, signIn), secret(t, token)}, "secrets that work are kept")
	require.Equal(t, "off", tool(t, pat, plan.Rack, "notes", "fail").Mode, "what a person set is left")
	require.Equal(t, "direct", tool(t, pat, plan.Rack, "deploy", "echo").Mode, "and so is a tool of the plan they set")
	again := tool(t, pat, plan.Rack, "deploy", "release")
	require.Equal(t, "custom", again.Mode, "a tool of the plan with no setting of its own is given the plan's")
	require.Equal(t, plan.Connections[2].Tools["release"].Rule, again.Rule)

	pat1, err := w.env.Auth.UserByUsername(ctx, "pat")
	require.NoError(t, err)
	tokens, err := w.env.Auth.Tokens(ctx, pat1.ID)
	require.NoError(t, err)
	require.Len(t, tokens, 2, "the relay's token and the shell's")
	signIns, err := w.env.Auth.CLISessions(ctx, pat1.ID)
	require.NoError(t, err)
	require.Empty(t, signIns, "nobody is signed in on a machine")
	ns, err := pat.Namespace(ctx, "")
	require.NoError(t, err)
	require.Len(t, ns.Connections, 3)

	// The shell's token is revoked, and it is made again.
	for _, made := range tokens {
		if made.Name == devseed.TokenName {
			require.NoError(t, w.env.Auth.RevokeToken(ctx, pat1.ID, made.ID))
		}
	}
	require.NoError(t, devseed.Rack(ctx, pat, plan, token))
	require.NotEqual(t, before[1], secret(t, token))
	_, err = (&api.Client{Server: w.url, Credential: secret(t, token)}).Whoami(ctx)
	require.NoError(t, err)

	// A token that cannot manage, as an older seeding left, is replaced.
	held, err := pat.CreateToken(ctx, api.NewToken{Name: "older shell", Rack: plan.Rack})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(token, []byte(held.Secret+"\n"), 0o600))
	require.NoError(t, devseed.Rack(ctx, pat, plan, token))
	who, err = (&api.Client{Server: w.url, Credential: secret(t, token)}).Whoami(ctx)
	require.NoError(t, err)
	require.True(t, who.Manage)

	// The relay's token is revoked: its relay is dropped, and the seeding
	// makes another, the only one of its name.
	for _, made := range tokens {
		if made.Name == devseed.RelayTokenName {
			require.NoError(t, w.env.Auth.RevokeToken(ctx, pat1.ID, made.ID))
		}
	}
	require.NoError(t, devseed.Account(ctx, w.env.Auth, "pat", signIn))
	require.NotEqual(t, before[0], secret(t, signIn))
	tokens, err = w.env.Auth.Tokens(ctx, pat1.ID)
	require.NoError(t, err)
	relays := 0
	for _, made := range tokens {
		if made.Name == devseed.RelayTokenName {
			relays++
			require.True(t, made.Manage)
		}
	}
	require.Equal(t, 1, relays)
}

// Rule: the long rule the seeding sets is one that can be used, laid out
// as Tidy lays one out, and it lets through the calls it was written for
// and no other.
func TestTheSeededRuleDecidesAsItSays(t *testing.T) {
	rule := devseed.Default().Connections[2].Tools["release"].Rule
	rules := shape.New()
	require.NoError(t, rules.Check(rule))
	tidy, err := rules.Tidy(rule)
	require.NoError(t, err)
	require.Equal(t, tidy, rule)

	for call, direct := range map[string]bool{
		`{"environment":"devel","service":"billing-api","version":"v1.4.2","strategy":"rolling"}`:                                  true,
		`{"environment":"staging","service":"billing-api","version":"v1.4.2","strategy":"all-at-once","dry_run":true}`:             true,
		`{"environment":"devel","service":"billing-api","version":"v1.4.2","strategy":"canary","regions":["us-east","eu-west"]}`:   true,
		`{"environment":"production","service":"billing-api","version":"v1.4.2","strategy":"rolling","dry_run":true}`:              false,
		`{"environment":"staging","service":"billing-api","version":"v1.4.2","strategy":"rolling"}`:                                false,
		`{"environment":"devel","service":"billing-api","version":"v1.4.2","strategy":"all-at-once"}`:                              false,
		`{"environment":"devel","service":"billing-api","version":"v1.4.2","strategy":"rolling","regions":["us-east","ap-south"]}`: false,
		`{"environment":"devel","service":"Billing API","version":"v1.4.2","strategy":"rolling"}`:                                  false,
		`{"environment":"devel","service":"billing-api","version":"latest","strategy":"rolling"}`:                                  false,
		`{"environment":"devel","service":"billing-api","version":"v1.4.2"}`:                                                       false,
	} {
		got, _ := rules.Direct(t.Context(), rule, json.RawMessage(call))
		require.Equal(t, direct, got, call)
	}
}

// Rule: when the seeding is told another person, the shell is given that
// person's token, not the one left from before.
func TestSeedingFollowsThePersonItIsTold(t *testing.T) {
	w := newWorld(t)
	w.env.User(t, "sam", false)
	ctx := t.Context()
	dir := t.TempDir()
	relayToken, token := filepath.Join(dir, "relay", "token"), filepath.Join(dir, "shell", "token")
	plan := devseed.Default()
	plan.Wait = 30 * time.Second

	for _, name := range []string{"pat", "sam"} {
		require.NoError(t, devseed.Account(ctx, w.env.Auth, name, relayToken))
		as := &api.Client{Server: w.url, Credential: secret(t, relayToken)}
		w.relay(t, plan, as.Credential)
		require.NoError(t, devseed.Rack(ctx, as, plan, token))
		who, err := (&api.Client{Server: w.url, Credential: secret(t, token)}).Whoami(ctx)
		require.NoError(t, err)
		require.Equal(t, name, who.Username)
	}
}

func tool(t *testing.T, c *api.Client, rack, connection, name string) api.Tool {
	t.Helper()
	have, err := c.RackConnection(t.Context(), "", rack, connection, api.ToolFilter{Limit: 100})
	require.NoError(t, err)
	for _, tool := range have.Tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("%s has no tool %s", connection, name)
	return api.Tool{}
}

// Rule: the seeding acts only for a person who is there, and says so when
// the one it is told is not.
func TestSeedingStopsForAPersonWhoIsNotThere(t *testing.T) {
	w := newWorld(t)
	path := filepath.Join(t.TempDir(), "relay-token")
	err := devseed.Account(t.Context(), w.env.Auth, "nobody", path)
	require.ErrorContains(t, err, `there is no user "nobody"`)
	require.NoFileExists(t, path)
}

// Rule: the seeding does not wait for ever for a relay that never comes.
func TestSeedingStopsWithoutItsRelay(t *testing.T) {
	w := newWorld(t)
	dir := t.TempDir()
	signIn := filepath.Join(dir, "relay-token")
	require.NoError(t, devseed.Account(t.Context(), w.env.Auth, "pat", signIn))
	plan := devseed.Default()
	plan.Wait = 0
	err := devseed.Rack(t.Context(), &api.Client{Server: w.url, Credential: secret(t, signIn)}, plan, filepath.Join(dir, "token"))
	require.ErrorContains(t, err, `does not offer the server "notes"`)
	require.NoFileExists(t, filepath.Join(dir, "token"))
}

// Rule: on a new database the seeding waits for the person it is told to
// sign in for the first time, says once that it waits, and gives up when
// they do not come.
func TestSeedingWaitsForAPersonsFirstSignIn(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	var said []string
	say := func(s string) { said = append(said, s) }

	require.NoError(t, devseed.WaitForPerson(ctx, w.env.Auth, "pat", time.Minute, say))
	require.Empty(t, said, "a person who is there is not waited for")

	go func() {
		time.Sleep(1500 * time.Millisecond)
		_, _ = w.env.Auth.CreateUser(context.Background(), auth.NewUser{Username: "sam", Password: authtest.Password})
	}()
	require.NoError(t, devseed.WaitForPerson(ctx, w.env.Auth, "sam", time.Minute, say))
	require.Len(t, said, 1)
	require.Contains(t, said[0], "sam")

	err := devseed.WaitForPerson(ctx, w.env.Auth, "nobody", 0, func(string) {})
	require.ErrorContains(t, err, "nobody did not sign in")
}
