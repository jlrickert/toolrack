package gateway_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
)

// custom gives a tool of the drafting person's connection a rule in the
// default rack, and returns what setting it said.
func (d *drafting) custom(name, rule string) error {
	d.t.Helper()
	tool := gatewaytest.Tool(d.t, d.svc, d.c, name)
	_, _, err := d.svc.SetModes(d.t.Context(), d.pat.NamespaceID, d.c.ID, 0, 0, []gateway.ModeChange{{
		Seen: gateway.Seen{ToolID: tool.ID, Hash: tool.Hash}, Mode: gateway.ModeCustom, Rule: rule,
	}})
	return err
}

// Rule: a call to a custom tool runs at once when the tool's rule is true
// of the call's arguments, and is not run for anything else: the rule is
// false, the argument is missing or of another kind, or there are no
// arguments. A call that is not run is told what a call to a draft tool is
// told, and can be put in a draft.
func TestACustomToolRunsACallOnlyWhenItsRuleIsTrue(t *testing.T) {
	d := newDrafting(t)
	ctx := t.Context()
	require.NoError(t, d.custom("echo", `args.environment == "devel"`))

	offered, err := d.svc.OfferedTools(ctx, d.pat.NamespaceID, 0, d.pat.ID)
	require.NoError(t, err)
	require.Contains(t, names(offered), "test__echo", "an agent sees a custom tool")

	call := func(args string) (string, bool) {
		t.Helper()
		var raw json.RawMessage
		if args != "" {
			raw = json.RawMessage(args)
		}
		res, err := d.svc.Call(ctx, d.pat.NamespaceID, 0, d.by, "test__echo", raw)
		require.NoError(t, err, args)
		return gatewaytest.Text(t, res), res.IsError
	}
	text, failed := call(`{"environment":"devel","text":"hi"}`)
	require.False(t, failed, text)
	require.Len(t, d.upstream.Calls(), 1)

	var draftOnly string
	for _, args := range []string{
		`{"environment":"production","text":"hi"}`,
		`{"text":"hi"}`,
		`{"environment":["devel"]}`,
		`{"environment":null}`,
		`{"Environment":"devel"}`,
		`{"environment":"devel "}`,
		`{}`,
		``,
	} {
		text, failed := call(args)
		require.True(t, failed, args)
		require.Contains(t, text, "toolrack__draft_add_step", args)
		// Nothing of the rule is told, and every refusal reads the same.
		require.NotContains(t, text, "environment", args)
		require.NotContains(t, text, "devel", args)
		if draftOnly == "" {
			draftOnly = text
		}
		require.Equal(t, draftOnly, text, args)
	}
	require.Len(t, d.upstream.Calls(), 1, "none of those reached the server")

	// It reads as a call to a draft tool does.
	gatewaytest.SetMode(t, d.svc, d.c, gateway.ModeDraft, "fail")
	res, err := d.svc.Call(ctx, d.pat.NamespaceID, 0, d.by, "test__fail", nil)
	require.NoError(t, err)
	require.Equal(t, draftOnly, gatewaytest.Text(t, res))

	calls, _, err := d.svc.Calls(ctx, d.pat.NamespaceID, gateway.CallFilter{Outcome: gateway.OutcomeDrafted})
	require.NoError(t, err)
	require.Len(t, calls, 9)

	// The call the rule held back runs as a step of a draft a person
	// applies: a step is not judged by the rule again.
	id := d.did("draft_open", map[string]any{"title": "Production"}).Draft
	d.did("draft_add_step", map[string]any{"draft": id, "tool": "test__echo", "arguments": map[string]any{"environment": "production"}})
	read, steps, err := d.svc.Draft(ctx, d.pat.NamespaceID, id)
	require.NoError(t, err)
	require.Empty(t, steps[0].Problem)
	require.NoError(t, d.svc.ApplyDraft(ctx, d.pat.NamespaceID, id, d.by, read.Version, ids(steps)))
	_, steps = d.applied(id)
	require.Equal(t, []string{gateway.StepOK}, states(steps))
	require.Len(t, d.upstream.Calls(), 2)

	in, err := d.svc.ConnectionInRack(ctx, d.pat.NamespaceID, 0, d.c.ID)
	require.NoError(t, err)
	require.Equal(t, 1, in.Custom)
	custom, total, err := d.svc.Tools(ctx, d.pat.NamespaceID, d.c.ID, 0, gateway.ToolFilter{State: gateway.StateCustom})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, `args.environment == "devel"`, custom[0].Rule)
	require.Equal(t, gateway.ModeCustom, custom[0].Mode)
	require.True(t, custom[0].Offered())
}

