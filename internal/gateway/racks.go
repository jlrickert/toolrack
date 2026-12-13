package gateway

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// DefaultRack is the name of the rack every namespace starts with. It is
// the rack an agent is served when nothing names another, and it cannot be
// removed.
const DefaultRack = "default"

// Rack is a named set of a namespace's tools, each with a mode. An agent is
// served one rack: a tool that is not in it does not exist for that agent.
type Rack struct {
	ID          int64
	NamespaceID int64
	Name        string
	CreatedAt   time.Time
	// Tools counts the tools an agent served the rack sees (Tool.Offered),
	// and Tokens the live access tokens made for it.
	Tools, Tokens int
}

// selectRacks reads racks, aliased r, of the namespace $1, with what each
// offers and the tokens that name it counted at time $2.
var selectRacks = `SELECT r.id, r.namespace_id, r.name, r.created_at,
		(SELECT count(*) FROM toolrack.rack_connections rc
			JOIN toolrack.connections c ON c.id = rc.connection_id
			JOIN toolrack.tools t ON ` + toolsOf + `
			LEFT JOIN toolrack.rack_tools rt ON rt.tool_id = t.id AND rt.rack_id = r.id
			WHERE rc.rack_id = r.id AND ` + sqlOffered + `),
		(SELECT count(*) FROM toolrack.tokens k
			WHERE k.rack_id = r.id AND k.revoked_at IS NULL AND (k.expires_at IS NULL OR k.expires_at > $2))
	FROM toolrack.racks r WHERE r.namespace_id = $1`

func scanRack(row pgx.CollectableRow) (Rack, error) {
	var r Rack
	err := row.Scan(&r.ID, &r.NamespaceID, &r.Name, &r.CreatedAt, &r.Tools, &r.Tokens)
	return r, err
}

// Racks lists a namespace's racks: the default first, then the others by
// name.
func (s *Service) Racks(ctx context.Context, nsID int64) ([]Rack, error) {
	rows, err := s.pool.Query(ctx, selectRacks+` ORDER BY r.name <> '`+DefaultRack+`', r.name`, nsID, s.clock.Now())
	if err != nil {
		return nil, fmt.Errorf("gateway: list the racks of namespace %d: %w", nsID, err)
	}
	out, err := pgx.CollectRows(rows, scanRack)
	if err != nil {
		return nil, fmt.Errorf("gateway: list the racks of namespace %d: %w", nsID, err)
	}
	return out, nil
}

// RacksOf names the racks of several namespaces, by namespace: each one's
// default first, then the others by name. It counts nothing, so only ID,
// NamespaceID and Name are set.
func (s *Service) RacksOf(ctx context.Context, nsIDs []int64) (map[int64][]Rack, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.id, r.namespace_id, r.name FROM toolrack.racks r
		WHERE r.namespace_id = ANY($1) ORDER BY r.name <> '`+DefaultRack+`', r.name`, nsIDs)
	if err != nil {
		return nil, fmt.Errorf("gateway: name the racks of namespaces: %w", err)
	}
	out := map[int64][]Rack{}
	var r Rack
	if _, err := pgx.ForEachRow(rows, []any{&r.ID, &r.NamespaceID, &r.Name}, func() error {
		out[r.NamespaceID] = append(out[r.NamespaceID], r)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("gateway: name the racks of namespaces: %w", err)
	}
	return out, nil
}

// Rack returns the rack a namespace knows by name, or ErrNotFound.
func (s *Service) Rack(ctx context.Context, nsID int64, name string) (Rack, error) {
	rows, err := s.pool.Query(ctx, selectRacks+` AND r.name = $3`, nsID, s.clock.Now(), name)
	if err != nil {
		return Rack{}, fmt.Errorf("gateway: read the rack %q: %w", name, err)
	}
	r, err := pgx.CollectExactlyOneRow(rows, scanRack)
	if errors.Is(err, pgx.ErrNoRows) {
		return Rack{}, ErrNotFound
	}
	if err != nil {
		return Rack{}, fmt.Errorf("gateway: read the rack %q: %w", name, err)
	}
	return r, nil
}

// checkRackName reports whether name can be a rack's name. The rule is a
// connection's.
func checkRackName(name string) error {
	if !connectionName.MatchString(name) || len(name) > maxNameLen {
		return UserError(fmt.Sprintf("A rack's name is lower-case letters and digits, in groups joined by single hyphens, at most %d characters.", maxNameLen))
	}
	return nil
}

// CreateRack adds an empty rack to a namespace.
func (s *Service) CreateRack(ctx context.Context, nsID int64, name string) (Rack, error) {
	name = strings.TrimSpace(name)
	if err := checkRackName(name); err != nil {
		return Rack{}, err
	}
	// The count and the insert are one statement, so the limit holds under
	// concurrent requests.
	tag, err := s.pool.Exec(ctx, `INSERT INTO toolrack.racks (namespace_id, name, created_at)
		SELECT $1, $2, $3 WHERE (SELECT count(*) FROM toolrack.racks WHERE namespace_id = $1) < $4`,
		nsID, name, s.clock.Now(), MaxRacks)
	if isUnique(err) {
		return Rack{}, UserError("You already have a rack with that name. Choose another.")
	}
	if err != nil {
		return Rack{}, fmt.Errorf("gateway: add the rack %q: %w", name, err)
	}
	if tag.RowsAffected() == 0 {
		return Rack{}, UserError(fmt.Sprintf("You have %d racks, which is the most one namespace can have. Remove one first.", MaxRacks))
	}
	return s.Rack(ctx, nsID, name)
}

// errDefaultRack refuses to remove the rack every namespace has.
const errDefaultRack = UserError("The default rack cannot be removed. It is what an agent is served when nothing names another.")

// RemoveRack deletes one of a namespace's racks and ends every access
// token made for it, together: a token never outlives its rack to be
// served another. The tools stay with their connections.
func (s *Service) RemoveRack(ctx context.Context, nsID int64, name string) error {
	if name == DefaultRack {
		return errDefaultRack
	}
	var revoked int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var id int64
		err := tx.QueryRow(ctx, `SELECT id FROM toolrack.racks WHERE namespace_id = $1 AND name = $2 FOR UPDATE`, nsID, name).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE toolrack.tokens SET revoked_at = $2 WHERE rack_id = $1 AND revoked_at IS NULL`, id, s.clock.Now())
		if err != nil {
			return err
		}
		revoked = tag.RowsAffected()
		_, err = tx.Exec(ctx, `DELETE FROM toolrack.racks WHERE id = $1`, id)
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("gateway: remove the rack %q: %w", name, err)
	}
	s.log.Info("rack removed", "namespace_id", nsID, "rack", name, "tokens_revoked", revoked)
	return nil
}

