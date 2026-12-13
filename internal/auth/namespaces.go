package auth

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// A shared namespace is nobody's own: it has members, each with a role.
// Its name comes from the one pool of names that usernames come from.

// The roles of a member of a shared namespace.
const (
	// RoleOwner may do everything an administrator may, and also remove the
	// namespace and make or unmake an owner.
	RoleOwner = "owner"
	// RoleAdministrator manages what the namespace holds.
	RoleAdministrator = "administrator"
	// RoleMember uses what they are given.
	RoleMember = "member"
)

// Errors of shared namespaces.
const (
	// ErrNamespaceTaken means a user or a namespace has the name.
	ErrNamespaceTaken = UserError("That name is already taken.")
	// ErrInvalidNamespace means the name does not fit the rule, which is
	// the rule for usernames.
	ErrInvalidNamespace = UserError("A namespace's name is 1 to 63 lower-case letters, digits, dots, hyphens, or underscores, and starts with a letter or digit.")
	// ErrTooManyNamespaces means the person owns as many shared namespaces
	// as one person may.
	ErrTooManyNamespaces = UserError("You own as many shared namespaces as one person may here. Remove one first, or ask an administrator.")
	// ErrNamespacesClosed means only an administrator of the server makes
	// shared namespaces here.
	ErrNamespacesClosed = UserError("Only an administrator makes shared namespaces here. Ask one for a namespace.")
	// ErrSharingMost refuses a number of namespaces a person outside its
	// bounds.
	ErrSharingMost = UserError("The most shared namespaces one person may own is a number from 1 to 1000.")
)

// Membership is a shared namespace a person is in, and their role there.
type Membership struct {
	NamespaceID int64  `json:"id"`
	Name        string `json:"name"`
	Role        string `json:"role"`
	// Racks are the names of the namespace's racks a plain member is
	// given by its policies: by name, as one of a group, or with
	// everybody. It is empty for those who run the namespace, who use
	// every rack of it.
	Racks []string `json:"racks"`
	// Frozen is true while the namespace is frozen.
	Frozen bool `json:"frozen"`
}

// ErrNamespaceFrozen refuses joining a namespace that is frozen.
const ErrNamespaceFrozen = UserError("This namespace is frozen. Nobody can join it until it is thawed.")

// SharedNamespace is a shared namespace as something outside it may know
// it: what it is called, how many are in it and are invited to it, and
// whether it is frozen. It says nothing of who they are or what it holds.
type SharedNamespace struct {
	ID          int64
	Name        string
	Members     int
	Invitations int
	Frozen      bool
}

const selectShared = `SELECT n.id, n.name,
		(SELECT count(*) FROM toolrack.namespace_members m WHERE m.namespace_id = n.id),
		(SELECT count(*) FROM toolrack.namespace_invitations i WHERE i.namespace_id = n.id),
		n.frozen_at IS NOT NULL
	FROM toolrack.namespaces n WHERE n.kind = 'shared' AND `

func (s *Service) shared(ctx context.Context, where string, arg any) (SharedNamespace, error) {
	var n SharedNamespace
	err := s.pool.QueryRow(ctx, selectShared+where, arg).Scan(&n.ID, &n.Name, &n.Members, &n.Invitations, &n.Frozen)
	if errors.Is(err, pgx.ErrNoRows) {
		return SharedNamespace{}, ErrNotFound
	}
	return n, err
}

// SharedByID returns a shared namespace by its id, or ErrNotFound.
func (s *Service) SharedByID(ctx context.Context, id int64) (SharedNamespace, error) {
	return s.shared(ctx, `n.id = $1`, id)
}

// SharedByName returns a shared namespace by its name, or ErrNotFound.
func (s *Service) SharedByName(ctx context.Context, name string) (SharedNamespace, error) {
	return s.shared(ctx, `n.name = $1`, name)
}

// SetFrozen freezes a shared namespace or thaws it. A person's own
// namespace is never frozen: asked for one, it is ErrNotFound.
func (s *Service) SetFrozen(ctx context.Context, nsID int64, frozen bool) error {
	tag, err := s.pool.Exec(ctx, `UPDATE toolrack.namespaces
		SET frozen_at = CASE WHEN $2 THEN COALESCE(frozen_at, $3) END
		WHERE id = $1 AND kind = 'shared'`, nsID, frozen, s.clock.Now())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	s.log.Info("shared namespace frozen or thawed", "namespace_id", nsID, "frozen", frozen)
	return nil
}

// memberships reads the shared namespaces of the user a query is about, by
// name, as JSON, how many invitations wait for them, and whether people
// publish connections on the server. of is that user's id in the query.
func memberships(of string) string {
	return `COALESCE((SELECT json_agg(json_build_object('id', sn.id, 'name', sn.name, 'role', nm.role,
			'frozen', sn.frozen_at IS NOT NULL,
			'racks', CASE WHEN nm.role = '` + RoleMember + `' THEN (SELECT COALESCE(json_agg(DISTINCT gr.name), '[]'::json)
				FROM toolrack.rack_grants g JOIN toolrack.racks gr ON gr.id = g.rack_id
				WHERE g.namespace_id = nm.namespace_id AND (g.everyone OR g.user_id = nm.user_id
					OR g.group_id IN (SELECT gm.group_id FROM toolrack.namespace_group_members gm
						WHERE gm.namespace_id = nm.namespace_id AND gm.user_id = nm.user_id)))
				ELSE '[]'::json END) ORDER BY sn.name)
		FROM toolrack.namespace_members nm JOIN toolrack.namespaces sn ON sn.id = nm.namespace_id
		WHERE nm.user_id = ` + of + `), '[]'::json),
		(SELECT count(*) FROM toolrack.namespace_invitations ni WHERE ni.user_id = ` + of + `),
		(SELECT p.people_may_publish FROM toolrack.publishing p)`
}

