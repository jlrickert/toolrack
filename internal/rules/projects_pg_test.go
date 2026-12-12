package rules_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
	"github.com/jlrickert/toolrack/internal/relay"
)

// projected is a person whose default rack offers one tool, test__echo,
// and who forwards a project, site, with one server, db. The project's
// file makes query direct, write draft, deploy custom and drop off.
type projected struct {
	*world
	pat      auth.User
	person   asker
	upstream *mcptest.Server
	site     *gatewaytest.FakeRelay
}

const site = "site-1a2b3c4d"

var siteTools = []string{"deploy", "drop", "query", "write"}

func db(mode string) relay.Declared {
	return relay.Declared{Name: "db", Up: true, Mode: mode, Tools: []relay.DeclaredTool{
		{Name: "query", Mode: relay.ModeDirect},
		{Name: "drop", Mode: relay.ModeOff},
		{Name: "deploy", Mode: relay.ModeCustom, Rule: `args.env == "devel"`},
	}}
}

func newProjected(t *testing.T) *projected {
	t.Helper()
	p := &projected{world: newWorld(t)}
	p.pat = p.env.User(t, "pat", false)
	secret, _ := p.env.CLISignIn(t, p.pat.ID, "laptop")
	p.person = p.program(t, "a person's CLI sign-in", secret)
	p.upstream = mcptest.New(t)
	c := gatewaytest.Connect(t, p.gw, p.pat.NamespaceID, "test", p.upstream)
	gatewaytest.SetMode(t, p.gw, c, gateway.ModeDirect, "echo")
	p.site = gatewaytest.AttachProject(t, p.gw, p.pat, site, siteTools, db(relay.ModeDraft))
	return p
}

// in is an actor as the agent endpoint serves it in a project.
func (p *projected) in(t *testing.T, a core.Actor, rack, project string) core.Actor {
	t.Helper()
	served, err := p.core.ServeProject(t.Context(), a, rack, project)
	require.NoError(t, err)
	return served
}

func (p *projected) offered(t *testing.T, a core.Actor) []string {
	t.Helper()
	tools, err := p.core.OfferedTools(t.Context(), a)
	require.NoError(t, err)
	out := []string{}
	for _, tool := range tools {
		if !gateway.IsBuiltin(tool.FullName) {
			out = append(out, tool.FullName)
		}
	}
	return out
}

