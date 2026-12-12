package auth

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
)

// The policies of a shared namespace: who is given which of its racks. A
// policy names a rack and never a tool. Those who run a namespace use
// every rack of it; a member is served the racks a policy gives them, by
// name, as one of a group or with everybody, and no other.

// ErrGrantee means what a rack was to be given to is not one thing.
const ErrGrantee = UserError("Give a rack to all members, to one group, or to one member.")

// Grantee is who a rack is given to: every member of the namespace, one of
// its groups by name, or one of its members by username. Exactly one is
// set.
type Grantee struct {
	Everyone bool
	Group    string
	Member   string
}

func (g Grantee) valid() bool {
	n := 0
	for _, set := range []bool{g.Everyone, g.Group != "", g.Member != ""} {
		if set {
			n++
		}
	}
	return n == 1
}

// Policy is who one rack of a shared namespace is given to.
type Policy struct {
	// Rack is the rack's name.
	Rack string
	// Everyone is true when every member of the namespace is given it.
	Everyone bool
	// Groups and Members are the groups and the members it is given to
	// by name, in order.
	Groups  []string
	Members []string
}

// Policies lists who each rack of a shared namespace is given to: the
// default rack first, then the others by name. A rack given to nobody is
// listed too.
func (s *Service) Policies(ctx context.Context, nsID int64) ([]Policy, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.name,
			EXISTS (SELECT 1 FROM toolrack.rack_grants g WHERE g.rack_id = r.id AND g.everyone),
			COALESCE((SELECT json_agg(ng.name ORDER BY ng.name)
				FROM toolrack.rack_grants g JOIN toolrack.namespace_groups ng ON ng.id = g.group_id
				WHERE g.rack_id = r.id), '[]'::json),
			COALESCE((SELECT json_agg(u.username ORDER BY u.username)
				FROM toolrack.rack_grants g JOIN toolrack.users u ON u.id = g.user_id
				WHERE g.rack_id = r.id), '[]'::json)
		FROM toolrack.racks r WHERE r.namespace_id = $1
		ORDER BY r.name <> '`+DefaultRack+`', r.name`, nsID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Policy, error) {
		var p Policy
		var groups, members []byte
		if err := row.Scan(&p.Rack, &p.Everyone, &groups, &members); err != nil {
			return Policy{}, err
		}
		if err := json.Unmarshal(groups, &p.Groups); err != nil {
			return Policy{}, err
		}
		return p, json.Unmarshal(members, &p.Members)
	})
}

// Grant gives a rack of a shared namespace to all its members, to one of
// its groups, or to one of its members. Given twice, it is given once.
func (s *Service) Grant(ctx context.Context, nsID int64, rack string, to Grantee) error {
	if !to.valid() {
		return ErrGrantee
	}
	var isRack, isGroup, isMember bool
	err := s.pool.QueryRow(ctx, `WITH r AS (SELECT id FROM toolrack.racks WHERE namespace_id = $1 AND name = $2),
		g AS (SELECT id FROM toolrack.namespace_groups WHERE namespace_id = $1 AND name = $3),
		m AS (SELECT nm.user_id FROM toolrack.namespace_members nm JOIN toolrack.users u ON u.id = nm.user_id
			WHERE nm.namespace_id = $1 AND u.username = $4),
		put AS (INSERT INTO toolrack.rack_grants (namespace_id, rack_id, everyone, group_id, user_id, created_at)
			SELECT $1, r.id, $5, (SELECT id FROM g), (SELECT user_id FROM m), $6 FROM r
			WHERE $5 OR EXISTS (SELECT 1 FROM g) OR EXISTS (SELECT 1 FROM m)
			ON CONFLICT DO NOTHING)
		SELECT EXISTS (SELECT 1 FROM r), EXISTS (SELECT 1 FROM g), EXISTS (SELECT 1 FROM m)`,
		nsID, rack, to.Group, to.Member, to.Everyone, s.clock.Now()).Scan(&isRack, &isGroup, &isMember)
	switch {
	case err != nil:
		return err
	case !isRack, to.Group != "" && !isGroup:
		return ErrNotFound
	case to.Member != "" && !isMember:
		return ErrNotMember
	}
	s.log.Info("rack given", "namespace_id", nsID, "everyone", to.Everyone)
	return nil
}

// Revoke takes back what Grant gave. Somebody given the rack another way,
// with a group or with everybody, keeps it.
func (s *Service) Revoke(ctx context.Context, nsID int64, rack string, from Grantee) error {
	if !from.valid() {
		return ErrGrantee
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM toolrack.rack_grants g USING toolrack.racks r
		WHERE r.id = g.rack_id AND r.namespace_id = $1 AND r.name = $2 AND (
			($5 AND g.everyone)
			OR g.group_id = (SELECT id FROM toolrack.namespace_groups WHERE namespace_id = $1 AND name = $3)
			OR g.user_id = (SELECT id FROM toolrack.users WHERE username = $4))`,
		nsID, rack, from.Group, from.Member, from.Everyone)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	s.log.Info("rack taken back", "namespace_id", nsID, "everyone", from.Everyone)
	return nil
}
