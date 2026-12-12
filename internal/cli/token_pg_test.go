package cli_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/cli"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// Rule: a script makes, lists and ends access tokens with the CLI, with
// nobody at a terminal. The token is printed alone, once, and is served
// the rack it was made for. A person's sign-in and a token that manages
// may do this; a token made for an agent may not. Each command asks the
// server once.
func TestTokensAreMadeListedAndEndedFromAScript(t *testing.T) {
	site := newSite(t, true)
	env, gw, lib, srv := site.env, site.gw, site.lib, site.srv

	// What the commands ask is counted on the way to the server.
	var (
		mu    sync.Mutex
		asked []string
	)
	target, err := url.Parse(srv.URL)
	require.NoError(t, err)
	proxy := httputil.NewSingleHostReverseProxy(target)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Method+" "+r.URL.Path)
		mu.Unlock()
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)
	during := func(do func()) []string {
		mu.Lock()
		asked = nil
		mu.Unlock()
		do()
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), asked...)
	}

	ctx := t.Context()
	pat := env.User(t, "pat", false)
	secret, _ := env.CLISignIn(t, pat.ID, "laptop")
	c := gatewaytest.Connect(t, gw, pat.NamespaceID, "test", mcptest.New(t))
	review, err := gw.CreateRack(ctx, pat.NamespaceID, "review")
	require.NoError(t, err)
	gatewaytest.SetModeIn(t, gw, c, review.ID, gateway.ModeDirect, "echo")

	h := newHarness(t, "1.0.0").unattended()
	require.NoError(t, h.rt.Set(cli.EnvServer, front.URL))
	require.NoError(t, h.rt.Set(cli.EnvToken, secret))

	// What cannot be asked is said before the server is.
	//nolint:gosec // command lines, not credentials
	for args, want := range map[string]string{
		"token create":                           "accepts 1 arg",
		"token create ci --expires soon":         "is not a time",
		"token create ci --expires 0s":           "at least a second",
		"token create ci --manage --rack @pat/r": "not held to one rack",
		"token create ci --rack Review":          "cannot name a rack",
		"token create ci --manage --rack review": "not held to one rack",
		"token revoke first":                     "is not a token's id",
	} {
		var err error
		none := during(func() { _, _, err = h.run(strings.Fields(args)...) })
		require.ErrorContains(t, err, want, args)
		require.Empty(t, none, args)
	}

	// Made: the token alone on standard output, what it is on the other.
	var out, errOut string
	once := during(func() { out, errOut, err = h.run("token", "create", "build-7", "--rack", "review", "--expires", "24h") })
	require.NoError(t, err)
	require.Equal(t, []string{"POST " + api.AccountPath + "/tokens"}, once)
	made := strings.TrimSuffix(out, "\n")
	require.Regexp(t, `^trk_[0-9a-f]{64}$`, made)
	require.Contains(t, errOut, `"build-7", for the rack @pat/review. It expires `)
	require.Contains(t, errOut, "shown this once")
	require.NotContains(t, errOut, made)

	// It is served the rack it was made for.
	agent := newHarness(t, "1.0.0").unattended()
	require.NoError(t, agent.rt.Set(cli.EnvServer, srv.URL))
	require.NoError(t, agent.rt.Set(cli.EnvToken, made))
	session := agentOver(t, agent)
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "test__echo", Arguments: map[string]any{"text": "hi"}})
	require.NoError(t, err)
	require.JSONEq(t, `{"text":"hi"}`, res.Content[0].(*mcp.TextContent).Text)

	// As JSON, with the id a script revokes by. The default lasts 90 days.
	out, _, err = h.run("token", "create", "nightly", "--json")
	require.NoError(t, err)
	var nightly api.CreatedToken
	require.NoError(t, json.Unmarshal([]byte(out), &nightly))
	require.Equal(t, "@pat/default", nightly.Rack)
	require.NotNil(t, nightly.ExpiresAt)
	require.Equal(t, 90*24*time.Hour, nightly.ExpiresAt.Sub(nightly.CreatedAt))
	out, _, err = h.run("token", "create", "kept", "--expires", "never", "--json")
	require.NoError(t, err)
	var kept api.CreatedToken
	require.NoError(t, json.Unmarshal([]byte(out), &kept))
	require.Nil(t, kept.ExpiresAt)
	out, errOut, err = h.run("token", "create", "runner", "--manage", "--expires", "30d")
	require.NoError(t, err)
	managing := strings.TrimSuffix(out, "\n")
	require.Contains(t, errOut, "which may manage")

	// Listed, the newest first, and never with a token itself.
	once = during(func() { out, _, err = h.run("token", "list") })
	require.NoError(t, err)
	require.Equal(t, []string{"GET " + api.AccountPath + "/tokens"}, once)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Len(t, lines, 5)
	require.Regexp(t, `^ID +NAME +TOKEN +FOR +EXPIRES \(UTC\) +LAST USED \(UTC\)$`, lines[0])
	require.Regexp(t, `^\d+ +runner +trk_[0-9a-f]{8}… +managing +\d{4}-`, lines[1])
	require.Regexp(t, `^\d+ +kept +trk_\S+ +@pat/default +never +not yet$`, lines[2])
	require.Regexp(t, ` build-7 +trk_\S+ +@pat/review `, lines[4])
	require.NotContains(t, out, made)
	out, _, err = h.run("token", "list", "--json")
	require.NoError(t, err)
	var list api.Tokens
	require.NoError(t, json.Unmarshal([]byte(out), &list))
	require.Len(t, list.Tokens, 4)

	// A token that manages does the same, as a script that starts agents
	// would hold: it makes one, finds it, and ends it.
	require.NoError(t, h.rt.Set(cli.EnvToken, managing))
	out, _, err = h.run("token", "create", "from-runner", "--rack", "review", "--json")
	require.NoError(t, err)
	var fromRunner api.CreatedToken
	require.NoError(t, json.Unmarshal([]byte(out), &fromRunner))
	out, _, err = h.run("token", "list")
	require.NoError(t, err)
	require.Contains(t, out, "from-runner")
	id := strconv.FormatInt(fromRunner.ID, 10)
	once = during(func() { out, _, err = h.run("token", "revoke", id) })
	require.NoError(t, err)
	require.Equal(t, []string{"DELETE " + api.AccountPath + "/tokens/" + id}, once)
	require.Equal(t, "Token "+id+" is revoked.\n", out)
	_, err = lib.Authenticate(ctx, fromRunner.Secret)
	require.Error(t, err, "a revoked token is nobody")
	_, _, err = h.run("token", "revoke", id)
	require.ErrorContains(t, err, "you have no token "+id+" that still works")
	// It still does not see the rest of the account.
	_, err = (&api.Client{Server: srv.URL, Credential: managing}).Account(ctx)
	require.Error(t, err)

	// A token made for an agent makes, lists and ends nothing.
	require.NoError(t, h.rt.Set(cli.EnvToken, made))
	for _, args := range [][]string{{"token", "create", "more"}, {"token", "list"}, {"token", "revoke", strconv.FormatInt(nightly.ID, 10)}} {
		out, _, err = h.run(args...)
		require.Error(t, err, "toolrack %v", args)
		require.Empty(t, out)
	}
	person, err := lib.Authenticate(ctx, secret)
	require.NoError(t, err)
	live, err := lib.Tokens(ctx, person)
	require.NoError(t, err)
	require.Len(t, live, 4, "nothing was made or ended")

	// Signed out, the command says how to sign in.
	require.NoError(t, h.rt.Set(cli.EnvToken, ""))
	_, _, err = h.run("token", "list")
	require.ErrorContains(t, err, "toolrack login")
}
