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
const selectRacks = `SELECT r.id, r.namespace_id, r.name, r.created_at,
		(SELECT count(*) FROM toolrack.rack_tools rt
			JOIN toolrack.tools t ON t.id = rt.tool_id
			JOIN toolrack.connections c ON c.id = t.connection_id
			WHERE rt.rack_id = r.id AND ` + sqlOffered + `),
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
