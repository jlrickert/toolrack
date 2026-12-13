package rules_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
	"github.com/jlrickert/toolrack/internal/relay"
	"github.com/jlrickert/toolrack/internal/testutil"
)

// sent returns the statements the database was sent while do ran. The
// ones that only open and close a transaction are left out: they say
// nothing about what a workflow reads or writes.
func (w *world) sent(do func()) []testutil.Statement {
	var out []testutil.Statement
	for _, s := range w.trace.During(do) {
		switch strings.ToLower(strings.TrimSpace(s.SQL)) {
		case "begin", "commit", "rollback":
		default:
			out = append(out, s)
		}
	}
	return out
}

// listing writes statements out for a failed count, so the message shows
// which one was not expected.
func listing(list []testutil.Statement) string {
	var b strings.Builder
	for _, s := range list {
		text := strings.Join(strings.Fields(s.SQL), " ")
		if len(text) > 110 {
			text = text[:110] + "…"
		}
		b.WriteString("\n  " + text)
	}
	return b.String()
}

// busy is a namespace with something in it: a connection whose server
// lists tools, one of them offered, and calls made through it.
type busy struct {
	*world
	pat           auth.User
	person, agent asker
	secret, token string
	upstream      *mcptest.Server
	connection    gateway.Connection
}

func newBusy(t *testing.T, calls int) *busy {
	t.Helper()
	b := &busy{world: newWorld(t)}
	ctx := t.Context()
	pat := b.env.User(t, "pat", false)
	b.pat = pat
	b.secret, _ = b.env.CLISignIn(t, pat.ID, "laptop")
	b.person = b.program(t, "a person's CLI sign-in", b.secret)
	b.upstream = mcptest.New(t)
	b.connection = gatewaytest.Connect(t, b.gw, pat.NamespaceID, "test", b.upstream)
	gatewaytest.SetMode(t, b.gw, b.connection, gateway.ModeDirect, "echo")
	var err error
	b.token, _, err = b.core.CreateToken(ctx, b.person.actor, core.NewToken{Name: "agent"})
	require.NoError(t, err)
	_, err = b.core.AddRack(ctx, b.person.actor, core.Own, "spare")
	require.NoError(t, err)
	b.agent = b.throughRack(t, b.program(t, "an agent", b.token))
	// A machine's relay that is remembered. It offered nothing, so nothing
	// was listed for it while the statements below are counted.
	gatewaytest.AttachRelay(t, b.gw, pat.ID, "laptop").Detach()
	for range calls {
		_, err = b.core.CallTool(ctx, b.agent.actor, "test__echo", json.RawMessage(`{"text":"hi"}`))
		require.NoError(t, err)
	}
	return b
}

