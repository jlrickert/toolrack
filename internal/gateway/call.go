package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Caller is who made a call and the credential they made it with: an access
// token or a CLI sign-in. At most one of the two is set, and neither for a
// call that came another way.
//
// ProjectID is the project the agent works in, or zero: the tools of that
// project's servers are the caller's to name beside the rack's.
type Caller struct {
	UserID                int64
	TokenID, CLISessionID int64
	ProjectID             int64
}

// Call runs the tool an agent served a rack knows as fullName, of the
// namespace nsID, and records that it did, for whom, through which rack,
// and which credential the agent used. rackID zero is the default rack.
//
// A tool that is draft in the rack is not run: the answer says how the
// call can be put in a draft.
//
// The result is the server's own, passed on as it came. When the server
// could not be reached, did not answer in time, or refused the call, or the
// relay it is behind is not connected, the result is a tool error in
// toolrack's words, and the cause goes to the log. A failed call is not
// tried again: nothing says whether the server ran it.
func (s *Service) Call(ctx context.Context, nsID, rackID int64, by Caller, fullName string, args json.RawMessage) (*mcp.CallToolResult, error) {
	args, err := cleanArguments(args)
	if err != nil {
		return nil, err
	}
	t, err := s.offeredTool(ctx, nsID, rackID, by, fullName)
	if err != nil {
		return nil, err
	}
	start := s.clock.Now()
	// Only a direct call runs here: one to a direct tool, or one to a
	// custom tool whose rule is true of these arguments. Every other is
	// never run by a call. The agent is told how its call can run, and that
	// it asked is recorded.
	//
	// A raise lifts that for a while: the call runs as a direct one would,
	// and the record says a raise is why.
	raised := false
	if !s.direct(ctx, t, args) {
		if !t.Raised(start) {
			s.record(ctx, nsID, rackID, by, t, args, outcomeDrafted, 0, start, 0, false)
			return told(draftOnly), nil
		}
		raised = true
	}
	result, outcome, err := s.run(ctx, t, args)
	if err != nil {
		return nil, err
	}
	s.record(ctx, nsID, rackID, by, t, args, outcome, s.clock.Now().Sub(start), start, 0, raised)
	return result, nil
}

// direct reports whether a call to t with these arguments runs at once. A
// rule that is not true, for any reason, is not direct: why goes to the
// log, and the agent is told nothing of the rule.
func (s *Service) direct(ctx context.Context, t Tool, args json.RawMessage) bool {
	switch t.Mode {
	case ModeDirect:
		return true
	case ModeCustom:
		ok, err := s.rules.Direct(ctx, t.Rule, args)
		if err != nil {
			s.log.Debug("gateway: a rule did not answer, so the call needs a draft", "connection", t.ConnectionID, "tool", t.ID, "error", err)
		}
		return ok
	}
	return false
}

// draftOnly is what an agent is told when it makes a call that needs a
// draft in its rack: one to a draft tool, or one a custom tool's rule did
// not let through. It says the same for both, so that it tells nothing of
// the rule.
const draftOnly = "This call needs a draft in this rack, so it was not run. Add it as a step to a draft with " +
	ReservedName + separator + builtinAddStep + " (open one with " + ReservedName + separator + builtinOpen +
	" first). A person reads the draft and applies it, and then the step runs."

