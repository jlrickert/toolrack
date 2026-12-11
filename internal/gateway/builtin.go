package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// toolrack's own tools, which an agent uses to write a draft. They are
// offered under the connection name no person can take, so a server's tool
// cannot stand in for one.
const (
	builtinOpen    = "draft_open"
	builtinList    = "draft_list"
	builtinRead    = "draft_read"
	builtinAddStep = "draft_add_step"
	builtinReplace = "draft_replace_step"
	builtinRemove  = "draft_remove_step"
	builtinMove    = "draft_move_step"
	builtinDiscard = "draft_discard"
)

// builtin is one of toolrack's own tools.
type builtin struct {
	name, title, description, schema string
	readOnly                         bool
}

const (
	draftProperty    = `"draft": {"type": "integer", "description": "The draft's id, from draft_open or draft_list."}`
	positionProperty = `"position": {"type": "integer", "minimum": 1, "description": "The step's place in the draft, counted from 1."}`
	callProperties   = `"tool": {"type": "string", "description": "The tool to call, by the full name it is listed under, such as notes__create."},
		"arguments": {"type": "object", "description": "The arguments of the call, as the tool's own schema describes them."}`
)

var builtins = []builtin{
	{
		name: builtinOpen, title: "Open a draft",
		description: "Start a draft: a list of tool calls that a person reads and applies. Nothing in a draft runs until a person applies it. " +
			"Use a draft for calls to tools that are draft-only, and for any change you want a person to see before it happens. " +
			"Give it a title that says what it is for; the person reads the title and the summary first.",
		schema: `{"type": "object", "properties": {
			"title": {"type": "string", "description": "What the draft is for, in a line."},
			"summary": {"type": "string", "description": "What applying it will change, and why, in plain words."}},
			"required": ["title"]}`,
	},
	{
		name: builtinList, title: "List drafts", readOnly: true,
		description: "List the drafts of this rack: the open ones first, then those that were applied or discarded.",
		schema:      `{"type": "object", "properties": {}}`,
	},
	{
		name: builtinRead, title: "Read a draft", readOnly: true,
		description: "Read one draft: its state, its steps, the note a person left when sending it back, and, once it was applied, how each step went and what it returned.",
		schema:      `{"type": "object", "properties": {` + draftProperty + `}, "required": ["draft"]}`,
	},
	{
		name: builtinAddStep, title: "Add a step to a draft",
		description: "Add one tool call to an open draft. The call is recorded, not run. It goes at the end unless you give a position.",
		schema: `{"type": "object", "properties": {` + draftProperty + `, ` + callProperties + `,
			"position": {"type": "integer", "minimum": 1, "description": "Where to put the step, counted from 1. Without it the step goes at the end."}},
			"required": ["draft", "tool"]}`,
	},
	{
		name: builtinReplace, title: "Replace a step of a draft",
		description: "Write one step of an open draft again: another call in its place.",
		schema:      `{"type": "object", "properties": {` + draftProperty + `, ` + positionProperty + `, ` + callProperties + `}, "required": ["draft", "position", "tool"]}`,
	},
	{
		name: builtinRemove, title: "Remove a step from a draft",
		description: "Take one step out of an open draft. The steps after it move up.",
		schema:      `{"type": "object", "properties": {` + draftProperty + `, ` + positionProperty + `}, "required": ["draft", "position"]}`,
	},
	{
		name: builtinMove, title: "Move a step of a draft",
		description: "Move one step of an open draft to another place. Steps run in order when the draft is applied.",
		schema: `{"type": "object", "properties": {` + draftProperty + `, ` + positionProperty + `,
			"to": {"type": "integer", "minimum": 1, "description": "The place to move it to, counted from 1."}},
			"required": ["draft", "position", "to"]}`,
	},
	{
		name: builtinDiscard, title: "Discard a draft",
		description: "Throw an open draft away. Nothing in it runs.",
		schema:      `{"type": "object", "properties": {` + draftProperty + `}, "required": ["draft"]}`,
	},
}

// Builtins returns toolrack's own tools as an agent is offered them. They
// are the same for every rack, and act only on the drafts of the rack a
// call comes through.
func Builtins() []Tool {
	out := make([]Tool, 0, len(builtins))
	for _, b := range builtins {
		out = append(out, Tool{
			Name: b.name, Title: b.title, Description: b.description, Schema: json.RawMessage(b.schema), ReadOnly: b.readOnly,
			Mode: ModeDirect, Own: ModeDirect, Connection: ReservedName, FullName: ReservedName + separator + b.name,
		})
	}
	return out
}

