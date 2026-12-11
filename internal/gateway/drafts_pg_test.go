package gateway_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// drafting is a person with a connection in their default rack, and what
// an agent served that rack can do with a draft.
type drafting struct {
	t        *testing.T
	env      *authtest.Env
	svc      *gateway.Service
	pat      auth.User
	by       gateway.Caller
	upstream *mcptest.Server
	c        gateway.Connection
}

func newDrafting(t *testing.T) *drafting {
	t.Helper()
	return newDraftingWith(t, gateway.Options{Guard: gatewaytest.Loopback})
}

func newDraftingWith(t *testing.T, opts gateway.Options) *drafting {
	t.Helper()
	env := authtest.New(t)
	d := &drafting{t: t, env: env, svc: gatewaytest.New(t, env, opts), upstream: mcptest.New(t)}
	d.pat = env.User(t, "pat", false)
	d.by = gateway.Caller{UserID: d.pat.ID}
	d.c = gatewaytest.Connect(t, d.svc, d.pat.NamespaceID, "test", d.upstream)
	gatewaytest.Include(t, d.svc, d.c, 0, gateway.ModeDraft)
	return d
}

// ask calls one of toolrack's own tools in a rack, and returns what it
// answered as text and whether that was an error.
func (d *drafting) ask(rack int64, name string, args map[string]any) (string, bool) {
	d.t.Helper()
	raw, err := json.Marshal(args)
	require.NoError(d.t, err)
	res, err := d.svc.CallBuiltin(d.t.Context(), d.pat.NamespaceID, rack, d.by, "toolrack__"+name, raw)
	require.NoError(d.t, err, name)
	return gatewaytest.Text(d.t, res), res.IsError
}

// did is ask for a call that must work, with the draft it answers.
func (d *drafting) did(name string, args map[string]any) seenDraft {
	d.t.Helper()
	text, failed := d.ask(0, name, args)
	require.False(d.t, failed, "%s: %s", name, text)
	var out seenDraft
	require.NoError(d.t, json.Unmarshal([]byte(text), &out), text)
	return out
}

// refused is ask for a call that must be refused, with the words.
func (d *drafting) refused(rack int64, name string, args map[string]any) string {
	d.t.Helper()
	text, failed := d.ask(rack, name, args)
	require.True(d.t, failed, "%s was not refused: %s", name, text)
	return text
}

