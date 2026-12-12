package rules_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/core"
)

// setMode gives a tool of the connection "test" its own mode in a rack, as
// its person.
func (r *racked) setMode(t *testing.T, rack, tool, mode, rule string) {
	t.Helper()
	view, err := r.core.RackConnection(t.Context(), r.person.actor, core.Own, rack, core.ByName("test"), core.ToolFilter{})
	require.NoError(t, err)
	for _, have := range view.Tools {
		if have.Name == tool {
			_, err := r.core.ChangeTools(t.Context(), r.person.actor, core.Own, core.ByName("test"), core.ToolChanges{
				Rack: rack, Modes: []core.ModeChange{{Seen: core.Seen{ToolID: have.ID, Hash: have.Hash}, Mode: mode, Rule: rule}},
			})
			require.NoError(t, err)
			return
		}
	}
	t.Fatalf("the connection has no tool %s", tool)
}

// ran calls a tool as an agent and reports whether the call was run, and
// not answered with the need for a draft.
func (r *racked) ran(t *testing.T, a core.Actor, tool, args string) bool {
	t.Helper()
	res, err := r.core.CallTool(t.Context(), a, tool, json.RawMessage(args))
	require.NoError(t, err)
	for _, part := range res.Content {
		data, err := json.Marshal(part)
		require.NoError(t, err)
		if res.IsError && strings.Contains(string(data), "needs a draft") {
			return false
		}
	}
	return true
}

// lastCall is the newest call on record in the person's namespace.
func (r *racked) lastCall(t *testing.T) core.CallRecord {
	t.Helper()
	page, err := r.core.Calls(t.Context(), r.person.actor, core.Own, core.CallFilter{Limit: 1})
	require.NoError(t, err)
	require.NotEmpty(t, page.Calls)
	return page.Calls[0]
}