// Rule: a workflow costs a fixed, small number of statements, whatever the
// namespace holds. Each number below is the workflow's whole cost at the
// database; a change that adds a statement fails here and has to say why.
func TestAWorkflowCostsAFixedNumberOfStatements(t *testing.T) {
	b := newBusy(t, 3)
	ctx := t.Context()
	browser := b.browser(t, "a person's browser", "pat")
	echo := gatewaytest.Tool(t, b.gw, b.connection, "echo")
	mode, submitted := core.ModeDirect, 0
	token := b.program(t, "an agent's token", b.token)
	fail := gatewaytest.Tool(t, b.gw, b.connection, "fail")
	_, err := b.core.ChangeTools(ctx, b.person.actor, core.Own, core.ByName("test"), core.ToolChanges{
		Modes: []core.ModeChange{{Seen: core.Seen{ToolID: fail.ID, Hash: fail.Hash}, Mode: core.ModeCustom, Rule: `args.environment == "devel"`}},
	})
	require.NoError(t, err)
	step := `"tool":"test__echo","arguments":{"text":"hi"}`
	draft := b.drafted(t, b.agent.actor, "Say hi", step, step, step)
	spare := b.drafted(t, b.agent.actor, "Say hi again", step)
	of := func(tool, args string) func() error {
		return func() error {
			res, err := b.core.CallTool(ctx, b.agent.actor, gateway.ReservedName+"__"+tool, json.RawMessage(fmt.Sprintf(args, draft)))
			if err == nil && res.IsError {
				err = errors.New(gatewaytest.Text(t, res))
			}
			return err
		}
	}

	gatewaytest.AttachProject(t, b.gw, b.pat, "site-1a2b3c4d", nil, relay.Declared{Name: "db", Up: true, Mode: relay.ModeDirect})
	inProject, err := b.core.ServeProject(ctx, b.person.actor, "", "site-1a2b3c4d")
	require.NoError(t, err)

	// A shared namespace the person owns. Who is in which namespace comes
	// with the person, so acting in one costs what acting in their own does.
	_, err = b.env.Auth.MakeNamespace(ctx, "team", b.pat.ID, false)
	require.NoError(t, err)
	owner := b.program(t, "the owner of a shared namespace", b.secret)

	costs := []struct {
		name string
		want int
		do   func() error
	}{
		// Finding out who is asking is one statement, however they signed in.
		{"who a token is", 1, func() error { _, err := b.core.Authenticate(ctx, b.token); return err }},
		{"who a CLI sign-in is", 1, func() error { _, err := b.core.Authenticate(ctx, b.secret); return err }},
		{"who a browser is", 1, func() error { _, err := b.core.Browser(ctx, browser.cookie.Value); return err }},

		// What an agent does all day. Its token's rack came with the token,
		// so being served it reads nothing; a rack that is named is looked
		// up once.
		{"serve a token its rack", 0, func() error { _, err := b.core.Serve(ctx, token.actor, ""); return err }},
		{"serve a person a rack they name", 1, func() error { _, err := b.core.Serve(ctx, b.person.actor, "spare"); return err }},
		{"list the tools an agent is offered", 1, func() error {
			_, err := b.core.OfferedTools(ctx, b.agent.actor)
			return err
		}},
		// Find the tool, and record the call.
		{"call a tool", 2, func() error {
			_, err := b.core.CallTool(ctx, b.agent.actor, "test__echo", json.RawMessage(`{"text":"hi"}`))
			return err
		}},

		// A rule is evaluated in memory: a call it lets through costs what a
		// direct call costs, and so does one it holds back, which is found
		// and recorded and not sent.
		{"call a custom tool its rule lets through", 2, func() error {
			_, err := b.core.CallTool(ctx, b.agent.actor, "test__fail", json.RawMessage(`{"environment":"devel"}`))
			return err
		}},
		{"call a custom tool its rule holds back", 2, func() error {
			_, err := b.core.CallTool(ctx, b.agent.actor, "test__fail", json.RawMessage(`{"environment":"production"}`))
			return err
		}},

		// What a page or a program shows.
		{"see a namespace", 1, func() error { _, err := b.core.Namespace(ctx, b.person.actor, core.Own); return err }},
		// The racks, and which of them include it; the connection; its
		// tools and how many; those that changed and how many.
		{"see a connection", 7, func() error {
			_, err := b.core.Connection(ctx, b.person.actor, core.Own, core.ByName("test"), "", core.ToolFilter{})
			return err
		}},
		{"list the racks", 1, func() error { _, err := b.core.Racks(ctx, b.person.actor, core.Own); return err }},
		// The same in a shared namespace: no statement finds the namespace
		// or the asker's role in it. Listing a person's namespaces reads
		// only whether they may make one.
		{"see a shared namespace", 1, func() error { _, err := b.core.Namespace(ctx, owner.actor, "team"); return err }},
		{"list the racks of a shared namespace", 1, func() error { _, err := b.core.Racks(ctx, owner.actor, "team"); return err }},
		{"serve a person the default rack of a shared namespace", 0, func() error {
			_, err := b.core.Serve(ctx, owner.actor, "@team/default")
			return err
		}},
		{"list their namespaces", 1, func() error { _, err := b.core.Namespaces(ctx, owner.actor); return err }},
		// One person's calls there are found by the person, in the same
		// one statement.
		{"list one person's calls in a shared namespace", 1, func() error {
			_, err := b.core.Calls(ctx, owner.actor, "team", core.CallFilter{By: "pat"})
			return err
		}},
		// Its members, and for somebody who runs it the invitations that
		// wait. A person with no invitation waiting pays nothing to be
		// told so: how many wait comes with them.
		// Its groups, each with who is in it, and its members, who can be
		// put in one.
		{"list the groups of a shared namespace", 2, func() error { _, err := b.core.Groups(ctx, owner.actor, "team"); return err }},
		// Who is given each rack, and the groups and the members a rack
		// can be given to. Holding a member to the racks they are given
		// costs nothing: those came with them too.
		{"list who is given the racks of a shared namespace", 3, func() error { _, err := b.core.Policies(ctx, owner.actor, "team"); return err }},
		{"list the members of a shared namespace", 2, func() error { _, err := b.core.Members(ctx, owner.actor, "team"); return err }},
		// A relay is read with the connections that use it, and a project's
		// with their tools as well. The agent that works in a project is
		// served it for one statement more, which finds it, and is then
		// offered its tools in the statement that lists the rack's.
		{"list the relays", 1, func() error { _, err := b.core.Relays(ctx, b.person.actor, core.Own); return err }},
		{"see a machine's relay", 2, func() error { _, err := b.core.Relay(ctx, b.person.actor, core.Own, "laptop"); return err }},
		{"see a project's relay", 3, func() error { _, err := b.core.Relay(ctx, b.person.actor, core.Own, "site-1a2b3c4d"); return err }},
		{"serve a person a rack and a project", 2, func() error {
			_, err := b.core.ServeProject(ctx, b.person.actor, "spare", "site-1a2b3c4d")
			return err
		}},
		{"list the tools an agent is offered in a project", 1, func() error {
			_, err := b.core.OfferedTools(ctx, inProject)
			return err
		}},
		{"call a project's tool", 2, func() error {
			_, err := b.core.CallTool(ctx, inProject, "db__echo", json.RawMessage(`{"text":"hi"}`))
			return err
		}},
		// The rack, the connections with what each offers in it, and what is
		// raised there now.
		{"see a rack", 3, func() error {
			_, err := b.core.Rack(ctx, b.person.actor, core.Own, "spare", "", core.ToolFilter{})
			return err
		}},
		// With one of its connections opened, which a rack's page shows
		// under the connection's row: the same three, then the opened
		// connection's tools there and how many. The connection itself is
		// among those already read.
		{"see a rack with a connection opened", 5, func() error {
			_, err := b.core.Rack(ctx, b.person.actor, core.Own, core.DefaultRack, "test", core.ToolFilter{})
			return err
		}},
		// The tools named, to say why one cannot be raised; their raises;
		// and what is raised now, which is the answer.
		{"raise a tool", 3, func() error {
			_, err := b.core.Raise(ctx, b.person.actor, core.Own, "", []string{"test__fail"}, time.Hour)
			return err
		}},
		{"see what is raised in a rack", 1, func() error { _, err := b.core.Raises(ctx, b.person.actor, core.Own, ""); return err }},
		{"end the raises of a rack", 1, func() error { _, err := b.core.EndRaises(ctx, b.person.actor, core.Own, "", nil); return err }},
		// The rack; the connection as the rack has it; its tools there and
		// how many.
		{"see a connection in a rack", 4, func() error {
			_, err := b.core.RackConnection(ctx, b.person.actor, core.Own, core.DefaultRack, core.ByName("test"), core.ToolFilter{})
			return err
		}},
		// Find the connection, find the rack, include it, and take the new
		// definition of any tool that is now off in every rack.
		{"include a connection in a rack", 4, func() error {
			return b.core.IncludeConnection(ctx, b.person.actor, core.Own, "spare", core.ByName("test"), core.ModeOff)
		}},
		// Find the connection, and read the tool with everything its server
		// says about it.
		{"see a tool of a connection", 2, func() error {
			_, err := b.core.Tool(ctx, b.person.actor, core.Own, core.ByName("test"), "", echo.ID)
			return err
		}},
		{"list the calls", 1, func() error { _, err := b.core.Calls(ctx, b.person.actor, core.Own, core.CallFilter{}); return err }},
		// How many there are, and the page of them.
		{"list the drafts", 2, func() error { _, err := b.core.Drafts(ctx, b.person.actor, core.Own, core.DraftFilter{}); return err }},
		// The draft, and its steps with what each tool is now, however many
		// steps it has.
		{"see a draft", 2, func() error { _, err := b.core.Draft(ctx, b.person.actor, core.Own, draft); return err }},
		{"send a draft back with a note", 1, func() error { return b.core.NoteDraft(ctx, b.person.actor, core.Own, draft, "Again.") }},

		// What an agent does to a draft, each with a fixed cost however
		// many steps the draft has. Every one ends by reading the draft and
		// its steps back for the agent, which is two. Opening finds the
		// rack and counts its open drafts first. A step that names a tool
		// looks the tool up as the rack offers it; a change finds the draft,
		// counts its steps, writes, and moves the draft's version on.
		{"open a draft", 5, of("draft_open", `{"title":"Another %d"}`)},
		{"list a rack's drafts", 2, of("draft_list", `{"unused":%d}`)},
		{"read a draft", 2, of("draft_read", `{"draft":%d}`)},
		{"add a step to a draft", 8, of("draft_add_step", `{"draft":%d,`+step+`}`)},
		{"replace a step of a draft", 7, of("draft_replace_step", `{"draft":%d,"position":1,`+step+`}`)},
		{"move a step of a draft", 6, of("draft_move_step", `{"draft":%d,"position":1,"to":2}`)},
		{"remove a step of a draft", 7, of("draft_remove_step", `{"draft":%d,"position":1}`)},
		// Sessions, tokens, CLI sign-ins, and the racks a token can be for.
		{"see their own account", 4, func() error { _, err := b.core.Account(ctx, b.person.actor); return err }},
		{"list their tokens", 1, func() error { _, err := b.core.Tokens(ctx, b.person.actor); return err }},

		// Find the connection, lock the tool, set its mode, and take the new
		// definition of any tool that is now off in every rack. Each time it
		// is asked the mode is turned the other way, so there is one to set.
		{"decide one tool", 4, func() error {
			mode = map[string]string{core.ModeDirect: core.ModeOff, core.ModeOff: core.ModeDirect}[mode]
			did, err := b.core.ChangeTools(ctx, b.person.actor, core.Own, core.ByName("test"), core.ToolChanges{
				Modes: []core.ModeChange{{Seen: core.Seen{ToolID: echo.ID, Hash: echo.Hash}, Mode: mode}},
			})
			if err == nil && did.Changed != 1 {
				err = fmt.Errorf("changed %d tools", did.Changed)
			}
			return err
		}},
		// A rule is written apart from the tool's mode. Reading it finds the
		// connection, the tool, and its versions with the working copy.
		// Keeping what is typed finds the connection and writes one row.
		// Submitting finds the connection, locks the tool, reads the newest
		// version, makes the next, and takes the working copy away; each
		// time it is asked the rule differs, so there is one to make.
		{"read the rule of a tool", 3, func() error {
			_, err := b.core.Rule(ctx, b.person.actor, core.Own, core.RuleRef{Connection: core.ByName("test"), Tool: echo.ID})
			return err
		}},
		{"keep a rule being written", 2, func() error {
			_, err := b.core.EditRule(ctx, b.person.actor, core.Own, core.RuleRef{Connection: core.ByName("test"), Tool: echo.ID}, "true")
			return err
		}},
		{"submit a version of a rule", 5, func() error {
			submitted++
			_, err := b.core.SubmitRule(ctx, b.person.actor, core.Own, core.RuleRef{Connection: core.ByName("test"), Tool: echo.ID}, fmt.Sprintf("args.n == %d", submitted))
			return err
		}},
	}
	for _, c := range costs {
		// Once to settle what is written on first use, such as when a
		// credential was last seen; the second time is what it costs.
		require.NoError(t, c.do(), c.name)
		var err error
		got := b.sent(func() { err = c.do() })
		require.NoError(t, err, c.name)
		require.Len(t, got, c.want, "%s: %s", c.name, listing(got))
	}

	// Taking a connection out happens once, so it is counted the first
	// time: find the connection, find the rack, take it out, forget what was
	// set for its tools there, and take the new definition of any tool that
	// is now off in every rack.
	got := b.sent(func() {
		err = b.core.ExcludeConnection(ctx, b.person.actor, core.Own, "spare", core.ByName("test"))
	})
	require.NoError(t, err)
	require.Len(t, got, 5, "take a connection out of a rack: %s", listing(got))

	// Discarding and applying a draft happen once each.
	got = b.sent(func() { err = b.core.DiscardDraft(ctx, b.person.actor, core.Own, spare) })
	require.NoError(t, err)
	require.Len(t, got, 1, "discard a draft: %s", listing(got))

	// Applying is counted to its end: taking the draft, then for each step
	// four statements (the tool as it is now, marking the step sent, the
	// call's record, how the step went), then closing the draft. The statement that
	// waits for the end here is not the workflow's and is left out.
	apply := func(id int64) int {
		view, err := b.core.Draft(ctx, b.person.actor, core.Own, id)
		require.NoError(t, err)
		var steps []int64
		for _, s := range view.Steps {
			steps = append(steps, s.ID)
		}
		const waiting = `SELECT state /* waiting */ FROM toolrack.drafts WHERE id = $1`
		count := 0
		for _, s := range b.sent(func() {
			require.NoError(t, b.core.ApplyDraft(ctx, b.person.actor, core.Own, id, view.Draft.Version, steps))
			require.Eventually(t, func() bool {
				var state string
				require.NoError(t, b.env.Pool.QueryRow(ctx, waiting, id).Scan(&state))
				return state != core.DraftApplying
			}, 10*time.Second, 5*time.Millisecond)
		}) {
			if s.SQL != waiting {
				count++
			}
		}
		done, err := b.core.Draft(ctx, b.person.actor, core.Own, id)
		require.NoError(t, err)
		require.Equal(t, core.DraftApplied, done.Draft.State)
		return count
	}
	one := apply(b.drafted(t, b.agent.actor, "One", step))
	three := apply(b.drafted(t, b.agent.actor, "Three", step, step, step))
	require.Equal(t, 11, one, "apply a draft of one step")
	require.Equal(t, 4, (three-one)/2, "each further step of a draft")
	require.Equal(t, one+2*((three-one)/2), three)

}