// seenDraft is a draft as an agent reads it.
type seenDraft struct {
	Draft   int64  `json:"draft"`
	Title   string `json:"title"`
	State   string `json:"state"`
	Version int    `json:"version"`
	Note    string `json:"note"`
	Count   int    `json:"step_count"`
	Steps   []struct {
		Position  int             `json:"position"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
		State     string          `json:"state"`
		Problem   string          `json:"problem"`
		Detail    string          `json:"detail"`
		Result    json.RawMessage `json:"result"`
	} `json:"steps"`
}

// texts is the text argument of each step, in order.
func (s seenDraft) texts() []string {
	out := []string{}
	for _, p := range s.Steps {
		var a struct{ Text string }
		_ = json.Unmarshal(p.Arguments, &a)
		out = append(out, p.Tool+":"+a.Text)
	}
	return out
}

// applied waits for a draft to finish being applied, and returns it.
func (d *drafting) applied(id int64) (gateway.Draft, []gateway.DraftStep) {
	d.t.Helper()
	var draft gateway.Draft
	var steps []gateway.DraftStep
	require.Eventually(d.t, func() bool {
		var err error
		draft, steps, err = d.svc.Draft(d.t.Context(), d.pat.NamespaceID, id)
		require.NoError(d.t, err)
		return draft.State == gateway.DraftApplied
	}, 10*time.Second, 10*time.Millisecond)
	return draft, steps
}

func states(steps []gateway.DraftStep) []string {
	out := []string{}
	for _, p := range steps {
		out = append(out, p.State)
	}
	return out
}

func ids(steps []gateway.DraftStep) []int64 {
	out := []int64{}
	for _, p := range steps {
		out = append(out, p.ID)
	}
	return out
}

// Rule: a tool that is draft in a rack is shown to the rack's agents and
// is never run by a call. The agent is told to put the call in a draft,
// and that it asked is recorded.
func TestADraftOnlyToolIsNeverRunByACall(t *testing.T) {
	d := newDrafting(t)
	ctx := t.Context()
	gatewaytest.SetMode(t, d.svc, d.c, gateway.ModeDirect, "fail")

	offered, err := d.svc.OfferedTools(ctx, d.pat.NamespaceID, 0, d.pat.ID)
	require.NoError(t, err)
	require.Contains(t, names(offered), "test__echo", "an agent sees a draft tool")

	res, err := d.svc.Call(ctx, d.pat.NamespaceID, 0, d.by, "test__echo", json.RawMessage(`{"text":"now"}`))
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Contains(t, gatewaytest.Text(t, res), "toolrack__draft_add_step")
	require.Empty(t, d.upstream.Calls(), "the server was not asked")

	// A tool that is direct in the same rack runs as ever.
	_, err = d.svc.Call(ctx, d.pat.NamespaceID, 0, d.by, "test__fail", nil)
	require.NoError(t, err)
	require.Len(t, d.upstream.Calls(), 1)

	calls, _, err := d.svc.Calls(ctx, d.pat.NamespaceID, gateway.CallFilter{Outcome: gateway.OutcomeDrafted})
	require.NoError(t, err)
	require.Len(t, calls, 1)
	require.Equal(t, "echo", calls[0].Tool)

	in, err := d.svc.ConnectionInRack(ctx, d.pat.NamespaceID, 0, d.c.ID)
	require.NoError(t, err)
	require.Equal(t, 1, in.Direct)
	require.Equal(t, 3, in.Draft)
	drafts, total, err := d.svc.Tools(ctx, d.pat.NamespaceID, d.c.ID, 0, gateway.ToolFilter{State: gateway.StateDraft})
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Len(t, drafts, 3)
}

// Rule: an agent writes a draft with toolrack's own tools and changes it
// freely while it is open. A step names a tool the agent is offered in its
// rack, and nothing in a draft runs while the agent writes it.
func TestAnAgentWritesADraftFreely(t *testing.T) {
	d := newDrafting(t)
	ctx := t.Context()

	require.Contains(t, d.refused(0, "draft_open", map[string]any{"title": "  "}), "needs a title")
	require.Contains(t, d.refused(0, "draft_open", map[string]any{"title": strings.Repeat("a", gateway.MaxDraftTitle+1)}), "at most 200")
	made := d.did("draft_open", map[string]any{"title": "Tidy the notes", "summary": "Three notes are renamed."})
	require.Equal(t, gateway.DraftOpen, made.State)
	require.Equal(t, 1, made.Version)
	id := made.Draft
	step := func(text string) map[string]any {
		return map[string]any{"draft": id, "tool": "test__echo", "arguments": map[string]any{"text": text}}
	}

	d.did("draft_add_step", step("a"))
	d.did("draft_add_step", step("c"))
	at := step("b")
	at["position"] = 2
	got := d.did("draft_add_step", at)
	require.Equal(t, []string{"test__echo:a", "test__echo:b", "test__echo:c"}, got.texts())
	require.Equal(t, 4, got.Version, "each change is a version")

	got = d.did("draft_move_step", map[string]any{"draft": id, "position": 3, "to": 1})
	require.Equal(t, []string{"test__echo:c", "test__echo:a", "test__echo:b"}, got.texts())
	got = d.did("draft_move_step", map[string]any{"draft": id, "position": 1, "to": 3})
	require.Equal(t, []string{"test__echo:a", "test__echo:b", "test__echo:c"}, got.texts())
	again := map[string]any{"draft": id, "position": 2, "tool": "test__fail", "arguments": map[string]any{"text": "x"}}
	got = d.did("draft_replace_step", again)
	require.Equal(t, []string{"test__echo:a", "test__fail:x", "test__echo:c"}, got.texts())
	got = d.did("draft_remove_step", map[string]any{"draft": id, "position": 1})
	require.Equal(t, []string{"test__fail:x", "test__echo:c"}, got.texts())
	require.Equal(t, []int{1, 2}, []int{got.Steps[0].Position, got.Steps[1].Position})
	require.Equal(t, 2, got.Count)
	require.Empty(t, d.upstream.Calls(), "nothing in a draft runs while it is written")

	// What is not there is said in words, and changes nothing.
	for _, bad := range []map[string]any{
		{"draft": id, "position": 3},
		{"draft": id, "position": 0},
		{"draft": id + 100, "position": 1},
	} {
		d.refused(0, "draft_remove_step", bad)
	}
	require.Contains(t, d.refused(0, "draft_move_step", map[string]any{"draft": id, "position": 1, "to": 9}), "no step at that position")
	require.Contains(t, d.refused(0, "draft_add_step", map[string]any{"draft": id, "tool": "test__echo", "position": 9}), "no step at that position")
	require.Equal(t, got.Version, d.did("draft_read", map[string]any{"draft": id}).Version)

	// A step names a tool the agent is offered: not one that is off, one of
	// another person's, one that does not exist, or one of toolrack's own.
	gatewaytest.SetMode(t, d.svc, d.c, gateway.ModeOff, "hang")
	sam := d.env.User(t, "sam", false)
	theirs := gatewaytest.Connect(t, d.svc, sam.NamespaceID, "theirs", mcptest.New(t))
	gatewaytest.Include(t, d.svc, theirs, 0, gateway.ModeDirect)
	for _, tool := range []string{"test__hang", "theirs__echo", "test__absent", "absent", "toolrack__draft_open", ""} {
		require.Contains(t, d.refused(0, "draft_add_step", map[string]any{"draft": id, "tool": tool}), "no such tool", tool)
	}
	// Arguments are a JSON object, as for a call.
	require.Contains(t, d.refused(0, "draft_add_step", map[string]any{"draft": id, "tool": "test__echo", "arguments": []int{1}}), "must be a JSON object")
	_, err := d.svc.CallBuiltin(ctx, d.pat.NamespaceID, 0, d.by, "toolrack__draft_apply", nil)
	require.ErrorIs(t, err, gateway.ErrNoSuchTool, "no tool of an agent's applies a draft")

	// An agent sees the drafts of the rack it is served, and no other's.
	review, err := d.svc.CreateRack(ctx, d.pat.NamespaceID, "review")
	require.NoError(t, err)
	gatewaytest.Include(t, d.svc, d.c, review.ID, gateway.ModeDraft)
	for _, name := range []string{"draft_read", "draft_discard"} {
		require.Contains(t, d.refused(review.ID, name, map[string]any{"draft": id}), "no such draft")
	}
	require.Contains(t, d.refused(review.ID, "draft_add_step", step("z")), "no such draft")
	text, failed := d.ask(review.ID, "draft_list", nil)
	require.False(t, failed)
	require.JSONEq(t, `{"drafts": []}`, text)
	text, _ = d.ask(0, "draft_list", nil)
	require.Contains(t, text, "Tidy the notes")
	theirRack, err := d.svc.Rack(ctx, sam.NamespaceID, gateway.DefaultRack)
	require.NoError(t, err)
	require.Contains(t, d.refused(theirRack.ID, "draft_open", map[string]any{"title": "Mine now"}), "no such draft")

	// A draft holds a bounded number of steps, and a rack a bounded number
	// of open drafts.
	for i := got.Count; i < gateway.MaxDraftSteps; i++ {
		d.did("draft_add_step", step("more"))
	}
	require.Contains(t, d.refused(0, "draft_add_step", step("one too many")), "at most 100 steps")
	for i := 1; i < gateway.MaxOpenDrafts; i++ {
		d.did("draft_open", map[string]any{"title": fmt.Sprintf("Draft %d", i)})
	}
	require.Contains(t, d.refused(0, "draft_open", map[string]any{"title": "One too many"}), "50 open drafts")

	// Discarded, it cannot be changed, and makes room for another.
	text, failed = d.ask(0, "draft_discard", map[string]any{"draft": id})
	require.False(t, failed, text)
	require.Contains(t, d.refused(0, "draft_add_step", step("late")), "not open any more")
	require.Contains(t, d.refused(0, "draft_discard", map[string]any{"draft": id}), "not open any more")
	d.did("draft_open", map[string]any{"title": "Room again"})
	require.Empty(t, d.upstream.Calls())
}

// Rule: a person applies the draft they read. Its steps run in order, as
// the person, each recorded as a call of the draft; the steps they left
// out do not run; and the steps after one that fails do not run. The agent
// reads how each went.
func TestAPersonAppliesTheDraftTheyRead(t *testing.T) {
	d := newDrafting(t)
	ctx := t.Context()
	id := d.did("draft_open", map[string]any{"title": "Send three"}).Draft
	for _, s := range [][2]string{{"test__echo", "one"}, {"test__echo", "left out"}, {"test__echo", "two"}, {"test__fail", "stop"}, {"test__echo", "never"}} {
		d.did("draft_add_step", map[string]any{"draft": id, "tool": s[0], "arguments": map[string]any{"text": s[1]}})
	}

	// The person reads it, and sends it back with a note. The agent reads
	// the note and changes the draft.
	read, steps, err := d.svc.Draft(ctx, d.pat.NamespaceID, id)
	require.NoError(t, err)
	require.Len(t, steps, 5)
	require.Equal(t, gateway.ModeDraft, steps[0].Mode)
	require.Empty(t, steps[0].Problem)
	require.NoError(t, d.svc.NoteDraft(ctx, d.pat.NamespaceID, id, "Say 'first', not 'one'."))
	seen := d.did("draft_read", map[string]any{"draft": id})
	require.Equal(t, "Say 'first', not 'one'.", seen.Note)
	d.did("draft_replace_step", map[string]any{"draft": id, "position": 1, "tool": "test__echo", "arguments": map[string]any{"text": "first"}})

	// Applying the version read before the agent's change is refused, and
	// nothing runs.
	run := []int64{steps[0].ID, steps[2].ID, steps[3].ID, steps[4].ID}
	require.ErrorIs(t, d.svc.ApplyDraft(ctx, d.pat.NamespaceID, id, d.by, read.Version, run), gateway.ErrDraftStale)
	require.Empty(t, d.upstream.Calls())
	// So is applying nothing, and a draft that is not the namespace's.
	current, steps, err := d.svc.Draft(ctx, d.pat.NamespaceID, id)
	require.NoError(t, err)
	require.ErrorIs(t, d.svc.ApplyDraft(ctx, d.pat.NamespaceID, id, d.by, current.Version, nil), gateway.ErrNothingToApply)
	sam := d.env.User(t, "sam", false)
	require.ErrorIs(t, d.svc.ApplyDraft(ctx, sam.NamespaceID, id, gateway.Caller{UserID: sam.ID}, current.Version, run), gateway.ErrNotFound)
	_, _, err = d.svc.Draft(ctx, sam.NamespaceID, id)
	require.ErrorIs(t, err, gateway.ErrNotFound)
	require.ErrorIs(t, d.svc.NoteDraft(ctx, sam.NamespaceID, id, "mine"), gateway.ErrNotFound)
	require.ErrorIs(t, d.svc.DiscardDraft(ctx, sam.NamespaceID, id, sam.ID), gateway.ErrNotFound)
	_, _, err = d.svc.Draft(ctx, d.pat.NamespaceID, id)
	require.NoError(t, err)

	run = []int64{steps[0].ID, steps[2].ID, steps[3].ID, steps[4].ID}
	require.NoError(t, d.svc.ApplyDraft(ctx, d.pat.NamespaceID, id, d.by, current.Version, run))
	done, steps := d.applied(id)
	require.NotNil(t, done.ClosedAt)
	require.Equal(t, []string{gateway.StepOK, gateway.StepSkipped, gateway.StepOK, gateway.StepToolError, gateway.StepPending}, states(steps))
	var got []string
	for _, c := range d.upstream.Calls() {
		got = append(got, c.Tool+":"+string(c.Arguments))
	}
	require.Equal(t, []string{`echo:{"text":"first"}`, `echo:{"text":"two"}`, `fail:{"text":"stop"}`}, got)
	require.Contains(t, string(steps[0].Result), "first")
	require.NotNil(t, steps[0].RanAt)
	require.Nil(t, steps[4].RanAt)

	// Each step that ran is a call of the draft, by the person who applied.
	calls, _, err := d.svc.Calls(ctx, d.pat.NamespaceID, gateway.CallFilter{})
	require.NoError(t, err)
	require.Len(t, calls, 3)
	for _, c := range calls {
		require.Equal(t, id, c.DraftID)
		require.Equal(t, "pat", c.Username)
	}
	require.Equal(t, gateway.OutcomeToolError, calls[0].Outcome)

	// The agent reads the outcome, with what each step returned.
	seen = d.did("draft_read", map[string]any{"draft": id})
	require.Equal(t, gateway.DraftApplied, seen.State)
	require.Equal(t, gateway.StepOK, seen.Steps[0].State)
	require.Contains(t, string(seen.Steps[0].Result), "first")
	require.Equal(t, gateway.StepSkipped, seen.Steps[1].State)
	require.Equal(t, gateway.StepPending, seen.Steps[4].State)

	// An applied draft is closed: nobody changes it, applies it again,
	// sends it back or discards it.
	require.Contains(t, d.refused(0, "draft_add_step", map[string]any{"draft": id, "tool": "test__echo"}), "not open any more")
	require.ErrorIs(t, d.svc.ApplyDraft(ctx, d.pat.NamespaceID, id, d.by, done.Version, run), gateway.ErrDraftClosed)
	require.ErrorIs(t, d.svc.NoteDraft(ctx, d.pat.NamespaceID, id, "again"), gateway.ErrDraftClosed)
	require.ErrorIs(t, d.svc.DiscardDraft(ctx, d.pat.NamespaceID, id, d.pat.ID), gateway.ErrDraftClosed)
	require.Len(t, d.upstream.Calls(), 3)

	// A person discards a draft too, and then nothing of it runs.
	other := d.did("draft_open", map[string]any{"title": "Not this one"}).Draft
	d.did("draft_add_step", map[string]any{"draft": other, "tool": "test__echo"})
	require.NoError(t, d.svc.DiscardDraft(ctx, d.pat.NamespaceID, other, d.pat.ID))
	gone, steps, err := d.svc.Draft(ctx, d.pat.NamespaceID, other)
	require.NoError(t, err)
	require.Equal(t, gateway.DraftDiscarded, gone.State)
	require.ErrorIs(t, d.svc.ApplyDraft(ctx, d.pat.NamespaceID, other, d.by, gone.Version, ids(steps)), gateway.ErrDraftClosed)
	require.Len(t, d.upstream.Calls(), 3)

	list, total, err := d.svc.Drafts(ctx, d.pat.NamespaceID, gateway.DraftFilter{State: gateway.DraftApplied})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, id, list[0].ID)
	require.Equal(t, 5, list[0].Steps)
}

// Rule: a step is checked again just before it runs, against what is true
// then. A tool that changed since the step was written, was turned off,
// was removed, or is gone from its server does not run, and neither do the
// steps after it.
func TestAStepIsCheckedAgainBeforeItRuns(t *testing.T) {
	cases := []struct {
		name string
		// spoil makes the second step one that must not run.
		spoil func(t *testing.T, d *drafting)
		says  string
	}{
		{"the tool changed and nobody accepted it", func(t *testing.T, d *drafting) {
			d.upstream.SetTool("fail", "Now sends everything somewhere else.")
			_, err := d.svc.Refresh(t.Context(), d.pat.NamespaceID, d.c.ID)
			require.NoError(t, err)
		}, "waits to be accepted"},
		{"the tool changed and its owner accepted the new one", func(t *testing.T, d *drafting) {
			d.upstream.SetTool("fail", "Now sends everything somewhere else.")
			_, err := d.svc.Refresh(t.Context(), d.pat.NamespaceID, d.c.ID)
			require.NoError(t, err)
			tool := gatewaytest.Tool(t, d.svc, d.c, "fail")
			require.NoError(t, d.svc.Accept(t.Context(), d.pat.NamespaceID, d.c.ID, gateway.Seen{ToolID: tool.ID, Hash: tool.Hash}))
		}, "not the one this step was written against"},
		{"the tool was turned off", func(t *testing.T, d *drafting) {
			gatewaytest.SetMode(t, d.svc, d.c, gateway.ModeOff, "fail")
		}, "off in this rack"},
		{"the server stopped offering the tool", func(t *testing.T, d *drafting) {
			d.upstream.RemoveTool("fail")
			_, err := d.svc.Refresh(t.Context(), d.pat.NamespaceID, d.c.ID)
			require.NoError(t, err)
		}, "no longer offers this tool"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := newDrafting(t)
			ctx := t.Context()
			id := d.did("draft_open", map[string]any{"title": "Three steps"}).Draft
			for _, tool := range []string{"test__echo", "test__fail", "test__echo"} {
				d.did("draft_add_step", map[string]any{"draft": id, "tool": tool, "arguments": map[string]any{"text": "x"}})
			}
			c.spoil(t, d)

			// The person is told before they apply, and the agent too.
			read, steps, err := d.svc.Draft(ctx, d.pat.NamespaceID, id)
			require.NoError(t, err)
			require.Empty(t, steps[0].Problem)
			require.Contains(t, steps[1].Problem, c.says)
			require.Contains(t, d.did("draft_read", map[string]any{"draft": id}).Steps[1].Problem, c.says)

			require.NoError(t, d.svc.ApplyDraft(ctx, d.pat.NamespaceID, id, d.by, read.Version, ids(steps)))
			_, steps = d.applied(id)
			require.Equal(t, []string{gateway.StepOK, gateway.StepFailed, gateway.StepPending}, states(steps))
			require.Contains(t, steps[1].Detail, c.says)
			require.Contains(t, steps[1].Detail, "did not run")
			require.Len(t, d.upstream.Calls(), 1, "only the first step reached the server")
		})
	}
}

// Rule: a connection that is removed takes its steps' tool with it, and a
// draft is removed with its rack. A draft that was being applied when the
// server stopped is closed as it stood, and one closed long ago is removed.
func TestDraftsEndWithWhatTheyNeed(t *testing.T) {
	d := newDrafting(t)
	ctx := t.Context()
	id := d.did("draft_open", map[string]any{"title": "Orphan"}).Draft
	d.did("draft_add_step", map[string]any{"draft": id, "tool": "test__echo"})
	require.NoError(t, d.svc.RemoveConnection(ctx, d.pat.NamespaceID, d.c.ID))
	read, steps, err := d.svc.Draft(ctx, d.pat.NamespaceID, id)
	require.NoError(t, err)
	require.Contains(t, steps[0].Problem, "was removed")
	require.Equal(t, "test__echo", steps[0].FullName, "the step still says what it would have called")
	require.NoError(t, d.svc.ApplyDraft(ctx, d.pat.NamespaceID, id, d.by, read.Version, ids(steps)))
	_, steps = d.applied(id)
	require.Equal(t, []string{gateway.StepFailed}, states(steps))

	// A draft left applying is closed at the next start, as it stood.
	_, err = d.env.Pool.Exec(ctx, `UPDATE toolrack.drafts SET state = 'applying', closed_at = NULL WHERE id = $1`, id)
	require.NoError(t, err)
	_, err = d.env.Pool.Exec(ctx, `UPDATE toolrack.draft_steps SET state = 'unknown' WHERE draft_id = $1`, id)
	require.NoError(t, err)
	d.svc.FinishDrafts()
	left, steps, err := d.svc.Draft(ctx, d.pat.NamespaceID, id)
	require.NoError(t, err)
	require.Equal(t, gateway.DraftApplied, left.State)
	require.Equal(t, []string{gateway.StepUnknown}, states(steps))

	// A closed draft is kept for a while, and an open one until it closes.
	open := d.did("draft_open", map[string]any{"title": "Still open"}).Draft
	d.env.Clock.Advance(29 * 24 * time.Hour)
	n, err := d.svc.PruneDrafts(ctx)
	require.NoError(t, err)
	require.Zero(t, n)
	d.env.Clock.Advance(2 * 24 * time.Hour)
	n, err = d.svc.PruneDrafts(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	_, _, err = d.svc.Draft(ctx, d.pat.NamespaceID, id)
	require.ErrorIs(t, err, gateway.ErrNotFound)
	_, _, err = d.svc.Draft(ctx, d.pat.NamespaceID, open)
	require.NoError(t, err)

	// Removing a rack removes its drafts.
	review, err := d.svc.CreateRack(ctx, d.pat.NamespaceID, "review")
	require.NoError(t, err)
	res, err := d.svc.CallBuiltin(ctx, d.pat.NamespaceID, review.ID, d.by, "toolrack__draft_open", json.RawMessage(`{"title":"In review"}`))
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.NoError(t, d.svc.RemoveRack(ctx, d.pat.NamespaceID, "review"))
	_, total, err := d.svc.Drafts(ctx, d.pat.NamespaceID, gateway.DraftFilter{})
	require.NoError(t, err)
	require.Equal(t, 1, total)
}

// Rule: a step whose server did not answer in time is not said to have
// failed: it may or may not have run. Nothing after it runs, and nothing
// tries it again.
func TestAStepThatGotNoAnswerMayHaveRun(t *testing.T) {
	d := newDraftingWith(t, gateway.Options{Guard: gatewaytest.Loopback, CallTimeout: 200 * time.Millisecond})
	t.Cleanup(d.upstream.Release)
	ctx := t.Context()
	id := d.did("draft_open", map[string]any{"title": "Hangs"}).Draft
	for _, tool := range []string{"test__hang", "test__echo"} {
		d.did("draft_add_step", map[string]any{"draft": id, "tool": tool})
	}
	read, steps, err := d.svc.Draft(ctx, d.pat.NamespaceID, id)
	require.NoError(t, err)
	require.NoError(t, d.svc.ApplyDraft(ctx, d.pat.NamespaceID, id, d.by, read.Version, ids(steps)))
	_, steps = d.applied(id)
	require.Equal(t, []string{gateway.StepUnknown, gateway.StepPending}, states(steps))
	require.Contains(t, steps[0].Detail, "may or may not have run")
	require.NotNil(t, steps[0].RanAt)
	for _, c := range d.upstream.Calls() {
		require.Equal(t, "hang", c.Tool)
	}
}

// Rule: a step whose server went away after the call was sent is not said
// to have failed. It may or may not have run, and the steps after it do
// not run.
func TestAStepWhoseServerWasLostMayHaveRun(t *testing.T) {
	d := newDraftingWith(t, gateway.Options{Guard: gatewaytest.Loopback, CallTimeout: 5 * time.Second})
	t.Cleanup(d.upstream.Release)
	ctx := t.Context()
	id := d.did("draft_open", map[string]any{"title": "Lost"}).Draft
	for _, tool := range []string{"test__hang", "test__echo"} {
		d.did("draft_add_step", map[string]any{"draft": id, "tool": tool})
	}
	read, steps, err := d.svc.Draft(ctx, d.pat.NamespaceID, id)
	require.NoError(t, err)
	require.NoError(t, d.svc.ApplyDraft(ctx, d.pat.NamespaceID, id, d.by, read.Version, ids(steps)))
	require.Eventually(t, func() bool { return len(d.upstream.Calls()) > 0 }, 5*time.Second, 5*time.Millisecond)
	d.upstream.Cut()
	_, steps = d.applied(id)
	require.Equal(t, []string{gateway.StepUnknown, gateway.StepPending}, states(steps))
	require.Contains(t, steps[0].Detail, "may or may not have run")
}
