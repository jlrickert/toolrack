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

// MaxArguments bounds the arguments of one call.
const MaxArguments = 1 << 20

// ErrNoSuchTool is the answer to a call for a tool the caller is not
// offered, whatever the reason: it does not exist, belongs to someone else,
// is hidden, changed, or gone.
var ErrNoSuchTool = errors.New("no such tool")

// ErrArguments means a call's arguments are not a JSON object, or are too
// large.
var ErrArguments = errors.New("the arguments must be a JSON object of at most 1 MiB")

// Call runs the tool an agent knows as fullName for a user, and records
// that it did. tokenID is the access token the agent used, or zero.
//
// The result is the server's own, passed on as it came. When the server
// could not be reached or did not answer in time, the result is a tool
// error in toolrack's words, and the cause goes to the log.
func (s *Service) Call(ctx context.Context, userID, tokenID int64, fullName string, args json.RawMessage) (*mcp.CallToolResult, error) {
	args = bytes.TrimSpace(args)
	if len(args) == 0 || bytes.Equal(args, []byte("null")) {
		args = json.RawMessage(`{}`)
	}
	if len(args) > MaxArguments || args[0] != '{' || !json.Valid(args) {
		return nil, ErrArguments
	}
	connection, name, ok := strings.Cut(fullName, Separator)
	if !ok {
		return nil, ErrNoSuchTool
	}
	t, err := scanTool(s.pool.QueryRow(ctx, `SELECT `+toolColumns+`
		FROM toolrack.tools t JOIN toolrack.connections c ON c.id = t.connection_id
		WHERE `+canUse+` AND c.name = $2 AND t.name = $3`, userID, connection, name))
	if errors.Is(err, ErrNotFound) || (err == nil && !t.Offered()) {
		return nil, ErrNoSuchTool
	}
	if err != nil {
		return nil, err
	}

	start := s.clock.Now()
	result, callErr := s.forward(ctx, t, args)
	outcome := OutcomeOK
	switch {
	case callErr != nil && !unusable(callErr):
		// toolrackd's own failure, not the server's. The call did not run.
		return nil, fmt.Errorf("gateway: call tool %d of connection %d: %w", t.ID, t.ConnectionID, callErr)
	case callErr != nil:
		outcome = OutcomeFailed
		s.log.Warn("gateway: a call failed", "connection", t.ConnectionID, "tool", t.ID, "error", callErr)
		text := "toolrack could not reach this tool's server."
		if timedOut(callErr) {
			text = "This tool's server did not answer in time. The call may or may not have run."
		}
		result = &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
	case result.IsError:
		outcome = OutcomeToolError
	}
	s.record(userID, tokenID, t, args, outcome, s.clock.Now().Sub(start), start)
	return result, nil
}

var errNoResult = errors.New("gateway: the server sent no result")

// forward sends the call to the tool's server.
func (s *Service) forward(ctx context.Context, t Tool, args json.RawMessage) (*mcp.CallToolResult, error) {
	ctx, cancel := context.WithTimeout(ctx, s.callTimeout)
	defer cancel()
	conn, err := s.connect(ctx, t.ConnectionID)
	if err != nil {
		return nil, err
	}
	res, err := conn.CallTool(ctx, t.Name, args)
	if err != nil {
		// A protocol-level refusal leaves the session usable, but telling
		// that apart from a dead one is not worth a wrong guess.
		s.drop(t.ConnectionID)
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
// nothing else of them, and nothing of the result.
func (s *Service) record(userID, tokenID int64, t Tool, args json.RawMessage, outcome string, took time.Duration, at time.Time) {
	sum := sha256.Sum256(args)
	var token any
	if tokenID != 0 {
		token = tokenID
	}
	// The caller's context may already be done; the record is still owed.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := s.pool.Exec(ctx, `INSERT INTO toolrack.calls (user_id, token_id, connection_id, tool, args_hash, outcome, duration_ms, called_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		userID, token, t.ConnectionID, t.Name, hex.EncodeToString(sum[:]), outcome, took.Milliseconds(), at)
	if err != nil {
		s.log.Error("gateway: recording a call failed", "connection", t.ConnectionID, "error", err)
	}
}