// Rule: listing a server's tools costs the same however many it lists. A
// server with three tools and one with sixty are both stored in one trip.
func TestListingToolsCostsTheSameHoweverManyThereAre(t *testing.T) {
	b := newBusy(t, 0)
	ctx := t.Context()
	add := func(name string, upstream *mcptest.Server) int {
		var err error
		got := b.sent(func() {
			_, err = b.core.AddConnection(ctx, b.person.actor, core.Own, core.NewConnection{Name: name, Address: upstream.URL})
		})
		require.NoError(t, err)
		return len(got)
	}
	few := add("few", b.upstream)
	// The server with many tools is another one, filled before anything
	// connects to it: a server that changes its tools tells the connections
	// it has, and what they then list again would be counted here too.
	big := mcptest.New(t)
	for i := range 60 {
		big.SetTool(fmt.Sprintf("tool_%02d", i), "One more tool.")
	}
	many := add("many", big)
	view, err := b.core.Connection(ctx, b.person.actor, core.Own, core.ByName("many"), "", core.ToolFilter{})
	require.NoError(t, err)
	require.Greater(t, view.Connection.Tools, 60)
	require.Equal(t, few, many, "the statements to add a connection and list its tools")
	require.LessOrEqual(t, many, 10)
}

// Rule: a page costs what its workflow costs and one statement more, to
// find out whose browser is asking, however much there is to show. Asked
// for by htmx, once a page is loaded, it costs the same and is one request.
func TestAPageCostsItsWorkflowAndIsOneRequest(t *testing.T) {
	b := newBusy(t, 3)
	ctx := t.Context()
	_, err := b.env.Auth.MakeNamespace(ctx, "team", b.pat.ID, false)
	require.NoError(t, err)
	browser := b.browser(t, "a person's browser", "pat")
	step := `"tool":"test__echo","arguments":{"text":"hi"}`
	draft := b.drafted(t, b.agent.actor, "Say hi", step, step)
	_, err = b.env.Pool.Exec(ctx, `UPDATE toolrack.publishing SET people_may_publish = true`)
	require.NoError(t, err)
	require.NoError(t, b.core.Publish(ctx, b.person.actor, core.Own, core.ByName("test"), "Tools to try."))

	pages := []struct {
		path string
		want int
	}{
		{"/@pat", 2},
		{"/@pat/connections", 2},
		{"/@pat/connections/test", 8},
		{"/@pat/connections/test/tools/" + strconv.FormatInt(gatewaytest.Tool(t, b.gw, b.connection, "echo").ID, 10), 3},
		{"/@pat/calls", 2},
		{"/@pat/racks", 2},
		{"/@pat/racks/spare", 4},
		{"/@pat/racks/default?open=test", 6},
		{"/@pat/racks/default/connections/test", 5},
		{"/@pat/drafts", 3},
		{"/@pat/drafts/" + strconv.FormatInt(draft, 10), 3},
		{"/account", 5},
		{"/namespaces", 2},
		{"/@team", 2},
		{"/@team/racks", 2},
		{"/@team/calls?by=pat", 2},
		{"/@team/members", 3},
		{"/@team/groups", 3},
		{"/@team/policies", 4},
		// What people published, which anybody reads.
		{"/public", 3},
		{"/public/@pat/test", 3},
	}
	for _, p := range pages {
		for _, htmx := range []bool{false, true} {
			asker := browser
			asker.htmx = htmx
			var got answer
			var trips int
			sent := b.sent(func() {
				trips = b.tripsDuring(func() { got = b.send(ctx, t, asker, http.MethodGet, p.path, "", nil) })
			})
			require.Equal(t, http.StatusOK, got.code, p.path)
			require.Equal(t, 1, trips, p.path)
			require.Len(t, sent, p.want, "%s (htmx: %t)\n%s", p.path, htmx, listing(sent))
			require.Equal(t, !htmx, strings.HasPrefix(got.body, "<!doctype html>"), p.path)
		}
	}
}