// Rule: a raise makes calls to a named draft or custom tool run at once in
// one rack until a time, and is recorded on each call it let through. It
// turns nothing on, changes no other rack, ends when its time passes with
// nothing having to run, when it is ended, and when the tool's mode is set.
// It lasts from a minute to eight hours.
func TestARaiseMakesADraftToolRunForAWhile(t *testing.T) {
	r := newRacked(t)
	ctx := t.Context()
	// In review: echo is draft, fail is direct, hang is off. In the default
	// rack: echo is direct, and fail is custom with a rule.
	r.setMode(t, "review", "echo", core.ModeDraft, "")
	r.setMode(t, "", "fail", core.ModeCustom, `args.environment == "devel"`)
	serve := func(rack string) core.Actor {
		_, a := r.token(t, "for "+rack, rack)
		served, err := r.core.Serve(ctx, a, "")
		require.NoError(t, err)
		return served
	}
	inDefault, inReview := serve(""), serve("review")
	listed := r.offered(t, inReview)

	require.False(t, r.ran(t, inReview, "test__echo", `{"text":"hi"}`), "a draft tool's call is not run")

	// The person raises it for ten minutes.
	live, err := r.core.Raise(ctx, r.person.actor, core.Own, "review", []string{"test__echo"}, 10*time.Minute)
	require.NoError(t, err)
	require.Len(t, live, 1)
	require.Equal(t, "test__echo", live[0].FullName)
	require.Equal(t, "pat", live[0].GrantedBy)
	require.True(t, live[0].Until.Equal(r.env.Clock.Now().Add(10*time.Minute)))

	require.True(t, r.ran(t, inReview, "test__echo", `{"text":"hi"}`))
	call := r.lastCall(t)
	require.Equal(t, core.OutcomeOK, call.Outcome)
	require.True(t, call.Raised, "the record says a raise is why it ran")
	require.Equal(t, listed, r.offered(t, inReview), "a raise changes no list")

	// It is of that rack. The same tool in another is as it was, and a
	// direct call there is not a raised one.
	require.True(t, r.ran(t, inDefault, "test__echo", `{"text":"hi"}`))
	require.False(t, r.lastCall(t).Raised)
	elsewhere, err := r.core.Raises(ctx, r.person.actor, core.Own, "")
	require.NoError(t, err)
	require.Empty(t, elsewhere)

	// A raise turns nothing on and is of a tool that needs one. When one
	// name of several cannot be raised, none is.
	_, err = r.core.Raise(ctx, r.person.actor, core.Own, "review", []string{"test__echo", "test__hang"}, time.Hour)
	require.ErrorContains(t, err, "test__hang is not offered in this rack")
	_, err = r.core.Raise(ctx, r.person.actor, core.Own, "review", []string{"test__fail"}, time.Hour)
	require.ErrorContains(t, err, "runs at once in this rack already")
	_, err = r.core.Raise(ctx, r.person.actor, core.Own, "review", []string{"other__tool"}, time.Hour)
	require.ErrorContains(t, err, "is not offered in this rack")
	_, err = r.core.Raise(ctx, r.person.actor, core.Own, "absent", []string{"test__echo"}, time.Hour)
	require.ErrorIs(t, err, core.ErrNotFound)
	live, err = r.core.Raises(ctx, r.person.actor, core.Own, "review")
	require.NoError(t, err)
	require.Len(t, live, 1)
	require.True(t, live[0].Until.Equal(r.env.Clock.Now().Add(10*time.Minute)), "the raise that stood is as it was")
	_, err = r.core.CallTool(ctx, inReview, "test__hang", json.RawMessage(`{}`))
	require.Error(t, err, "a tool that is off is still no tool")

	// From a minute to eight hours.
	for _, d := range []time.Duration{30 * time.Second, 8*time.Hour + time.Second, -time.Minute} {
		_, err = r.core.Raise(ctx, r.person.actor, core.Own, "review", []string{"test__echo"}, d)
		require.ErrorContains(t, err, "from one minute to 8 hours", d.String())
	}

	// Its time passes, and nothing has to run for it to end.
	r.env.Clock.Advance(10 * time.Minute)
	require.False(t, r.ran(t, inReview, "test__echo", `{"text":"hi"}`))
	require.Equal(t, core.OutcomeDrafted, r.lastCall(t).Outcome)
	live, err = r.core.Raises(ctx, r.person.actor, core.Own, "review")
	require.NoError(t, err)
	require.Empty(t, live)

	// Granted with no time it lasts half an hour, and granting again
	// replaces the time.
	live, err = r.core.Raise(ctx, r.person.actor, core.Own, "review", []string{"test__echo"}, 0)
	require.NoError(t, err)
	require.True(t, live[0].Until.Equal(r.env.Clock.Now().Add(30*time.Minute)))
	live, err = r.core.Raise(ctx, r.person.actor, core.Own, "review", []string{"test__echo", "test__echo"}, 8*time.Hour)
	require.NoError(t, err)
	require.Len(t, live, 1)
	require.True(t, live[0].Until.Equal(r.env.Clock.Now().Add(8*time.Hour)))

	// Ending it, by name or all at once.
	n, err := r.core.EndRaises(ctx, r.person.actor, core.Own, "review", []string{"test__echo"})
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.False(t, r.ran(t, inReview, "test__echo", `{"text":"hi"}`))
	n, err = r.core.EndRaises(ctx, r.person.actor, core.Own, "review", nil)
	require.NoError(t, err)
	require.Zero(t, n)

	// Setting the tool's mode ends its raise: its person has decided again.
	_, err = r.core.Raise(ctx, r.person.actor, core.Own, "review", []string{"test__echo"}, time.Hour)
	require.NoError(t, err)
	r.setMode(t, "review", "echo", core.ModeDirect, "")
	r.setMode(t, "review", "echo", core.ModeDraft, "")
	require.False(t, r.ran(t, inReview, "test__echo", `{"text":"hi"}`))

	// A custom tool that is raised runs whatever its rule says, and a call
	// its rule lets through anyway is not a raised one.
	require.False(t, r.ran(t, inDefault, "test__fail", `{"environment":"production"}`))
	_, err = r.core.Raise(ctx, r.person.actor, core.Own, "", []string{"test__fail"}, time.Hour)
	require.NoError(t, err)
	require.True(t, r.ran(t, inDefault, "test__fail", `{"environment":"production"}`))
	require.True(t, r.lastCall(t).Raised)
	require.True(t, r.ran(t, inDefault, "test__fail", `{"environment":"devel"}`))
	require.False(t, r.lastCall(t).Raised)

	// A person reading the rack is shown what is raised there.
	view, err := r.core.Rack(ctx, r.person.actor, core.Own, core.DefaultRack, "", core.ToolFilter{})
	require.NoError(t, err)
	require.Len(t, view.Raises, 1)
	tools, err := r.core.RackConnection(ctx, r.person.actor, core.Own, "", core.ByName("test"), core.ToolFilter{})
	require.NoError(t, err)
	for _, tool := range tools.Tools {
		require.Equal(t, tool.Name == "fail", tool.RaisedUntil != nil, tool.Name)
	}
}

