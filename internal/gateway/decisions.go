package gateway

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// A person's decisions about their tools: which a rack offers, and
// whether a definition that changed is acceptable. Each decision names the
// definition the person was looking at, by its hash, and is refused when
// the definition has changed since.

// Seen names a tool and the definition its owner was looking at when they
// decided something about it.
type Seen struct {
	ToolID int64
	Hash   string
}

// ModeChange is a decision to give a tool a mode in a rack.
type ModeChange struct {
	Seen
	// Mode is ModeHidden or ModeDirect.
	Mode string
}

// The statements that give a tool a mode in a rack. Putting it in the rack
// writes its row. Hiding it removes the row, and a tool that no other rack
// offers settles its definition in the same statement: it takes a new one
// as it comes. The update does not see the delete beside it, so it leaves
// the rack out by name.
var (
	offerTool = `INSERT INTO toolrack.rack_tools (rack_id, tool_id, mode) VALUES ($1, $2, $3)
		ON CONFLICT (rack_id, tool_id) DO UPDATE SET mode = EXCLUDED.mode`
	hideTool = `WITH gone AS (DELETE FROM toolrack.rack_tools WHERE rack_id = $1 AND tool_id = $2)
		UPDATE toolrack.tools t SET ` + acceptSQL("t.", "") + ` WHERE t.id = $2
			AND NOT EXISTS (SELECT 1 FROM toolrack.rack_tools x WHERE x.tool_id = t.id AND x.rack_id <> $1)`
)

// SetModes sets the mode several of one connection's tools have in a rack.
// rackID zero is the default rack; a rack that is not the namespace's is
// ErrNotFound. A tool whose definition is no longer the one its owner was
// looking at is left as it was; stale counts those.
func (s *Service) SetModes(ctx context.Context, nsID, connectionID, rackID int64, changes []ModeChange) (changed, stale int, err error) {
	for _, m := range changes {
		if m.Mode != ModeHidden && m.Mode != ModeDirect {
			return 0, 0, UserError("Choose a mode for each tool.")
		}
	}
	fail := func(err error) (int, int, error) {
		return 0, 0, fmt.Errorf("gateway: set modes on connection %d: %w", connectionID, err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, m := range changes {
		var current, mode string
		var rack *int64
		err := tx.QueryRow(ctx, `SELECT t.hash, `+sqlMode+`, `+rackSQL(4)+fromTools(4)+`
			WHERE `+canUse+` AND c.id = $2 AND t.id = $3 FOR UPDATE OF t`, nsID, connectionID, m.ToolID, rackID).Scan(&current, &mode, &rack)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && rack == nil) {
			return 0, 0, ErrNotFound
		}
		if err != nil {
			return fail(err)
		}
		switch {
		case mode == m.Mode:
			continue
		case current != m.Hash:
			stale++
			continue
		case m.Mode == ModeHidden:
			if _, err := tx.Exec(ctx, hideTool, *rack, m.ToolID); err != nil {
				return fail(err)
			}
		default:
			if _, err := tx.Exec(ctx, offerTool, *rack, m.ToolID, m.Mode); err != nil {
				return fail(err)
			}
		}
		changed++
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(err)
	}
	return changed, stale, nil
}

// errStale is for a decision about a definition that has changed since.
const errStale = UserError("The tool changed again while you were looking. Read it once more.")

// acceptTool accepts a tool's definition as it is now, for its owner, when
// it is still the one they saw.
var acceptTool = `UPDATE toolrack.tools t SET ` + acceptSQL("t.", "") + `
	FROM toolrack.connections c
	WHERE c.id = t.connection_id AND ` + canUse + ` AND c.id = $2 AND t.id = $3 AND t.hash = $4`

// Accept records that a tool's owner has seen its current definition, so it
// is offered again.
func (s *Service) Accept(ctx context.Context, nsID, connectionID int64, seen Seen) error {
	tag, err := s.pool.Exec(ctx, acceptTool, nsID, connectionID, seen.ToolID, seen.Hash)
	if err != nil {
		return fmt.Errorf("gateway: accept tool %d: %w", seen.ToolID, err)
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	// Nothing changed: the tool is not theirs, or it is no longer what
	// they saw.
	if _, err := s.oneTool(ctx, selectTools(4)+`WHERE `+canUse+` AND c.id = $2 AND t.id = $3`, nsID, connectionID, seen.ToolID, int64(0)); err != nil {
		return err
	}
	return errStale
}