// Rule: a project's tools are offered to its person's agent only when the
// request names the project, beside the rack's and with the modes the
// project's file gives. A request that names no project, or one nobody
// forwarded, is offered the rack alone. An access token that cannot manage
// is served its rack and never a project, and nobody is served another
// person's.
func TestAProjectsToolsAreOfferedOnlyWithItsName(t *testing.T) {
	p := newProjected(t)
	ctx := t.Context()
	rack := []string{"test__echo"}
	with := []string{"db__deploy", "db__query", "db__write", "test__echo"}

	require.Equal(t, rack, p.offered(t, p.in(t, p.person.actor, "", "")))
	require.Equal(t, rack, p.offered(t, p.in(t, p.person.actor, "", "absent")))
	require.Equal(t, rack, p.offered(t, p.in(t, p.person.actor, "", "Not A Key")))
	here := p.in(t, p.person.actor, "", site)
	require.Equal(t, with, p.offered(t, here))

	// A token held to one rack is served that rack, whatever it names.
	token, _, err := p.core.CreateToken(ctx, p.person.actor, core.NewToken{Name: "agent"})
	require.NoError(t, err)
	held := p.in(t, p.program(t, "an agent's token", token).actor, "", site)
	require.Equal(t, rack, p.offered(t, held))
	_, err = p.core.CallTool(ctx, held, "db__query", json.RawMessage(`{}`))
	require.ErrorIs(t, err, core.ErrNoSuchTool)

	// Another person naming the same key is served nothing of it.
	sam := p.env.User(t, "sam", false)
	theirs, _ := p.env.CLISignIn(t, sam.ID, "desk")
	other := p.in(t, p.program(t, "another person", theirs).actor, "", site)
	require.Empty(t, p.offered(t, other))
	_, err = p.core.CallTool(ctx, other, "db__query", json.RawMessage(`{}`))
	require.ErrorIs(t, err, core.ErrNoSuchTool)

	// Calls meet the file's modes: direct runs, off does not exist, a rule
	// decides a custom one, and draft needs a draft.
	res, err := p.core.CallTool(ctx, here, "db__query", json.RawMessage(`{"q":1}`))
	require.NoError(t, err)
	require.Equal(t, `db: {"q":1}`, gatewaytest.Text(t, res))
	_, err = p.core.CallTool(ctx, here, "db__drop", json.RawMessage(`{}`))
	require.ErrorIs(t, err, core.ErrNoSuchTool)
	_, err = p.core.CallTool(ctx, p.in(t, p.person.actor, "", ""), "db__query", json.RawMessage(`{}`))
	require.ErrorIs(t, err, core.ErrNoSuchTool)
	res, err = p.core.CallTool(ctx, here, "db__deploy", json.RawMessage(`{"env":"devel"}`))
	require.NoError(t, err)
	require.False(t, res.IsError)
	for _, held := range []struct{ tool, args string }{{"db__deploy", `{"env":"production"}`}, {"db__write", `{}`}} {
		res, err = p.core.CallTool(ctx, here, held.tool, json.RawMessage(held.args))
		require.NoError(t, err)
		require.True(t, res.IsError, held.tool)
		require.Contains(t, gatewaytest.Text(t, res), "needs a draft", held.tool)
	}
	require.Equal(t, 2, p.site.Calls())

	// The file is read again: what it says now holds at once.
	p.site.Declare(t, p.gw, p.pat, site, relay.Declared{Name: "db", Up: true, Mode: relay.ModeOff, Tools: []relay.DeclaredTool{
		{Name: "drop", Mode: relay.ModeDirect},
		{Name: "deploy", Mode: relay.ModeCustom, Rule: `this is no rule`},
	}})
	require.Equal(t, []string{"db__deploy", "db__drop", "test__echo"}, p.offered(t, here))
	// A rule that cannot be used makes its tool draft, the narrower thing.
	res, err = p.core.CallTool(ctx, here, "db__deploy", json.RawMessage(`{"env":"devel"}`))
	require.NoError(t, err)
	require.True(t, res.IsError)

	// A tool whose definition changed is taken with the listing it came
	// in: the file names the server, and no page could accept it.
	p.site.Describe("Does something else now.")
	p.site.Declare(t, p.gw, p.pat, site, db(relay.ModeDraft))
	require.Eventually(t, func() bool {
		view, err := p.core.Relay(ctx, p.person.actor, core.Own, site)
		require.NoError(t, err)
		return len(view.Servers) == 1 && len(view.Servers[0].Tools) == 4 && view.Servers[0].Tools[0].Description == "Does something else now."
	}, 10*time.Second, 5*time.Millisecond)
	require.Equal(t, with, p.offered(t, here))
}

// Rule: a project's file sets the modes of the project's own tools and of
// nothing else. No workflow of a person's reads or changes a project's
// connection, so nothing a person set is the file's to undo; and a server
// the file names like one of the person's own connections is hidden by it,
// so a name an agent uses is always the tool its person chose.
func TestAProjectsFileReachesOnlyItsOwnTools(t *testing.T) {
	p := newProjected(t)
	ctx := t.Context()

	// The project's server is in none of the person's lists.
	_, err := p.core.Connection(ctx, p.person.actor, core.Own, core.ByName("db"), "", core.ToolFilter{})
	require.ErrorIs(t, err, core.ErrNotFound)
	err = p.core.IncludeConnection(ctx, p.person.actor, core.Own, "", core.ByName("db"), core.ModeDirect)
	require.ErrorIs(t, err, core.ErrNotFound)
	ns, err := p.core.Namespace(ctx, p.person.actor, core.Own)
	require.NoError(t, err)
	for _, c := range ns.Connections {
		require.NotEqual(t, "db", c.Name)
	}
	view, err := p.core.Relay(ctx, p.person.actor, core.Own, site)
	require.NoError(t, err)
	var query core.Tool
	for _, tool := range view.Servers[0].Tools {
		if tool.Name == "query" {
			query = tool
		}
	}
	require.NotZero(t, query.ID)
	_, err = p.core.ChangeTools(ctx, p.person.actor, core.Own, core.ByName("db"), core.ToolChanges{
		Modes: []core.ModeChange{{Seen: core.Seen{ToolID: query.ID, Hash: query.Hash}, Mode: core.ModeOff}},
	})
	require.ErrorIs(t, err, core.ErrNotFound)

	// A second project names a server test, as the person's connection is
	// named, and makes everything in it direct. The person's own stays
	// what it was: echo direct, and fail off.
	other := "other-5e6f7a8b"
	shadow := gatewaytest.AttachProject(t, p.gw, p.pat, other, []string{"echo", "fail"},
		relay.Declared{Name: "test", Up: true, Mode: relay.ModeDirect})
	there := p.in(t, p.person.actor, "", other)
	require.Equal(t, []string{"test__echo"}, p.offered(t, there))
	res, err := p.core.CallTool(ctx, there, "test__echo", json.RawMessage(`{"text":"hi"}`))
	require.NoError(t, err)
	require.False(t, res.IsError)
	_, err = p.core.CallTool(ctx, there, "test__fail", json.RawMessage(`{}`))
	require.ErrorIs(t, err, core.ErrNoSuchTool)
	require.Zero(t, shadow.Calls(), "the call went to the person's own connection")
	// And one project is not served another's tools.
	require.NotContains(t, strings.Join(p.offered(t, there), " "), "db__")
}