// Rule: granting and ending a raise are managing acts. A person does them,
// and so does an access token made to manage. Nothing that comes through
// the agent endpoint does, and neither does a token made for an agent, so
// an agent never raises its own tools.
func TestAnAgentCannotRaiseItsOwnTools(t *testing.T) {
	r := newRacked(t)
	ctx := t.Context()
	r.setMode(t, "review", "echo", core.ModeDraft, "")
	secret, plain := r.token(t, "agent", "review")
	served, err := r.core.Serve(ctx, plain, "")
	require.NoError(t, err)
	personServed, err := r.core.Serve(ctx, r.person.actor, "review")
	require.NoError(t, err)

	for name, a := range map[string]core.Actor{
		"an agent's token": plain, "an agent's token, served its rack": served, "the person's sign-in, through a rack": personServed,
	} {
		_, err := r.core.Raise(ctx, a, core.Own, "review", []string{"test__echo"}, time.Hour)
		require.ErrorIs(t, err, core.ErrRefused, name)
		_, err = r.core.EndRaises(ctx, a, core.Own, "review", nil)
		require.ErrorIs(t, err, core.ErrRefused, name)
	}
	agent := r.client(secret)
	_, err = agent.Raise(ctx, "", "review", api.NewRaise{Tools: []string{"test__echo"}})
	require.Error(t, err)
	_, err = agent.EndRaises(ctx, "", "review", nil)
	require.Error(t, err)
	require.False(t, r.ran(t, served, "test__echo", `{"text":"hi"}`), "nothing was raised")

	// A token made to manage raises over REST, as it may apply a draft.
	managing, _, err := r.core.CreateToken(ctx, r.person.actor, core.NewToken{Name: "script", Manage: true})
	require.NoError(t, err)
	script := r.client(managing)
	_, err = script.Raise(ctx, "", "review", api.NewRaise{Tools: []string{"test__echo"}, For: 9 * 3600})
	require.ErrorContains(t, err, "from one minute to 8 hours")
	live, err := script.Raise(ctx, "", "review", api.NewRaise{Tools: []string{"test__echo"}, For: 120})
	require.NoError(t, err)
	require.Len(t, live.Raises, 1)
	require.Equal(t, "test__echo", live.Raises[0].Tool)
	require.True(t, r.ran(t, served, "test__echo", `{"text":"hi"}`))

	// The agent may read what is raised, and still not end it.
	seen, err := agent.Raises(ctx, "", "review")
	require.NoError(t, err)
	require.Len(t, seen.Raises, 1)
	detail, err := script.Rack(ctx, "", "review")
	require.NoError(t, err)
	require.Len(t, detail.Raises, 1)
	ended, err := script.EndRaises(ctx, "", "review", []string{"test__echo"})
	require.NoError(t, err)
	require.Equal(t, 1, ended)
	require.False(t, r.ran(t, served, "test__echo", `{"text":"hi"}`))

	// Several are ended in one request, and only the ones named. With none
	// named, every raise of the rack is.
	r.setMode(t, "review", "fail", core.ModeDraft, "")
	r.setMode(t, "review", "hang", core.ModeDraft, "")
	_, err = script.Raise(ctx, "", "review", api.NewRaise{Tools: []string{"test__echo", "test__fail", "test__hang"}})
	require.NoError(t, err)
	ended, err = script.EndRaises(ctx, "", "review", []string{"test__echo", "test__fail"})
	require.NoError(t, err)
	require.Equal(t, 2, ended)
	seen, err = agent.Raises(ctx, "", "review")
	require.NoError(t, err)
	require.Len(t, seen.Raises, 1)
	require.Equal(t, "test__hang", seen.Raises[0].Tool)
	ended, err = script.EndRaises(ctx, "", "review", nil)
	require.NoError(t, err)
	require.Equal(t, 1, ended)
}