// Sharing is what an administrator of the server has decided about shared
// namespaces.
type Sharing struct {
	// PeopleMayMake is whether every person may make shared namespaces of
	// their own. When it is false only an administrator makes one.
	PeopleMayMake bool
	// MostPerPerson is how many one person may own when they may.
	MostPerPerson int
}

// Sharing returns what is decided about shared namespaces.
func (s *Service) Sharing(ctx context.Context) (Sharing, error) {
	var sh Sharing
	err := s.pool.QueryRow(ctx, `SELECT people_may_make, most_per_person FROM toolrack.sharing`).Scan(&sh.PeopleMayMake, &sh.MostPerPerson)
	return sh, err
}

// SetSharing changes what is decided about shared namespaces.
func (s *Service) SetSharing(ctx context.Context, sh Sharing) error {
	if sh.MostPerPerson < 1 || sh.MostPerPerson > 1000 {
		return ErrSharingMost
	}
	_, err := s.pool.Exec(ctx, `UPDATE toolrack.sharing SET people_may_make = $1, most_per_person = $2`, sh.PeopleMayMake, sh.MostPerPerson)
	return err
}

// MakeNamespace makes a shared namespace owned by the user with the given
// id, and the rack every namespace starts with. With limited, it is refused
// when sharing does not let people make their own, or the owner already
// owns as many as one person may: that is one statement with the insert, so
// it holds under concurrent requests.
func (s *Service) MakeNamespace(ctx context.Context, name string, ownerID int64, limited bool) (Membership, error) {
	name, ok := NormalizeUsername(name)
	if !ok {
		return Membership{}, ErrInvalidNamespace
	}
	m := Membership{Name: name, Role: RoleOwner}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The name is free when no user and no namespace has it: names are
		// one pool. A user's own namespace carries their name, and the
		// unique name catches the rest.
		err := tx.QueryRow(ctx, `INSERT INTO toolrack.namespaces (name, kind)
			SELECT $1, 'shared'
			WHERE NOT EXISTS (SELECT 1 FROM toolrack.users WHERE username = $1)
			  AND (NOT $3 OR (SELECT people_may_make AND (SELECT count(*) FROM toolrack.namespace_members
					WHERE user_id = $2 AND role = '`+RoleOwner+`') < most_per_person FROM toolrack.sharing))
			RETURNING id`, name, ownerID, limited).Scan(&m.NamespaceID)
		var pgErr *pgconn.PgError
		switch {
		case errors.As(err, &pgErr) && pgErr.Code == "23505":
			return ErrNamespaceTaken
		case errors.Is(err, pgx.ErrNoRows):
			// Why nothing was made: the name, the switch, or the limit.
			var taken, open bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM toolrack.users WHERE username = $1),
				(SELECT people_may_make FROM toolrack.sharing)`, name).Scan(&taken, &open); err != nil {
				return err
			}
			if taken {
				return ErrNamespaceTaken
			}
			if !open {
				return ErrNamespacesClosed
			}
			return ErrTooManyNamespaces
		case err != nil:
			return err
		}
		// It starts with one rack, given to all of its members.
		if _, err := tx.Exec(ctx, `WITH r AS (INSERT INTO toolrack.racks (namespace_id, name) VALUES ($1, '`+DefaultRack+`') RETURNING id)
			INSERT INTO toolrack.rack_grants (namespace_id, rack_id, everyone) SELECT $1, r.id, true FROM r`, m.NamespaceID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO toolrack.namespace_members (namespace_id, user_id, role) VALUES ($1, $2, '`+RoleOwner+`')`, m.NamespaceID, ownerID)
		return err
	})
	if err != nil {
		return Membership{}, err
	}
	s.log.Info("shared namespace made", "namespace_id", m.NamespaceID, "owner_id", ownerID)
	return m, nil
}

// RemoveNamespace removes a shared namespace and everything it holds, and
// revokes the access tokens made for its racks. A personal namespace is
// never removed this way: it goes with its person.
func (s *Service) RemoveNamespace(ctx context.Context, id int64) error {
	var revoked int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE toolrack.tokens SET revoked_at = $2
			WHERE revoked_at IS NULL AND rack_id IN (SELECT r.id FROM toolrack.racks r WHERE r.namespace_id = $1)`, id, s.clock.Now())
		if err != nil {
			return err
		}
		revoked = tag.RowsAffected()
		tag, err = tx.Exec(ctx, `DELETE FROM toolrack.namespaces WHERE id = $1 AND kind = 'shared'`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.log.Info("shared namespace removed", "namespace_id", id, "tokens_revoked", revoked)
	return nil
}

// SharingWithCount returns what is decided about shared namespaces, and
// how many of them there are.
func (s *Service) SharingWithCount(ctx context.Context) (Sharing, int, error) {
	var sh Sharing
	var n int
	err := s.pool.QueryRow(ctx, `SELECT people_may_make, most_per_person,
		(SELECT count(*) FROM toolrack.namespaces WHERE kind = 'shared') FROM toolrack.sharing`).Scan(&sh.PeopleMayMake, &sh.MostPerPerson, &n)
	return sh, n, err
}