// ConnectionsInRack lists a namespace's connections by name, with the
// tools each offers counted for one rack.
func (s *Service) ConnectionsInRack(ctx context.Context, nsID, rackID int64) ([]Connection, error) {
	rows, err := s.pool.Query(ctx, selectConnections+` WHERE `+canUse+` ORDER BY c.name`, nsID, rackID)
	if err != nil {
		return nil, fmt.Errorf("gateway: list connections: %w", err)
	}
	out, err := pgx.CollectRows(rows, scanConnection)
	if err != nil {
		return nil, fmt.Errorf("gateway: list connections: %w", err)
	}
	return out, nil
}

// startable reports whether mode can be a connection's starting mode in a
// rack.
func startable(mode string) bool { return mode == ModeOff || mode == ModeDirect || mode == ModeDraft }

// IncludeConnection puts one of a namespace's connections in a rack, with
// the mode every tool of it has there until the tool is given its own. For
// a connection already in the rack it sets that mode again, which is also
// how its owner takes in the tools the server added since: they follow the
// starting mode from now on. rackID zero is the default rack. A rack or a
// connection that is not the namespace's is ErrNotFound.
func (s *Service) IncludeConnection(ctx context.Context, nsID, rackID, connectionID int64, mode string) error {
	if !startable(mode) {
		return UserError("Choose a starting mode for the connection.")
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO toolrack.rack_connections (rack_id, connection_id, mode, set_at)
			SELECT `+rackSQL(3)+`, c.id, $4, $5 FROM toolrack.connections c
			WHERE `+canUse+` AND c.id = $2 AND `+rackSQL(3)+` IS NOT NULL
			ON CONFLICT (rack_id, connection_id) DO UPDATE SET mode = EXCLUDED.mode, set_at = EXCLUDED.set_at`,
			nsID, connectionID, rackID, mode, s.clock.Now())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		_, err = tx.Exec(ctx, settleTools, connectionID)
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("gateway: include connection %d in a rack: %w", connectionID, err)
	}
	return nil
}

// ExcludeConnection takes a connection out of a rack, with the settings
// its tools had there: none of them exists any more for an agent served
// the rack. ErrNotFound is for a rack or a connection that is not the
// namespace's, and for a connection the rack does not include.
func (s *Service) ExcludeConnection(ctx context.Context, nsID, rackID, connectionID int64) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var rack int64
		err := tx.QueryRow(ctx, `DELETE FROM toolrack.rack_connections rc USING toolrack.connections c
			WHERE c.id = rc.connection_id AND `+canUse+` AND c.id = $2 AND rc.rack_id = `+rackSQL(3)+`
			RETURNING rc.rack_id`, nsID, connectionID, rackID).Scan(&rack)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM toolrack.rack_tools rt USING toolrack.tools t
			WHERE t.id = rt.tool_id AND t.connection_id = `+sourceID("$1")+` AND rt.rack_id = $2`, connectionID, rack); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, settleTools, connectionID)
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("gateway: take connection %d out of a rack: %w", connectionID, err)
	}
	return nil
}

// RacksIncluding returns the racks that include one of a namespace's
// connections, by id, each with the connection's starting mode there.
func (s *Service) RacksIncluding(ctx context.Context, nsID, connectionID int64) (map[int64]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT rc.rack_id, rc.mode FROM toolrack.rack_connections rc
		JOIN toolrack.connections c ON c.id = rc.connection_id WHERE `+canUse+` AND c.id = $2`, nsID, connectionID)
	if err != nil {
		return nil, fmt.Errorf("gateway: list the racks of connection %d: %w", connectionID, err)
	}
	out := map[int64]string{}
	var rack int64
	var mode string
	if _, err := pgx.ForEachRow(rows, []any{&rack, &mode}, func() error {
		out[rack] = mode
		return nil
	}); err != nil {
		return nil, fmt.Errorf("gateway: list the racks of connection %d: %w", connectionID, err)
	}
	return out, nil
}
