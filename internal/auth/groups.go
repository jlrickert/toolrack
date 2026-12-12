package auth

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// The groups of a shared namespace: named sets of its members. A group
// decides nothing by itself. It is there to be named where a rack is
// given.

// maxGroups is how many groups a shared namespace may have.
const maxGroups = 100

// Errors of groups.
const (
	// ErrInvalidGroup means a group's name does not fit the rule.
	ErrInvalidGroup = UserError("A group's name is 1 to 63 lower-case letters, digits, dots, hyphens, or underscores, and starts with a letter or digit.")
	// ErrGroupTaken means the namespace has a group with that name.
	ErrGroupTaken = UserError("This namespace already has a group with that name.")
	// ErrTooManyGroups means the namespace has as many groups as it may.
	ErrTooManyGroups = UserError("This namespace has as many groups as it may. Remove one first.")
	// ErrNotMember refuses putting somebody in a group who is not in its
	// namespace. Those who run a namespace see who is in it, so this says
	// nothing new.
	ErrNotMember = UserError("Only a member of this namespace can be in one of its groups.")
)

// Group is a named set of a shared namespace's members.
type Group struct {
	ID   int64
	Name string
	// Members are the usernames of who is in it, in order.
	Members   []string
	CreatedAt time.Time
}

// Groups lists a shared namespace's groups by name, each with who is in
// it.
func (s *Service) Groups(ctx context.Context, nsID int64) ([]Group, error) {
	rows, err := s.pool.Query(ctx, `SELECT g.id, g.name, g.created_at,
			COALESCE((SELECT json_agg(u.username ORDER BY u.username)
				FROM toolrack.namespace_group_members gm JOIN toolrack.users u ON u.id = gm.user_id
				WHERE gm.group_id = g.id), '[]'::json)
		FROM toolrack.namespace_groups g WHERE g.namespace_id = $1 ORDER BY g.name`, nsID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Group, error) {
		var g Group
		var members []byte
		if err := row.Scan(&g.ID, &g.Name, &g.CreatedAt, &members); err != nil {
			return Group{}, err
		}
		return g, json.Unmarshal(members, &g.Members)
	})
}

// AddGroup makes a group in a shared namespace, with nobody in it. Its
// name follows the rule for usernames and is one of a kind there.
func (s *Service) AddGroup(ctx context.Context, nsID int64, name string) (Group, error) {
	name, ok := NormalizeUsername(name)
	if !ok {
		return Group{}, ErrInvalidGroup
	}
	g := Group{Name: name, Members: []string{}, CreatedAt: s.clock.Now()}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The namespace's row is locked so that its groups are counted
		// once at a time.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM toolrack.namespaces WHERE id = $1 FOR UPDATE`, nsID); err != nil {
			return err
		}
		var taken bool
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*), COALESCE(bool_or(name = $2), false)
			FROM toolrack.namespace_groups WHERE namespace_id = $1`, nsID, name).Scan(&count, &taken); err != nil {
			return err
		}
		switch {
		case taken:
			return ErrGroupTaken
		case count >= maxGroups:
			return ErrTooManyGroups
		}
		return tx.QueryRow(ctx, `INSERT INTO toolrack.namespace_groups (namespace_id, name, created_at)
			VALUES ($1, $2, $3) RETURNING id`, nsID, name, g.CreatedAt).Scan(&g.ID)
	})
	if err != nil {
		return Group{}, err
	}
	s.log.Info("group made", "namespace_id", nsID, "group_id", g.ID)
	return g, nil
}

// RemoveGroup removes a group of a shared namespace. Nobody leaves the
// namespace by it.
func (s *Service) RemoveGroup(ctx context.Context, nsID int64, name string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM toolrack.namespace_groups WHERE namespace_id = $1 AND name = $2`, nsID, name)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	s.log.Info("group removed", "namespace_id", nsID)
	return nil
}

// AddToGroup puts a member of a shared namespace in one of its groups.
// Somebody who is in it already stays in it.
func (s *Service) AddToGroup(ctx context.Context, nsID int64, group, username string) error {
	var isGroup, isMember bool
	err := s.pool.QueryRow(ctx, `WITH g AS (SELECT id FROM toolrack.namespace_groups WHERE namespace_id = $1 AND name = $2),
		m AS (SELECT nm.user_id FROM toolrack.namespace_members nm JOIN toolrack.users u ON u.id = nm.user_id
			WHERE nm.namespace_id = $1 AND u.username = $3),
		put AS (INSERT INTO toolrack.namespace_group_members (group_id, namespace_id, user_id, added_at)
			SELECT g.id, $1, m.user_id, $4 FROM g, m ON CONFLICT DO NOTHING)
		SELECT EXISTS (SELECT 1 FROM g), EXISTS (SELECT 1 FROM m)`, nsID, group, username, s.clock.Now()).Scan(&isGroup, &isMember)
	switch {
	case err != nil:
		return err
	case !isGroup:
		return ErrNotFound
	case !isMember:
		return ErrNotMember
	}
	return nil
}

// RemoveFromGroup takes a member out of a group of a shared namespace.
// They stay in the namespace.
func (s *Service) RemoveFromGroup(ctx context.Context, nsID int64, group, username string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM toolrack.namespace_group_members gm
		USING toolrack.namespace_groups g, toolrack.users u
		WHERE g.id = gm.group_id AND u.id = gm.user_id AND g.namespace_id = $1 AND g.name = $2 AND u.username = $3`, nsID, group, username)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