// Rule: a page of calls is read straight from its index, from the place
// the page starts. Nothing is sorted and nothing before the page is read,
// so the last page costs what the first does.
func TestAPageOfCallsIsReadFromItsIndex(t *testing.T) {
	b := newBusy(t, 7)
	ctx := t.Context()

	first, err := b.core.Calls(ctx, b.person.actor, core.Own, core.CallFilter{Limit: 3})
	require.NoError(t, err)
	require.Len(t, first.Calls, 3)
	require.NotNil(t, first.Next)

	// The statement the second page is read with, as the engine sent it.
	var second core.CallsView
	got := b.sent(func() {
		second, err = b.core.Calls(ctx, b.person.actor, core.Own, core.CallFilter{Limit: 3, After: first.Next})
	})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Len(t, second.Calls, 3)
	require.Less(t, second.Calls[0].ID, first.Calls[2].ID, "the second page starts after the first ends")

	// With so few rows the database would rather read them all. The plan
	// is asked for as it is once there are too many for that.
	tx, err := b.env.Pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `SET LOCAL enable_seqscan = off`)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `SET LOCAL enable_bitmapscan = off`)
	require.NoError(t, err)
	rows, err := tx.Query(ctx, `EXPLAIN `+got[0].SQL, got[0].Args...)
	require.NoError(t, err)
	var plan strings.Builder
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		plan.WriteString(line + "\n")
	}
	require.NoError(t, rows.Err())

	require.Contains(t, plan.String(), "using calls_page on calls", plan.String())
	require.NotContains(t, plan.String(), "Sort", "the index is in the order asked for:\n%s", plan.String())
	// The page's start is where the index is entered, not a filter applied
	// to every row before it.
	require.Regexp(t, `Index Cond: .*namespace_id = .*ROW\(called_at, id\) < `, plan.String())
}

