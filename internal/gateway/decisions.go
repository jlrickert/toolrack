package gateway

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/jlrickert/toolrack/internal/shape"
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
	// Mode is ModeOff, ModeDirect, ModeDraft or ModeCustom, or ModeInherit
	// to take the tool's own setting away, so that it follows its
	// connection's starting mode.
	Mode string
	// Rule is the rule of a tool set to ModeCustom: an expression on a
	// call's arguments that is true when the call may run at once. It is
	// left out for every other mode.
	Rule string
	// Version names the rule of a tool set to ModeCustom by the number it
	// was submitted under, in place of Rule, or is NewestVersion. Zero
	// means Rule says it.
	Version int
}

// NewestVersion names the rule a tool was last given in a rack, whatever
// its number.
const NewestVersion = -1

// MaxRule bounds the rule of a custom tool, in characters.
const MaxRule = shape.MaxRule

// settable reports whether mode is a setting a tool can be given.
func settable(mode string) bool {
	return mode == ModeOff || mode == ModeDirect || mode == ModeDraft || mode == ModeCustom || mode == ModeInherit
}

// The statements that give a tool a setting of its own in a rack, and take
// it away. A rack a tool is set in includes the tool's connection: setting
// a tool in a rack that did not have its connection includes it, with
// every other tool off.
var (
	// A tool whose own setting changes loses its raise: its person has
	// decided again.
	setTool = `WITH lowered AS (DELETE FROM toolrack.raises WHERE rack_id = $1 AND tool_id = $2)
		INSERT INTO toolrack.rack_tools (rack_id, tool_id, mode, rule, rule_n) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (rack_id, tool_id) DO UPDATE SET mode = EXCLUDED.mode, rule = EXCLUDED.rule, rule_n = EXCLUDED.rule_n`
	unsetTool = `WITH lowered AS (DELETE FROM toolrack.raises WHERE rack_id = $1 AND tool_id = $2)
		DELETE FROM toolrack.rack_tools WHERE rack_id = $1 AND tool_id = $2`
	includeQuiet = `INSERT INTO toolrack.rack_connections (rack_id, connection_id, mode, set_at)
		VALUES ($1, $2, '` + ModeOff + `', $3) ON CONFLICT DO NOTHING`
)

// SetModes gives several of one connection's tools a setting in a rack.
// rackID zero is the default rack; a rack that is not the namespace's is
// ErrNotFound. A tool whose definition is no longer the one its owner was
// looking at is left as it was; stale counts those. A tool that ends up off
// in every rack takes its newest definition.
//
// The rule of a tool set to custom is one of the tool's versions in the
// rack: the one Version names, or the one that holds Rule, which is made
// when there is none. userID is who made it, or zero.
func (s *Service) SetModes(ctx context.Context, nsID, connectionID, rackID, userID int64, changes []ModeChange) (changed, stale int, err error) {
	for i, m := range changes {
		if !settable(m.Mode) {
			return 0, 0, UserError("Choose a mode for each tool.")
		}
		// A rule belongs to a custom tool and to no other, and one that
		// cannot be evaluated is not stored.
		if m.Mode != ModeCustom {
			changes[i].Rule, changes[i].Version = "", 0
			continue
		}
		if m.Version > 0 || m.Version == NewestVersion {
			// A version was checked when it was submitted, and is read
			// below, in the transaction that uses it.
			changes[i].Rule = ""
			continue
		}
		if m.Version < 0 {
			return 0, 0, errNoVersion
		}
		changes[i].Rule = strings.TrimSpace(m.Rule)
		if changes[i].Rule == "" {
			return 0, 0, UserError(`A tool set to custom needs a rule: an expression that is true when the call may run at once, such as args.environment == "devel".`)
		}
		if err := s.rules.Check(changes[i].Rule); err != nil {
			var problem shape.Problem
			if errors.As(err, &problem) {
				return 0, 0, UserError(string(problem))
			}
			return 0, 0, fmt.Errorf("gateway: check a rule: %w", err)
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
		var current, own, rule string
		var rack *int64
		var in bool
		err := tx.QueryRow(ctx, `SELECT t.hash, COALESCE(rt.mode, '`+ModeInherit+`'), COALESCE(rt.rule, ''), `+rackSQL(4)+`, rc.rack_id IS NOT NULL`+fromTools(4)+`
			WHERE `+canUse+` AND c.id = $2 AND t.id = $3 FOR UPDATE OF t`, nsID, connectionID, m.ToolID, rackID).Scan(&current, &own, &rule, &rack, &in)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && rack == nil) {
			return 0, 0, ErrNotFound
		}
		if err != nil {
			return fail(err)
		}
		if m.Version != 0 {
			err := tx.QueryRow(ctx, `SELECT n, rule FROM toolrack.rule_versions WHERE rack_id = $1 AND tool_id = $2 AND ($3 = `+strconv.Itoa(NewestVersion)+` OR n = $3)
				ORDER BY n DESC LIMIT 1`, *rack, m.ToolID, m.Version).Scan(&m.Version, &m.Rule)
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, 0, errNoVersion
			}
			if err != nil {
				return fail(err)
			}
		}
		switch {
		case own == m.Mode && rule == m.Rule:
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
			var n *int
			if m.Mode == ModeCustom {
				v, err := versionOf(ctx, tx, *rack, m.ToolID, userID, m.Rule, m.Version, s.clock.Now())
				if err != nil {
					return fail(err)
				}
				n = &v
			}
			if _, err := tx.Exec(ctx, setTool, *rack, m.ToolID, m.Mode, nullText(m.Rule), n); err != nil {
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
	WHERE c.id = t.connection_id AND c.source_id IS NULL AND ` + canUse + ` AND c.id = $2 AND t.id = $3 AND t.hash = $4`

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
	t, err := s.oneTool(ctx, selectTools(4)+`WHERE `+canUse+` AND c.id = $2 AND t.id = $3`, nsID, connectionID, seen.ToolID, int64(0))
	if err != nil {
		return err
	}
	if t.source != t.ConnectionID {
		return errPublishers
	}
	return errStale
}
