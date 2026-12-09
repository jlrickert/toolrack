package gateway

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// A person's decisions about their tools: which agents may call, and
// whether a definition that changed is acceptable. Each decision names the
// definition the person was looking at, by its hash, and is refused when
// the definition has changed since.

// Seen names a tool and the definition its owner was looking at when they
// decided something about it.
type Seen struct {
	ToolID int64
	Hash   string
}

// ModeChange is a decision to give a tool a mode.
type ModeChange struct {
	Seen
	// Mode is ModeHidden or ModeDirect.
	Mode string
}

// setMode gives a tool a mode. Hiding a tool also settles its definition: a
// hidden tool takes a new one as it comes.
var setMode = `UPDATE toolrack.tools t SET mode = $2, ` + acceptSQL("t.", `$2 = '`+ModeHidden+`'`) + ` WHERE t.id = $1`

// SetModes sets the mode of several of one connection's tools. A tool whose
// definition is no longer the one its owner was looking at is left as it
// was; stale counts those.
func (s *Service) SetModes(ctx context.Context, userID, connectionID int64, changes []ModeChange) (changed, stale int, err error) {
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
		err := tx.QueryRow(ctx, `SELECT t.hash, t.mode`+fromTools+`
			WHERE `+canUse+` AND c.id = $2 AND t.id = $3 FOR UPDATE OF t`, userID, connectionID, m.ToolID).Scan(&current, &mode)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, 0, ErrNotFound
		}
		if err != nil {
			return fail(err)
		}
		switch {
		case mode == m.Mode:
		case current != m.Hash:
			stale++
		default:
			if _, err := tx.Exec(ctx, setMode, m.ToolID, m.Mode); err != nil {
				return fail(err)
			}
			changed++
		}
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
func (s *Service) Accept(ctx context.Context, userID, connectionID int64, seen Seen) error {
	tag, err := s.pool.Exec(ctx, acceptTool, userID, connectionID, seen.ToolID, seen.Hash)
	if err != nil {
		return fmt.Errorf("gateway: accept tool %d: %w", seen.ToolID, err)
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	// Nothing changed: the tool is not theirs, or it is no longer what
	// they saw.
	if _, err := s.oneTool(ctx, selectTools+`WHERE `+canUse+` AND c.id = $2 AND t.id = $3`, userID, connectionID, seen.ToolID); err != nil {
		return err
	}
	return errStale
}