// Rule: over REST, each whole thing a program asks for is one request, and
// costs what the workflow costs plus the one statement that finds out who
// is asking.
func TestEachRESTWorkflowIsOneRequest(t *testing.T) {
	b := newBusy(t, 3)
	ctx := t.Context()
	cli := b.client(b.secret)

	// See the namespace: who is asking, and its connections.
	var err error
	var trips int
	got := b.sent(func() {
		trips = b.tripsDuring(func() { _, err = cli.Namespace(ctx, "") })
	})
	require.NoError(t, err)
	require.Equal(t, 1, trips)
	require.Len(t, got, 2, listing(got))

	// Each of these is something a person does in one step on a page.
	var shown api.ConnectionDetail
	steps := []struct {
		name string
		do   func() error
	}{
		{"see a connection with its tools", func() error {
			shown, err = cli.Connection(ctx, "", "test", api.ToolFilter{})
			return err
		}},
		{"decide several tools at once", func() error {
			var ch api.ToolChanges
			for _, tool := range shown.Tools {
				ch.Modes = append(ch.Modes, api.ToolDecision{Tool: tool.ID, Hash: tool.Hash, Mode: "direct"})
			}
			did, err := cli.ChangeTools(ctx, "", "test", ch)
			// All but the one that was offered already.
			if err == nil && did.Changed != len(shown.Tools)-1 {
				err = fmt.Errorf("changed %d of %d tools", did.Changed, len(shown.Tools))
			}
			return err
		}},
		{"list the calls", func() error { _, err := cli.Calls(ctx, "", api.CallFilter{}); return err }},
		{"see the account", func() error { _, err := cli.Account(ctx); return err }},
		{"list the tokens", func() error { _, err := cli.Tokens(ctx); return err }},
		{"make a token", func() error { _, err := cli.CreateToken(ctx, api.NewToken{Name: "another"}); return err }},
		{"add a connection, its tools listed", func() error {
			added, err := cli.AddConnection(ctx, "", api.NewConnection{Name: "second", Address: b.upstream.URL})
			if err == nil && added.Connection.Tools == 0 {
				err = fmt.Errorf("the answer does not count the tools")
			}
			return err
		}},
		{"remove a connection", func() error { return cli.RemoveConnection(ctx, "", "second") }},
	}
	for _, s := range steps {
		var err error
		trips := b.tripsDuring(func() { err = s.do() })
		require.NoError(t, err, s.name)
		require.Equal(t, 1, trips, s.name)
	}
}

