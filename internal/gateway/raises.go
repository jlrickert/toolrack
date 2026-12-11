package gateway

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// How long a raise lasts: DefaultRaise when nothing says, and never less
// than MinRaise or more than MaxRaise. A person who wants longer sets the
// tool's mode, which is the lasting way to say it.
const (
	DefaultRaise = 30 * time.Minute
	MinRaise     = time.Minute
	MaxRaise     = 8 * time.Hour
	// MaxRaised is how many tools one request may raise.
	MaxRaised = 50
)

// Raise is a tool whose calls run at once in a rack until a time, where
// they would have needed a draft.
type Raise struct {
	ToolID, ConnectionID int64
	// Connection and Tool name the tool, and FullName is the name an agent
	// knows it by.
	Connection, Tool, FullName string
	Until                      time.Time
	// GrantedBy is the username of who granted it, or empty once that
	// person is gone.
	GrantedBy string
}

// Raised reports whether a call to the tool at now runs because of a raise:
// one is live in the rack the tool was read for, and the tool is draft or
// custom there. A raise turns nothing on: a tool that is off, or held, is
// not offered and so is never asked.
func (t Tool) Raised(now time.Time) bool {
	return t.RaisedUntil != nil && t.RaisedUntil.After(now) && (t.Mode == ModeDraft || t.Mode == ModeCustom)
}

// Raise makes calls to the named tools run at once in a rack of the
// namespace nsID for d, and returns the rack's live raises. names are the
// names an agent knows the tools by. rackID zero is the default rack, and d
// zero is DefaultRaise. userID is who granted it.
//
// Only a tool that is offered in the rack as draft or custom can be raised.
// One that is raised already is given the new time. Nothing is raised
// unless every name can be.
func (s *Service) Raise(ctx context.Context, nsID, rackID, userID int64, names []string, d time.Duration) ([]Raise, error) {
	if d == 0 {
		d = DefaultRaise
	}
	if d < MinRaise || d > MaxRaise {
		return nil, UserError("A raise lasts from one minute to 8 hours. For longer, set the tool's mode to direct.")
	}
	names = slices.Compact(slices.Sorted(slices.Values(names)))
	if len(names) == 0 {
		return nil, UserError("Name the tools to raise.")
	}
	if len(names) > MaxRaised {
		return nil, UserError(fmt.Sprintf("At most %d tools are raised at once.", MaxRaised))
	}
	fail := func(err error) ([]Raise, error) {
		return nil, fmt.Errorf("gateway: raise tools in rack %d: %w", rackID, err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, selectTools(2)+`WHERE `+canUse+` AND (c.name || '`+separator+`' || t.name) = ANY($3) FOR SHARE OF t`, nsID, rackID, names)
	if err != nil {
		return fail(err)
	}
	found, err := pgx.CollectRows(rows, scanTool)
	if err != nil {
		return fail(err)
	}
	ids := make([]int64, 0, len(found))
	for _, name := range names {
		at := slices.IndexFunc(found, func(t Tool) bool { return t.FullName == name })
		switch {
		case at < 0 || !found[at].Offered():
			return nil, UserError(fmt.Sprintf("%s is not offered in this rack. A raise makes a draft tool run at once; it does not turn a tool on.", name))
		case found[at].Mode == ModeDirect:
			return nil, UserError(fmt.Sprintf("%s runs at once in this rack already.", name))
		}
		ids = append(ids, found[at].ID)
	}
	now := s.clock.Now()
	if _, err := tx.Exec(ctx, `INSERT INTO toolrack.raises (rack_id, tool_id, until, granted_by, created_at)
		SELECT `+rackOf("$2")+`, id, $4, $5, $6 FROM unnest($3::bigint[]) AS id
		ON CONFLICT (rack_id, tool_id) DO UPDATE SET until = EXCLUDED.until, granted_by = EXCLUDED.granted_by, created_at = EXCLUDED.created_at`,
		nsID, rackID, ids, now.Add(d), userID, now); err != nil {
		return fail(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(err)
	}
	return s.Raises(ctx, nsID, rackID)
}

// Raises lists the raises that are live in a rack of the namespace nsID,
// by tool. rackID zero is the default rack.
func (s *Service) Raises(ctx context.Context, nsID, rackID int64) ([]Raise, error) {
	rows, err := s.pool.Query(ctx, `SELECT ra.tool_id, t.connection_id, c.name, t.name, ra.until, COALESCE(u.username, '')
		FROM toolrack.raises ra
		JOIN toolrack.tools t ON t.id = ra.tool_id
		JOIN toolrack.connections c ON c.id = t.connection_id
		LEFT JOIN toolrack.users u ON u.id = ra.granted_by
		WHERE c.namespace_id = $1 AND ra.rack_id = `+rackOf("$2")+` AND ra.until > $3
		ORDER BY c.name, t.name`, nsID, rackID, s.clock.Now())
	if err != nil {
		return nil, fmt.Errorf("gateway: list the raises of rack %d: %w", rackID, err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Raise, error) {
		var r Raise
		err := row.Scan(&r.ToolID, &r.ConnectionID, &r.Connection, &r.Tool, &r.Until, &r.GrantedBy)
		r.FullName = r.Connection + separator + r.Tool
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("gateway: list the raises of rack %d: %w", rackID, err)
	}
	return out, nil
}

// EndRaises ends the raises of the named tools in a rack of the namespace
// nsID, or every raise there when names is nil, and returns how many it
// ended. A tool that is not raised is no error: it is as asked.
func (s *Service) EndRaises(ctx context.Context, nsID, rackID int64, names []string) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM toolrack.raises ra USING toolrack.tools t, toolrack.connections c
		WHERE t.id = ra.tool_id AND c.id = t.connection_id AND c.namespace_id = $1 AND ra.rack_id = `+rackOf("$2")+`
		AND ($3::text[] IS NULL OR (c.name || '`+separator+`' || t.name) = ANY($3))`, nsID, rackID, names)
	if err != nil {
		return 0, fmt.Errorf("gateway: end raises in rack %d: %w", rackID, err)
	}
	return tag.RowsAffected(), nil
}

// pruneRaises removes the raises that have ended. Nothing waits on it: a
// raise ends when its time passes, whether or not its row is still there.
func (s *Service) pruneRaises(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, pruneTimeout)
	defer cancel()
	tag, err := s.pool.Exec(ctx, `DELETE FROM toolrack.raises WHERE until <= $1`, s.clock.Now())
	if err != nil {
		return 0, fmt.Errorf("gateway: remove ended raises: %w", err)
	}
	return tag.RowsAffected(), nil
}