// told is a tool error in toolrack's words.
func told(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

// cleanArguments returns a call's arguments as a JSON object, an empty one
// when none were sent, or ErrArguments.
func cleanArguments(args json.RawMessage) (json.RawMessage, error) {
	args = bytes.TrimSpace(args)
	if len(args) == 0 || bytes.Equal(args, []byte("null")) {
		args = json.RawMessage(`{}`)
	}
	if len(args) > MaxArguments || args[0] != '{' || !json.Valid(args) {
		return nil, ErrArguments
	}
	return args, nil
}

// offeredTool finds the tool an agent served a rack knows as fullName, or
// ErrNoSuchTool when the agent is not offered it, whatever the reason.
func (s *Service) offeredTool(ctx context.Context, nsID, rackID int64, by Caller, fullName string) (Tool, error) {
	connection, name, ok := strings.Cut(fullName, separator)
	if !ok {
		return Tool{}, ErrNoSuchTool
	}
	t, err := s.oneTool(ctx, selectTools(4)+`WHERE `+canServe(5)+` AND c.name = $2 AND t.name = $3`, nsID, connection, name, rackID, by.ProjectID)
	if errors.Is(err, ErrNotFound) || (err == nil && !t.Offered()) {
		return Tool{}, ErrNoSuchTool
	}
	if err != nil {
		return Tool{}, err
	}
	// A connector's tool the caller is not allowed is no tool at all, as
	// in the list.
	if allowed, err := s.permitted(ctx, by.UserID, []Tool{t}); err != nil {
		return Tool{}, err
	} else if len(allowed) == 0 {
		return Tool{}, ErrNoSuchTool
	}
	return t, nil
}

// run sends one call to the tool's server and says how it went: the result
// to pass on and the outcome to record. An error is toolrackd's own
// failure, and means the call did not run.
func (s *Service) run(ctx context.Context, t Tool, args json.RawMessage) (*mcp.CallToolResult, string, error) {
	result, callErr := s.forward(ctx, t, args)
	switch {
	case callErr != nil && !unusable(callErr):
		return nil, "", fmt.Errorf("gateway: call tool %d of connection %d: %w", t.ID, t.ConnectionID, callErr)
	case callErr != nil:
		s.log.Warn("gateway: a call failed", "connection", t.ConnectionID, "tool", t.ID, "error", callErr)
		// In toolrack's words: what the server said is its own text.
		text := "toolrack could not reach this tool's server."
		var before unsent
		switch {
		case offline(callErr):
			text = "This tool runs on its owner's machine, and the relay there is not connected."
			if t.source != t.ConnectionID {
				text = "This tool runs on the machine of the person who published it, and the relay there is not connected."
			}
		case timedOut(callErr):
			text = timedOutText
		case refused(callErr):
			text = "This tool's server refused the call. Check the arguments against the tool's description."
		case !errors.As(callErr, &before) && !overloaded(callErr):
			text = lostText
		}
		return told(text), outcomeFailed, nil
	case result.IsError:
		return result, outcomeToolError, nil
	}
	return result, outcomeOK, nil
}

// timedOutText is what is said of a call whose server did not answer, and
// lostText of one whose server was lost after the call was sent. Neither
// says the call did not run, because nothing here knows that.
const (
	timedOutText = "This tool's server did not answer in time. The call may or may not have run."
	lostText     = "toolrack lost this tool's server before it answered. The call may or may not have run."
)

// unsent is a failure from before a call was sent: the call did not run.
type unsent struct{ error }

func (u unsent) Unwrap() error { return u.error }

// forward sends the call to the tool's server.
func (s *Service) forward(ctx context.Context, t Tool, args json.RawMessage) (*mcp.CallToolResult, error) {
	ctx, cancel := context.WithTimeout(ctx, s.callTimeout)
	defer cancel()
	conn, err := s.connect(ctx, t.source)
	if err != nil {
		return nil, unsent{err}
	}
	res, err := conn.CallTool(ctx, t.Name, args)
	if err != nil {
		// A protocol-level refusal leaves the session usable, but telling
		// that apart from a dead one is not worth a wrong guess.
		s.dropFailed(t.source, conn)
		return nil, fromUpstream(err)
	}
	if res == nil {
		return nil, fromUpstream(errNoResult)
	}
	// Only the parts of a result an agent needs are passed on.
	out := &mcp.CallToolResult{Content: res.Content, StructuredContent: res.StructuredContent, IsError: res.IsError}
	if out.Content == nil {
		out.Content = []mcp.Content{}
	}
	return out, nil
}

// record writes the row for a call. It keeps a hash of the arguments and
// nothing else of them, and nothing of the result. draftID is the draft the
// call was a step of, or zero, and raised whether the call ran because of a
// raise. It trusts t: Call has checked the namespace.
func (s *Service) record(ctx context.Context, nsID, rackID int64, by Caller, t Tool, args json.RawMessage, outcome string, took time.Duration, at time.Time, draftID int64, raised bool) {
	sum := sha256.Sum256(args)
	// Zero means none, which the column holds as NULL.
	id := func(v int64) any {
		if v == 0 {
			return nil
		}
		return v
	}
	// The caller's context may already be done; the record is still owed.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), owedTimeout)
	defer cancel()
	// A call through the default rack names it, whichever way it was asked
	// for.
	//
	// A call that reached a server through a connection added from a
	// published one is recorded once more, for the namespace that
	// published it: who called which tool, when, and how it went. That
	// row names no rack, credential or draft, which are the caller's.
	lent := t.source != t.ConnectionID && outcome != outcomeDrafted
	_, err := s.pool.Exec(ctx, `INSERT INTO toolrack.calls (namespace_id, user_id, token_id, cli_session_id, connection_id, tool, args_hash, outcome, duration_ms, called_at, rack_id, draft_id, raised, lent)
		SELECT $1::bigint, $2::bigint, $3::bigint, $4::bigint, $5::bigint, $6::text, $7::text, $8::text, $9::bigint, $10::timestamptz,
			COALESCE($11::bigint, (SELECT r.id FROM toolrack.racks r WHERE r.namespace_id = $1::bigint AND r.name = '`+DefaultRack+`')), $12::bigint, $13::boolean, false
		UNION ALL
		SELECT src.namespace_id, $2::bigint, NULL, NULL, src.id, $6::text, $7::text, $8::text, $9::bigint, $10::timestamptz, NULL, NULL, false, true
			FROM toolrack.connections src WHERE $14::boolean AND src.id = $15::bigint`,
		nsID, by.UserID, id(by.TokenID), id(by.CLISessionID), t.ConnectionID, t.Name, hex.EncodeToString(sum[:]), outcome, took.Milliseconds(), at, id(rackID), id(draftID), raised, lent, t.source)
	if err != nil {
		s.log.Error("gateway: recording a call failed", "connection", t.ConnectionID, "error", err)
	}
}