// Rule: a step for a project's tool is applied by its person from a
// browser, which names no project. The draft was written in the project,
// and its steps are the project's tools still.
func TestAProjectsStepIsAppliedFromTheBrowser(t *testing.T) {
	p := newProjected(t)
	ctx := t.Context()
	here := p.in(t, p.person.actor, "", site)
	id := p.drafted(t, here, "Write a row", `"tool":"db__write","arguments":{"row":1}`)

	browser := p.browser(t, "a person's browser", "pat")
	view, err := p.core.Draft(ctx, browser.actor, core.Own, id)
	require.NoError(t, err)
	require.Len(t, view.Steps, 1)
	require.NoError(t, p.core.ApplyDraft(ctx, browser.actor, core.Own, id, view.Draft.Version, []int64{view.Steps[0].ID}))
	done := p.applied(t, browser.actor, id)
	require.Equal(t, core.DraftApplied, done.Draft.State)
	require.Equal(t, 1, p.site.Calls())
}

// Rule: forwarding a project asks what running a relay asks, a CLI
// sign-in or a token made to manage, so a credential made for an agent
// forwards nothing. Forgetting a project takes its tools away and ends the
// relay that forwards it.
func TestAProjectIsForwardedWithWhatARelayNeeds(t *testing.T) {
	p := newProjected(t)
	ctx := t.Context()
	token, _, err := p.core.CreateToken(ctx, p.person.actor, core.NewToken{Name: "agent"})
	require.NoError(t, err)
	agent := p.program(t, "an agent's token", token)
	_, _, err = p.core.AttachRelay(ctx, agent.actor, "", &core.ProjectName{Key: "mine-00000000", Label: "mine"}, &gatewaytest.FakeRelay{})
	require.Contains(t, core.UserText(err), "This credential cannot run one")
	_, _, err = p.core.AttachRelay(ctx, core.Actor{}, "", &core.ProjectName{Key: "mine-00000000", Label: "mine"}, &gatewaytest.FakeRelay{})
	require.Error(t, err)
	// A project being forwarded is not taken over.
	_, _, err = p.core.AttachRelay(ctx, p.person.actor, "", &core.ProjectName{Key: site, Label: "site"}, &gatewaytest.FakeRelay{})
	require.ErrorIs(t, err, core.ErrRelayNameTaken)

	list, err := p.core.Relays(ctx, p.person.actor, core.Own)
	require.NoError(t, err)
	require.Len(t, list.Relays, 1)
	require.True(t, list.Relays[0].Directory)
	require.True(t, list.Relays[0].Connected)
	require.Equal(t, 1, list.Relays[0].Servers)
	require.Equal(t, 3, list.Relays[0].Tools)

	require.NoError(t, p.core.ForgetRelay(ctx, p.person.actor, core.Own, site))
	require.Equal(t, relay.CodeDisconnect, p.site.Closed())
	require.Equal(t, []string{"test__echo"}, p.offered(t, p.in(t, p.person.actor, "", site)))
	require.ErrorIs(t, p.core.ForgetRelay(ctx, p.person.actor, core.Own, site), core.ErrNotFound)
}