// Rule: a published connection costs a fixed number of statements to its
// publisher, to anybody who reads it, and to whoever adds it. A call
// through one costs what any call costs: the second record, the
// publisher's, is written in the same statement as the caller's.
func TestAPublishedConnectionCostsAFixedNumberOfStatements(t *testing.T) {
	b := newBusy(t, 0)
	ctx := t.Context()
	_, err := b.env.Pool.Exec(ctx, `UPDATE toolrack.publishing SET people_may_publish = true`)
	require.NoError(t, err)
	sam := b.env.User(t, "sam", false)
	samCLI, _ := b.env.CLISignIn(t, sam.ID, "desktop")
	adder := b.program(t, "a person who adds what pat published", samCLI)
	nobody := core.Actor{}
	require.NoError(t, b.core.Publish(ctx, b.person.actor, core.Own, core.ByName("test"), "Tools to try."))

	count := func(name string, want int, do func() error) {
		t.Helper()
		var err error
		got := b.sent(func() { err = do() })
		require.NoError(t, err, name)
		require.Len(t, got, want, "%s: %s", name, listing(got))
	}
	// Each of these is asked twice, and the second time is what it costs.
	again := func(name string, want int, do func() error) {
		t.Helper()
		require.NoError(t, do(), name)
		count(name, want, do)
	}
	// Find the connection, and publish it, or say what it is for again.
	again("publish a connection", 2, func() error {
		return b.core.Publish(ctx, b.person.actor, core.Own, core.ByName("test"), "Tools to try.")
	})
	// Whether publishing is on and how many match; the page of them.
	again("list the published connections", 2, func() error {
		_, err := b.core.PublishedConnections(ctx, nobody, core.PublishedFilter{})
		return err
	})
	// The connection; its tools and how many.
	again("see a published connection", 2, func() error {
		_, err := b.core.PublishedConnection(ctx, nobody, "pat", "test", core.ToolFilter{})
		return err
	})

	// Adding happens once: find the published connection; then, as for any
	// connection, hold the namespace, count what it has, hold the published
	// one so that it is not stopped meanwhile, add, and read it back.
	count("add a published connection", 6, func() error {
		_, err := b.core.AddPublished(ctx, adder.actor, core.Own, "pat", "test", "")
		return err
	})
	require.NoError(t, b.core.IncludeConnection(ctx, adder.actor, core.Own, "", core.ByName("test"), core.ModeDirect))
	served, err := b.core.Serve(ctx, adder.actor, "")
	require.NoError(t, err)
	again("call a tool of a published connection", 2, func() error {
		_, err := b.core.CallTool(ctx, served, "test__echo", json.RawMessage(`{"text":"hi"}`))
		return err
	})
	// Stopping happens once: find the connection, unmark it, remove what
	// was added from it, and take the new definition of any changed tool
	// nobody is shown any more.
	count("stop publishing a connection", 4, func() error {
		_, err := b.core.Unpublish(ctx, b.person.actor, core.Own, core.ByName("test"))
		return err
	})
}
