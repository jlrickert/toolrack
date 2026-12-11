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

// ModeChange is a decision to give a tool a setting in a rack.
type ModeChange struct {
	Seen
	// Mode is ModeOff or ModeDirect, or ModeInherit to take the tool's own
	// setting away, so that it follows its connection's starting mode.
	Mode string
}

// settable reports whether mode is a setting a tool can be given.
func settable(mode string) bool {
	return mode == ModeOff || mode == ModeDirect || mode == ModeDraft || mode == ModeInherit
}

// The statements that give a tool a setting of its own in a rack, and take
// it away. A rack a tool is set in includes the tool's connection: setting
// a tool in a rack that did not have its connection includes it, with
// every other tool off.
var (
	setTool = `INSERT INTO toolrack.rack_tools (rack_id, tool_id, mode) VALUES ($1, $2, $3)
		ON CONFLICT (rack_id, tool_id) DO UPDATE SET mode = EXCLUDED.mode`
	unsetTool    = `DELETE FROM toolrack.rack_tools WHERE rack_id = $1 AND tool_id = $2`
	includeQuiet = `INSERT INTO toolrack.rack_connections (rack_id, connection_id, mode, set_at)
		VALUES ($1, $2, '` + ModeOff + `', $3) ON CONFLICT DO NOTHING`
)

// SetModes gives several of one connection's tools a setting in a rack.
// rackID zero is the default rack; a rack that is not the namespace's is
// ErrNotFound. A tool whose definition is no longer the one its owner was
// looking at is left as it was; stale counts those. A tool that ends up off
// in every rack takes its newest definition.
func (s *Service) SetModes(ctx context.Context, nsID, connectionID, rackID int64, changes []ModeChange) (changed, stale int, err error) {
	for _, m := range changes {
		if !settable(m.Mode) {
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
	included := false
	for _, m := range changes {
		var current, own string
		var rack *int64
		var in bool
		err := tx.QueryRow(ctx, `SELECT t.hash, COALESCE(rt.mode, '`+ModeInherit+`'), `+rackSQL(4)+`, rc.rack_id IS NOT NULL`+fromTools(4)+`
			WHERE `+canUse+` AND c.id = $2 AND t.id = $3 FOR UPDATE OF t`, nsID, connectionID, m.ToolID, rackID).Scan(&current, &own, &rack, &in)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && rack == nil) {
			return 0, 0, ErrNotFound
		}
		if err != nil {
			return fail(err)
		}
		switch {
		case own == m.Mode:
			continue
		case current != m.Hash:
			stale++
			continue
		case m.Mode == ModeInherit:
			if _, err := tx.Exec(ctx, unsetTool, *rack, m.ToolID); err != nil {
				return fail(err)
			}
		default:
			if !in && !included {
				if _, err := tx.Exec(ctx, includeQuiet, *rack, connectionID, s.clock.Now()); err != nil {
					return fail(err)
				}
				included = true
			}
			if _, err := tx.Exec(ctx, setTool, *rack, m.ToolID, m.Mode); err != nil {
				return fail(err)
			}
		}
		changed++
	}
	if changed > 0 {
		if _, err := tx.Exec(ctx, settleTools, connectionID); err != nil {
			return fail(err)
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