// IsBuiltin reports whether fullName is in the part of the tool names kept
// for toolrack's own tools.
func IsBuiltin(fullName string) bool {
	return strings.HasPrefix(fullName, ReservedName+separator)
}

// builtinArgs is every argument one of toolrack's own tools takes.
type builtinArgs struct {
	Draft     int64           `json:"draft"`
	Title     string          `json:"title"`
	Summary   string          `json:"summary"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Position  int             `json:"position"`
	To        int             `json:"to"`
}

// draftSeen is a draft as its agent reads it.
type draftSeen struct {
	Draft   int64  `json:"draft"`
	Title   string `json:"title"`
	Summary string `json:"summary,omitempty"`
	// State is open, applying, applied or discarded.
	State   string `json:"state"`
	Version int    `json:"version"`
	// Note is what a person said when sending the draft back.
	Note  string     `json:"note,omitempty"`
	Count int        `json:"step_count"`
	Steps []stepSeen `json:"steps,omitempty"`
}

// stepSeen is a step as the draft's agent reads it.
type stepSeen struct {
	Position  int             `json:"position"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	// State is pending, skipped, ok, tool_error, failed or unknown.
	State string `json:"state"`
	// Problem says why the step would not run if the draft were applied
	// now, and Detail why it did not run or what is not known about it.
	Problem string          `json:"problem,omitempty"`
	Detail  string          `json:"detail,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
}

func seen(d Draft, steps []DraftStep) draftSeen {
	out := draftSeen{Draft: d.ID, Title: d.Title, Summary: d.Summary, State: d.State, Version: d.Version, Note: d.Note, Count: d.Steps}
	for _, p := range steps {
		out.Steps = append(out.Steps, stepSeen{
			Position: p.Position, Tool: p.FullName, Arguments: p.Arguments, State: p.State,
			Problem: p.Problem, Detail: p.Detail, Result: p.Result,
		})
	}
	return out
}

// CallBuiltin runs one of toolrack's own tools for an agent served a rack
// of the namespace nsID. It reads and changes the drafts of that rack and
// nothing else: it runs no tool, and it applies nothing. rackID zero is the
// default rack.
//
// What the agent got wrong is answered as a tool error in toolrack's
// words. A name that is not one of the tools is ErrNoSuchTool.
func (s *Service) CallBuiltin(ctx context.Context, nsID, rackID int64, by Caller, fullName string, args json.RawMessage) (*mcp.CallToolResult, error) {
	name := strings.TrimPrefix(fullName, ReservedName+separator)
	known := false
	for _, b := range builtins {
		known = known || b.name == name
	}
	if !known || !IsBuiltin(fullName) {
		return nil, ErrNoSuchTool
	}
	args, err := cleanArguments(args)
	if err != nil {
		return nil, err
	}
	var in builtinArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return told("The arguments do not fit this tool. Check them against its description."), nil
	}

	var out any
	switch name {
	case builtinOpen:
		var d Draft
		if d, err = s.OpenDraft(ctx, nsID, rackID, by, in.Title, in.Summary); err == nil {
			out = seen(d, nil)
		}
	case builtinList:
		var list []Draft
		if list, _, err = s.RackDrafts(ctx, nsID, rackID, DraftFilter{}); err == nil {
			all := make([]draftSeen, 0, len(list))
			for _, d := range list {
				all = append(all, seen(d, nil))
			}
			out = map[string]any{"drafts": all}
		}
	case builtinRead:
		out, err = seenOf(s.RackDraft(ctx, nsID, rackID, in.Draft))
	case builtinAddStep:
		out, err = seenOf(s.AddStep(ctx, nsID, rackID, by, in.Draft, in.Position, in.Tool, in.Arguments))
	case builtinReplace:
		out, err = seenOf(s.ReplaceStep(ctx, nsID, rackID, by, in.Draft, in.Position, in.Tool, in.Arguments))
	case builtinRemove:
		out, err = seenOf(s.RemoveStep(ctx, nsID, rackID, in.Draft, in.Position))
	case builtinMove:
		out, err = seenOf(s.MoveStep(ctx, nsID, rackID, in.Draft, in.Position, in.To))
	case builtinDiscard:
		if err = s.DiscardRackDraft(ctx, nsID, rackID, in.Draft); err == nil {
			out = map[string]any{"draft": in.Draft, "state": DraftDiscarded}
		}
	}
	var ue UserError
	switch {
	case errors.Is(err, ErrNotFound):
		return told("There is no such draft in this rack."), nil
	case errors.As(err, &ue):
		return told(ue.Error()), nil
	case err != nil:
		return nil, err
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("gateway: answer %s: %w", name, err)
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}, nil
}

func seenOf(d Draft, steps []DraftStep, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return seen(d, steps), nil
}
