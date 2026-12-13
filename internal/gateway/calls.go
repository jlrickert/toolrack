package gateway

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The outcomes of a call, as a record names them.
const (
	OutcomeOK        = outcomeOK
	OutcomeToolError = outcomeToolError
	OutcomeFailed    = outcomeFailed
	OutcomeDrafted   = outcomeDrafted
)

// What made a call, as a record names it.
const (
	CredentialToken = "token"
	CredentialCLI   = "cli"
)

// CallRecord is one call an agent made, as its namespace is shown it. It
// holds nothing of the arguments or the result: neither is kept.
type CallRecord struct {
	ID int64
	At time.Time
	// Tool is the tool's name at its server. Connection is the name of the
	// connection it went through, or empty once that has been removed.
	Tool       string
	Connection string
	// Username is who made the call.
	Username string
	// Credential is the name of the access token or of the machine whose
	// CLI sign-in was presented, and CredentialKind which it was: CredentialToken,
	// CredentialCLI, or empty for neither, or once that credential is gone.
	Credential, CredentialKind string
	// Outcome is one of the Outcome constants.
	Outcome  string
	Duration time.Duration
	// Rack is the name of the rack the call came through, or empty once
	// that rack has been removed.
	Rack string
	// DraftID is the draft the call was a step of, or zero for a call an
	// agent made itself, and once that draft has been removed.
	DraftID int64
	// Raised says the call ran at once because of a raise.
	Raised bool
	// Lent says the call was made by somebody outside the namespace,
	// through a connection its owner published. It names no rack,
	// credential or draft: those are the caller's.
	Lent bool
}

// CallCursor is a place in a namespace's calls: the record a page ended
// on. The next page starts after it.
type CallCursor struct {
	At time.Time
	ID int64
}

// CallFilter narrows a list of calls.
type CallFilter struct {
	// Outcome is one of the Outcome constants, or empty for all.
	Outcome string
	// Query matches part of the tool's name.
	Query string
	// By is the username of who made the calls, or empty for anybody.
	// A name nobody has matches nothing.
	By string
	// After continues a list from where a page ended. Nil starts at the
	// newest call.
	After *CallCursor
	// Limit is the page size. Zero, or more than MaxCallsListed, means
	// MaxCallsListed.
	Limit int
}

// MaxCallsListed is the most calls one page holds.
const MaxCallsListed = 200

// Calls lists the calls made through a namespace's connections, newest
// first. It returns where the page ended when there are more, and nil when
// there are none.
//
// A page is found by position, not by counting past the pages before it, so
// the last page costs what the first does. The order is the one the index
// calls_page is in, so nothing is sorted.
func (s *Service) Calls(ctx context.Context, nsID int64, f CallFilter) ([]CallRecord, *CallCursor, error) {
	limit := f.Limit
	if limit <= 0 || limit > MaxCallsListed {
		limit = MaxCallsListed
	}
	// Each condition is in the statement only when it is asked for, so the
	// database sees the position a page starts at as a plain comparison on
	// the index's own columns and begins reading there.
	//
	// The namespace is the calls' own column: a call belongs to the
	// namespace whose connection it went through, and stays there when the
	// connection is removed.
	where := `k.namespace_id = $1`
	args := []any{nsID}
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	switch f.Outcome {
	case OutcomeOK, OutcomeToolError, OutcomeFailed, OutcomeDrafted:
		where += ` AND k.outcome = ` + arg(f.Outcome)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		where += ` AND k.tool ILIKE ` + arg("%"+likeEscape(q)+"%")
	}
	if by := strings.ToLower(strings.TrimSpace(f.By)); by != "" {
		// The person is found first, so that the calls are read from the
		// index calls_by, which is in this order for one person.
		where += ` AND k.user_id = (SELECT id FROM toolrack.users WHERE username = ` + arg(by) + `)`
	}
	if f.After != nil {
		where += ` AND (k.called_at, k.id) < (` + arg(f.After.At) + `, ` + arg(f.After.ID) + `)`
	}
	rows, err := s.pool.Query(ctx, `SELECT k.id, k.called_at, k.tool, COALESCE(c.name, ''), u.username,
			COALESCE(t.name, cs.name, ''),
			CASE WHEN t.id IS NOT NULL THEN 'token' WHEN cs.id IS NOT NULL THEN 'cli' ELSE '' END,
			k.outcome, k.duration_ms, COALESCE(r.name, ''), COALESCE(k.draft_id, 0), k.raised, k.lent
		FROM toolrack.calls k
		LEFT JOIN toolrack.racks r ON r.id = k.rack_id
		JOIN toolrack.users u ON u.id = k.user_id
		LEFT JOIN toolrack.connections c ON c.id = k.connection_id
		LEFT JOIN toolrack.tokens t ON t.id = k.token_id
		LEFT JOIN toolrack.cli_sessions cs ON cs.id = k.cli_session_id
		WHERE `+where+`
		ORDER BY k.called_at DESC, k.id DESC
		LIMIT `+arg(limit+1), args...)
	if err != nil {
		return nil, nil, fmt.Errorf("gateway: list the calls of namespace %d: %w", nsID, err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (CallRecord, error) {
		var r CallRecord
		var ms int64
		err := row.Scan(&r.ID, &r.At, &r.Tool, &r.Connection, &r.Username, &r.Credential, &r.CredentialKind, &r.Outcome, &ms, &r.Rack, &r.DraftID, &r.Raised, &r.Lent)
		r.Duration = time.Duration(ms) * time.Millisecond
		return r, err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("gateway: list the calls of namespace %d: %w", nsID, err)
	}
	if len(out) <= limit {
		return out, nil, nil
	}
	// One more than a page was read to learn that there is a next one.
	out = out[:limit]
	last := out[limit-1]
	return out, &CallCursor{At: last.At, ID: last.ID}, nil
}
