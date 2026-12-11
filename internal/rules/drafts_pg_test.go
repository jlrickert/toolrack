package rules_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// builtin calls one of toolrack's own tools as an agent and returns what it
// answered, as text, and whether the answer was a tool error.
func (w *world) builtin(t *testing.T, a core.Actor, tool, args string) (string, bool) {
	t.Helper()
	res, err := w.core.CallTool(t.Context(), a, gateway.ReservedName+"__"+tool, json.RawMessage(args))
	require.NoError(t, err, tool)
	return gatewaytest.Text(t, res), res.IsError
}

// drafted has an agent open a draft and add a step for each call, and
// returns the draft's id.
func (w *world) drafted(t *testing.T, a core.Actor, title string, calls ...string) int64 {
	t.Helper()
	text, failed := w.builtin(t, a, "draft_open", fmt.Sprintf(`{"title":%q}`, title))
	require.False(t, failed, text)
	var made struct {
		Draft int64 `json:"draft"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &made))
	for _, call := range calls {
		text, failed = w.builtin(t, a, "draft_add_step", fmt.Sprintf(`{"draft":%d,%s}`, made.Draft, call))
		require.False(t, failed, text)
	}
	return made.Draft
}

// applied waits for a draft that is being applied to end, and returns it.
func (w *world) applied(t *testing.T, a core.Actor, id int64) core.DraftView {
	t.Helper()
	var view core.DraftView
	require.Eventually(t, func() bool {
		var err error
		view, err = w.core.Draft(t.Context(), a, core.Own, id)
		require.NoError(t, err)
		return view.Draft.State != core.DraftApplying
	}, 10*time.Second, 5*time.Millisecond)
	return view
}

// Rule: an agent writes drafts with toolrack's own tools, which come with
// a rack that offers a tool and not with one that offers none. They act on
// the drafts of the rack the agent is served and on no other: another
// rack's draft does not exist for it, and a step names only a tool the rack
// offers.
func TestAnAgentWritesDraftsOnlyInTheRackItIsServed(t *testing.T) {
	r := newRacked(t)
	ctx := t.Context()
	_, err := r.core.AddRack(ctx, r.person.actor, core.Own, "bare")
	require.NoError(t, err)
	serve := func(rack string) core.Actor {
		_, a := r.token(t, "for "+rack, rack)
		served, err := r.core.Serve(ctx, a, "")
		require.NoError(t, err)
		return served
	}
	inDefault, inReview, inBare := serve(""), serve("review"), serve("bare")

	names := func(a core.Actor) (own int) {
		tools, err := r.core.OfferedTools(ctx, a)
		require.NoError(t, err)
		for _, tool := range tools {
			if gateway.IsBuiltin(tool.FullName) {
				own++
			}
		}
		return own
	}
	require.Equal(t, len(gateway.Builtins()), names(inDefault))
	require.Equal(t, len(gateway.Builtins()), names(inReview))
	require.Zero(t, names(inBare))

	id := r.drafted(t, inDefault, "Say hi", `"tool":"test__echo","arguments":{"text":"hi"}`)

	// The other rack's agent is not shown it and cannot read, change or
	// discard it. It is told the same as for a draft that never was.
	list, failed := r.builtin(t, inReview, "draft_list", `{}`)
	require.False(t, failed)
	require.JSONEq(t, `{"drafts":[]}`, list)
	never, _ := r.builtin(t, inReview, "draft_read", `{"draft":999999}`)
	for tool, args := range map[string]string{
		"draft_read":         `{"draft":%d}`,
		"draft_add_step":     `{"draft":%d,"tool":"test__fail"}`,
		"draft_replace_step": `{"draft":%d,"position":1,"tool":"test__fail"}`,
		"draft_remove_step":  `{"draft":%d,"position":1}`,
		"draft_move_step":    `{"draft":%d,"position":1,"to":1}`,
		"draft_discard":      `{"draft":%d}`,
	} {
		text, failed := r.builtin(t, inReview, tool, fmt.Sprintf(args, id))
		require.True(t, failed, tool)
		require.Equal(t, never, text, tool)
	}

	// A step names a tool the agent's own rack offers. fail is the other
	// rack's, and hang is in neither.
	for _, tool := range []string{"test__fail", "test__hang", "absent__tool", gateway.ReservedName + "__draft_open"} {
		text, failed := r.builtin(t, inDefault, "draft_add_step", fmt.Sprintf(`{"draft":%d,"tool":%q}`, id, tool))
		require.True(t, failed, tool)
		require.NotContains(t, text, `"steps"`, tool)
	}
	view, err := r.core.Draft(ctx, r.person.actor, core.Own, id)
	require.NoError(t, err)
	require.Len(t, view.Steps, 1)
	require.Equal(t, "default", view.Draft.Rack)
}

// Rule: applying a draft, sending it back and discarding it for its owner
// are a person's to do. Nothing asked through the agent endpoint does any
// of them, whoever's credential asks, and neither does a token that was not
// let manage. An agent discards its own draft with toolrack's tool, and
// that is all it decides.
func TestNothingAskedThroughTheAgentEndpointAppliesADraft(t *testing.T) {
	r := newRacked(t)
	ctx := t.Context()
	secret, token := r.token(t, "agent", "")
	agent, err := r.core.Serve(ctx, token, "")
	require.NoError(t, err)
	personAsAgent, err := r.core.Serve(ctx, r.person.actor, "")
	require.NoError(t, err)
	manageSecret, _, err := r.core.CreateToken(ctx, r.person.actor, core.NewToken{Name: "manager", Manage: true})
	require.NoError(t, err)
	manager, err := r.core.Authenticate(ctx, manageSecret)
	require.NoError(t, err)
	managerAsAgent, err := r.core.Serve(ctx, manager, "")
	require.NoError(t, err)

	id := r.drafted(t, agent, "Say hi", `"tool":"test__echo","arguments":{"text":"hi"}`)
	upstreamCalls := func() int {
		calls, err := r.core.Calls(ctx, r.person.actor, core.Own, core.CallFilter{})
		require.NoError(t, err)
		return len(calls.Calls)
	}
	before := upstreamCalls()

	for name, a := range map[string]core.Actor{
		"the agent's token, served a rack":      agent,
		"the agent's token":                     token,
		"the person's CLI, served a rack":       personAsAgent,
		"a token let manage, but served a rack": managerAsAgent,
		"nobody":                                {},
	} {
		require.Error(t, r.core.ApplyDraft(ctx, a, core.Own, id, 1, nil), name)
		require.Error(t, r.core.NoteDraft(ctx, a, core.Own, id, "run it"), name)
		require.Error(t, r.core.DiscardDraft(ctx, a, core.Own, id), name)
	}
	// The REST API answers as the workflow does.
	require.Error(t, r.client(secret).ApplyDraft(ctx, "", id, 1, nil))
	view, err := r.core.Draft(ctx, r.person.actor, core.Own, id)
	require.NoError(t, err)
	require.Equal(t, core.DraftOpen, view.Draft.State)
	require.Empty(t, view.Draft.Note)
	require.Equal(t, before, upstreamCalls())
	// None of toolrack's own tools applies either.
	for _, b := range gateway.Builtins() {
		require.NotContains(t, b.Name, "apply")
		require.NotContains(t, b.Name, "note")
	}

	// A person does, and so does a token its maker let manage.
	require.NoError(t, r.core.NoteDraft(ctx, manager, core.Own, id, "Say hello instead."))
	read, failed := r.builtin(t, agent, "draft_read", fmt.Sprintf(`{"draft":%d}`, id))
	require.False(t, failed)
	require.Contains(t, read, "Say hello instead.")
	_, failed = r.builtin(t, agent, "draft_replace_step", fmt.Sprintf(`{"draft":%d,"position":1,"tool":"test__echo","arguments":{"text":"hello"}}`, id))
	require.False(t, failed)

	view, err = r.core.Draft(ctx, r.person.actor, core.Own, id)
	require.NoError(t, err)
	// The draft the person read is the one that is applied: the version
	// from before the agent's change is refused.
	require.Error(t, r.core.ApplyDraft(ctx, r.person.actor, core.Own, id, view.Draft.Version-1, nil))
	require.Equal(t, before, upstreamCalls())
	require.NoError(t, r.core.ApplyDraft(ctx, r.person.actor, core.Own, id, view.Draft.Version, []int64{view.Steps[0].ID}))
	done := r.applied(t, r.person.actor, id)
	require.Equal(t, core.DraftApplied, done.Draft.State)
	require.Equal(t, core.StepOK, done.Steps[0].State)
	require.Equal(t, before+1, upstreamCalls())

	// The agent reads how it went, and can change nothing more.
	read, failed = r.builtin(t, agent, "draft_read", fmt.Sprintf(`{"draft":%d}`, id))
	require.False(t, failed)
	require.Contains(t, read, `"state":"applied"`)
	require.Contains(t, read, "hello")
	_, failed = r.builtin(t, agent, "draft_add_step", fmt.Sprintf(`{"draft":%d,"tool":"test__echo"}`, id))
	require.True(t, failed)
}

// Rule: a tool that is draft in a rack is offered to its agents and never
// run by their call. The call is refused in words that name the tool to
// use, it is recorded, and the server is not asked.
func TestADraftToolRunsOnlyWhenAPersonAppliesIt(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	pat := w.env.User(t, "pat", false)
	secret, _ := w.env.CLISignIn(t, pat.ID, "laptop")
	person := w.program(t, "a person's CLI sign-in", secret)
	upstream := mcptest.New(t)
	c := gatewaytest.Connect(t, w.gw, pat.NamespaceID, "test", upstream)
	gatewaytest.SetMode(t, w.gw, c, gateway.ModeDraft, "echo")
	token, _, err := w.core.CreateToken(ctx, person.actor, core.NewToken{Name: "agent"})
	require.NoError(t, err)
	agent := w.throughRack(t, w.program(t, "an agent", token))

	tools, err := w.core.OfferedTools(ctx, agent.actor)
	require.NoError(t, err)
	require.Equal(t, "test__echo", tools[0].FullName)
	res, err := w.core.CallTool(ctx, agent.actor, "test__echo", json.RawMessage(`{"text":"hi"}`))
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Contains(t, gatewaytest.Text(t, res), gateway.ReservedName+"__draft_add_step")
	require.Empty(t, upstream.Calls())
	calls, err := w.core.Calls(ctx, person.actor, core.Own, core.CallFilter{})
	require.NoError(t, err)
	require.Len(t, calls.Calls, 1)
	require.Equal(t, core.OutcomeDrafted, calls.Calls[0].Outcome)

	id := w.drafted(t, agent.actor, "Say hi", `"tool":"test__echo","arguments":{"text":"hi"}`)
	require.Empty(t, upstream.Calls())
	view, err := w.core.Draft(ctx, person.actor, core.Own, id)
	require.NoError(t, err)
	require.NoError(t, w.core.ApplyDraft(ctx, person.actor, core.Own, id, view.Draft.Version, []int64{view.Steps[0].ID}))
	require.Equal(t, core.DraftApplied, w.applied(t, person.actor, id).Draft.State)
	require.Len(t, upstream.Calls(), 1)
	calls, err = w.core.Calls(ctx, person.actor, core.Own, core.CallFilter{})
	require.NoError(t, err)
	require.Equal(t, id, calls.Calls[0].DraftID)
}

// Rule: a step is the person's to run only while its connector is theirs
// to use. A connector switched off after the step was written is found
// when the draft is applied, and the step does not run.
func TestAStepOfAConnectorSwitchedOffDoesNotRun(t *testing.T) {
	service := mcptest.NewConnector(t)
	var use atomic.Bool
	use.Store(true)
	w := newWorldWith(t, gateway.Options{
		Connectors: gatewaytest.Connectors(service),
		Access: func(context.Context, int64, string) (gateway.Access, error) {
			return gateway.Access{Use: use.Load()}, nil
		},
	})
	ctx := t.Context()
	pat := w.env.User(t, "pat", false)
	secret, _ := w.env.CLISignIn(t, pat.ID, "laptop")
	person := w.program(t, "a person's CLI sign-in", secret)
	c := gatewaytest.Host(t, w.gw, pat, service)
	gatewaytest.SetMode(t, w.gw, c, gateway.ModeDraft, "echo")
	token, _, err := w.core.CreateToken(ctx, person.actor, core.NewToken{Name: "agent"})
	require.NoError(t, err)
	agent := w.throughRack(t, w.program(t, "an agent", token))
	id := w.drafted(t, agent.actor, "Say hi", `"tool":"hosted__echo","arguments":{"text":"hi"}`)

	use.Store(false)
	view, err := w.core.Draft(ctx, person.actor, core.Own, id)
	require.NoError(t, err)
	require.NoError(t, w.core.ApplyDraft(ctx, person.actor, core.Own, id, view.Draft.Version, []int64{view.Steps[0].ID}))
	done := w.applied(t, person.actor, id)
	require.Equal(t, core.StepFailed, done.Steps[0].State)
	require.Contains(t, done.Steps[0].Detail, "did not run")
	calls, err := w.core.Calls(ctx, person.actor, core.Own, core.CallFilter{})
	require.NoError(t, err)
	require.Empty(t, calls.Calls)
}

// Rule: a custom tool's rule is its owner's. Nothing asked through the
// agent endpoint sets a mode or a rule, and neither does a token that was
// not let manage, so an agent cannot write itself a rule that lets its
// calls through. What the agent is told when a call is held back says
// nothing of the rule, and the tool it is shown is the server's definition
// and nothing more.
func TestAnAgentCannotSetARule(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	pat := w.env.User(t, "pat", false)
	secret, _ := w.env.CLISignIn(t, pat.ID, "laptop")
	person := w.program(t, "a person's CLI sign-in", secret)
	upstream := mcptest.New(t)
	c := gatewaytest.Connect(t, w.gw, pat.NamespaceID, "test", upstream)
	echo := gatewaytest.Tool(t, w.gw, c, "echo")
	set := func(a core.Actor, rule string) error {
		_, err := w.core.ChangeTools(ctx, a, core.Own, core.ByName("test"), core.ToolChanges{
			Modes: []core.ModeChange{{Seen: core.Seen{ToolID: echo.ID, Hash: echo.Hash}, Mode: core.ModeCustom, Rule: rule}},
		})
		return err
	}
	require.NoError(t, set(person.actor, `args.environment == "devel"`))
	token, _, err := w.core.CreateToken(ctx, person.actor, core.NewToken{Name: "agent"})
	require.NoError(t, err)
	plain := w.program(t, "an agent's token", token)
	agent := w.throughRack(t, plain)
	personAsAgent := w.throughRack(t, person)

	for name, a := range map[string]core.Actor{
		"the agent's token, served a rack": agent.actor,
		"the agent's token":                plain.actor,
		"the person's CLI, served a rack":  personAsAgent.actor,
	} {
		require.Error(t, set(a, `true`), name)
	}
	_, err = w.client(token).ChangeTools(ctx, "", "test", api.ToolChanges{
		Modes: []api.ToolDecision{{Tool: echo.ID, Hash: echo.Hash, Mode: "custom", Rule: "true"}},
	})
	require.Error(t, err)
	require.Equal(t, `args.environment == "devel"`, gatewaytest.Tool(t, w.gw, c, "echo").Rule)

	res, err := w.core.CallTool(ctx, agent.actor, "test__echo", json.RawMessage(`{"environment":"production"}`))
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.NotContains(t, gatewaytest.Text(t, res), "environment")
	require.Empty(t, upstream.Calls())
	res, err = w.core.CallTool(ctx, agent.actor, "test__echo", json.RawMessage(`{"environment":"devel"}`))
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.Len(t, upstream.Calls(), 1)

	// The person's program sets a rule over REST and reads it back, and a
	// rule that cannot be used is refused in words.
	cli := w.client(secret)
	_, err = cli.ChangeTools(ctx, "", "test", api.ToolChanges{
		Modes: []api.ToolDecision{{Tool: echo.ID, Hash: echo.Hash, Mode: "custom", Rule: `args.text`}},
	})
	require.ErrorContains(t, err, "true or false")
	done, err := cli.ChangeTools(ctx, "", "test", api.ToolChanges{
		Modes: []api.ToolDecision{{Tool: echo.ID, Hash: echo.Hash, Mode: "custom", Rule: `args.text == "ok"`}},
	})
	require.NoError(t, err)
	require.Equal(t, 1, done.Changed)
	detail, err := cli.RackConnection(ctx, "", "", "test", api.ToolFilter{State: "custom"})
	require.NoError(t, err)
	require.Len(t, detail.Tools, 1)
	require.Equal(t, `args.text == "ok"`, detail.Tools[0].Rule)
	require.Equal(t, "custom", detail.Tools[0].Mode)
	require.True(t, detail.Tools[0].Offered)
	require.Equal(t, 1, detail.Connection.Custom)
}