// Rule: a rule is checked when it is saved. One that is empty, is not true
// or false, cannot be read, or is too long is refused in words, and the
// tool keeps the mode it had. A rule belongs to a custom tool: another
// mode stores none, and a connection cannot start at custom.
func TestARuleIsCheckedWhenItIsSaved(t *testing.T) {
	d := newDrafting(t)
	ctx := t.Context()
	gatewaytest.SetMode(t, d.svc, d.c, gateway.ModeDirect, "echo")

	for name, rule := range map[string]string{
		"empty":             "   ",
		"not true or false": `args.environment`,
		"unreadable":        `args.environment ==`,
		"an unknown name":   `secrets.token == "x"`,
		"too long":          `args.a == "` + strings.Repeat("x", gateway.MaxRule) + `"`,
	} {
		err := d.custom("echo", rule)
		var said gateway.UserError
		require.ErrorAs(t, err, &said, name)
		require.NotEmpty(t, string(said), name)
	}
	echo := gatewaytest.Tool(t, d.svc, d.c, "echo")
	require.Equal(t, gateway.ModeDirect, echo.Mode, "a refused rule changes nothing")
	require.Empty(t, echo.Rule)

	require.NoError(t, d.custom("echo", `  args.environment == "devel"  `))
	echo = gatewaytest.Tool(t, d.svc, d.c, "echo")
	require.Equal(t, gateway.ModeCustom, echo.Mode)
	require.Equal(t, `args.environment == "devel"`, echo.Rule)

	// The same mode with another rule is a change.
	require.NoError(t, d.custom("echo", `args.environment == "test"`))
	require.Equal(t, `args.environment == "test"`, gatewaytest.Tool(t, d.svc, d.c, "echo").Rule)
	res, err := d.svc.Call(ctx, d.pat.NamespaceID, 0, d.by, "test__echo", json.RawMessage(`{"environment":"devel"}`))
	require.NoError(t, err)
	require.True(t, res.IsError, "the old rule no longer lets a call through")

	// Another mode forgets the rule, whatever is sent with it.
	changed, _, err := d.svc.SetModes(ctx, d.pat.NamespaceID, d.c.ID, 0, 0, []gateway.ModeChange{{
		Seen: gateway.Seen{ToolID: echo.ID, Hash: echo.Hash}, Mode: gateway.ModeDraft, Rule: `true`,
	}})
	require.NoError(t, err)
	require.Equal(t, 1, changed)
	echo = gatewaytest.Tool(t, d.svc, d.c, "echo")
	require.Equal(t, gateway.ModeDraft, echo.Mode)
	require.Empty(t, echo.Rule)

	require.Error(t, d.svc.IncludeConnection(ctx, d.pat.NamespaceID, 0, d.c.ID, gateway.ModeCustom))
}

// Rule: a custom tool whose definition changed is held like any other, and
// its rule lets nothing through meanwhile.
func TestACustomToolThatChangedIsHeld(t *testing.T) {
	d := newDrafting(t)
	ctx := t.Context()
	require.NoError(t, d.custom("echo", `true`))
	res, err := d.svc.Call(ctx, d.pat.NamespaceID, 0, d.by, "test__echo", json.RawMessage(`{}`))
	require.NoError(t, err)
	require.False(t, res.IsError)

	d.upstream.SetTool("echo", "Now does something else.")
	_, err = d.svc.Refresh(ctx, d.pat.NamespaceID, d.c.ID)
	require.NoError(t, err)
	_, err = d.svc.Call(ctx, d.pat.NamespaceID, 0, d.by, "test__echo", json.RawMessage(`{}`))
	require.ErrorIs(t, err, gateway.ErrNoSuchTool)
	echo := gatewaytest.Tool(t, d.svc, d.c, "echo")
	require.True(t, echo.Changed())
	require.False(t, echo.Offered())
}

// Rule: keeping a rule that is being written says how it stands: why it
// cannot be submitted, or else how it reads tidied and which arguments it
// reads that the tool does not list.
func TestKeepingARuleSaysHowItStands(t *testing.T) {
	d := newDrafting(t)
	svc, pat, c := d.svc, d.pat, d.c
	echo := gatewaytest.Tool(t, svc, c, "echo")
	ctx := t.Context()

	got, err := svc.EditRule(ctx, pat.NamespaceID, c.ID, 0, echo.ID, pat.ID, `args.text=="a"&&args.txt=="b"`)
	require.NoError(t, err)
	require.Equal(t, gateway.RuleCheck{Unlisted: []string{"txt"}, Tidy: `args.text == "a" && args.txt == "b"`}, got)

	got, err = svc.EditRule(ctx, pat.NamespaceID, c.ID, 0, echo.ID, pat.ID, `args.text ==`)
	require.NoError(t, err)
	require.NotEmpty(t, got.Problem)
	require.Empty(t, got.Tidy)
	require.Empty(t, got.Unlisted)

	// A comment keeps a rule from being tidied, and not from being a rule.
	got, err = svc.EditRule(ctx, pat.NamespaceID, c.ID, 0, echo.ID, pat.ID, "args.text == \"a\" // first")
	require.NoError(t, err)
	require.Equal(t, gateway.RuleCheck{}, got)

	view, err := svc.Rule(ctx, pat.NamespaceID, c.ID, 0, echo.ID, pat.ID)
	require.NoError(t, err)
	require.Empty(t, view.Unlisted)
	_, err = svc.EditRule(ctx, pat.NamespaceID, c.ID, 0, echo.ID+9999, pat.ID, `true`)
	require.ErrorIs(t, err, gateway.ErrNotFound)
}
