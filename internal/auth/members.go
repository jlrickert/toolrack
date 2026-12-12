package auth

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// The members of a shared namespace, and the invitations that make them.
// A person joins by an invitation to their username, which they accept or
// decline themselves. Nobody is put in a namespace by somebody else.

// Bounds of one shared namespace.
const (
	// maxMembers is how many members a shared namespace may have.
	maxMembers = 1000
	// maxInvitations is how many invitations of one may wait at once.
	maxInvitations = 100
)

// Errors of members and invitations.
const (
	// ErrAlreadyMember refuses an invitation to somebody who is in the
	// namespace. Its members can see who is in it, so this says nothing
	// new.
	ErrAlreadyMember = UserError("That person is already a member of this namespace.")
	// ErrInvalidInvitee means what was typed cannot be a username.
	ErrInvalidInvitee = UserError("That is not a username: 1 to 63 lower-case letters, digits, dots, hyphens, or underscores, starting with a letter or digit.")
	// ErrInvitationRole refuses an invitation as anything but a member or
	// an administrator.
	ErrInvitationRole = UserError("A person is invited as a member or as an administrator. An owner is made from a member.")
	// ErrMemberRole refuses a role that is not one.
	ErrMemberRole = UserError("A role is owner, administrator, or member.")
	// ErrTooManyInvitations means the namespace has as many invitations
	// waiting as it may.
	ErrTooManyInvitations = UserError("This namespace has as many invitations waiting as it may. Withdraw one first.")
	// ErrTooManyMembers means the namespace has as many members as it may.
	ErrTooManyMembers = UserError("This namespace has as many members as it may.")
	// ErrLastOwner keeps a namespace's last owner.
	ErrLastOwner = UserError("A namespace keeps at least one owner. Make another member an owner first.")
	// ErrOwnersOnly means only an owner makes or unmakes an owner, or
	// removes one.
	ErrOwnersOnly = UserError("Only an owner of the namespace makes, unmakes, or removes an owner.")
)

// Member is a person in a shared namespace.
type Member struct {
	UserID      int64
	Username    string
	DisplayName string
	Role        string
	AddedAt     time.Time
}

// Invitation is an invitation to a shared namespace that waits for its
// person's answer.
type Invitation struct {
	ID int64
	// Namespace is the namespace's name.
	Namespace string
	// Username is who was invited, as it was typed.
	Username string
	Role     string
	// InvitedBy is the username of who sent it, or empty when their
	// account is gone.
	InvitedBy string
	InvitedAt time.Time
}

// Members lists a shared namespace's members: its owners first, then its
// administrators, then the rest, each by username.
func (s *Service) Members(ctx context.Context, nsID int64) ([]Member, error) {
	rows, err := s.pool.Query(ctx, `SELECT u.id, u.username, u.display_name, m.role, m.added_at
		FROM toolrack.namespace_members m JOIN toolrack.users u ON u.id = m.user_id
		WHERE m.namespace_id = $1
		ORDER BY array_position(ARRAY['`+RoleOwner+`', '`+RoleAdministrator+`', '`+RoleMember+`'], m.role), u.username`, nsID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Member, error) {
		var m Member
		err := row.Scan(&m.UserID, &m.Username, &m.DisplayName, &m.Role, &m.AddedAt)
		return m, err
	})
}

const selectInvitations = `SELECT i.id, n.name, i.username, i.role, COALESCE(b.username, ''), i.invited_at
	FROM toolrack.namespace_invitations i
	JOIN toolrack.namespaces n ON n.id = i.namespace_id
	LEFT JOIN toolrack.users b ON b.id = i.invited_by`

func scanInvitation(row pgx.CollectableRow) (Invitation, error) {
	var i Invitation
	err := row.Scan(&i.ID, &i.Namespace, &i.Username, &i.Role, &i.InvitedBy, &i.InvitedAt)
	return i, err
}

// Invitations lists the invitations of a shared namespace that wait, the
// newest first: every one that was sent, whether or not it reached anyone.
func (s *Service) Invitations(ctx context.Context, nsID int64) ([]Invitation, error) {
	rows, err := s.pool.Query(ctx, selectInvitations+` WHERE i.namespace_id = $1 ORDER BY i.invited_at DESC, i.id DESC`, nsID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanInvitation)
}

// InvitationsFor lists the invitations that wait for a user's answer, the
// newest first.
func (s *Service) InvitationsFor(ctx context.Context, userID int64) ([]Invitation, error) {
	rows, err := s.pool.Query(ctx, selectInvitations+` WHERE i.user_id = $1 ORDER BY i.invited_at DESC, i.id DESC`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanInvitation)
}

// Invite sends an invitation to a shared namespace to whoever has a
// username, as a member or an administrator. Nothing it answers says
// whether anybody has it: an invitation to a name nobody has is kept and
// listed like any other, and reaches no one. Inviting a name again changes
// the role the invitation is for.
func (s *Service) Invite(ctx context.Context, nsID int64, username, role string, byID int64) error {
	username, ok := NormalizeUsername(username)
	if !ok {
		return ErrInvalidInvitee
	}
	if role != RoleMember && role != RoleAdministrator {
		return ErrInvitationRole
	}
	// One statement: the checks hold under concurrent requests.
	var member, full bool
	err := s.pool.QueryRow(ctx, `WITH who AS (SELECT (SELECT id FROM toolrack.users WHERE username = $2) AS id),
		state AS (SELECT
			EXISTS (SELECT 1 FROM toolrack.namespace_members m, who WHERE m.namespace_id = $1 AND m.user_id = who.id) AS is_member,
			(SELECT count(*) FROM toolrack.namespace_invitations WHERE namespace_id = $1 AND username <> $2) >= $5 AS is_full),
		made AS (INSERT INTO toolrack.namespace_invitations (namespace_id, username, user_id, role, invited_by, invited_at)
			SELECT $1, $2, who.id, $3, $4, $6 FROM who, state WHERE NOT state.is_member AND NOT state.is_full
			ON CONFLICT (namespace_id, username) DO UPDATE SET role = EXCLUDED.role, user_id = EXCLUDED.user_id,
				invited_by = EXCLUDED.invited_by, invited_at = EXCLUDED.invited_at)
		SELECT is_member, is_full FROM state`, nsID, username, role, byID, maxInvitations, s.clock.Now()).Scan(&member, &full)
	switch {
	case err != nil:
		return err
	case member:
		return ErrAlreadyMember
	case full:
		return ErrTooManyInvitations
	}
	s.log.Info("invitation sent", "namespace_id", nsID, "by", byID, "role", role)
	return nil
}

// WithdrawInvitation takes back an invitation of a shared namespace.
func (s *Service) WithdrawInvitation(ctx context.Context, nsID, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM toolrack.namespace_invitations WHERE namespace_id = $1 AND id = $2`, nsID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AnswerInvitation accepts or declines an invitation that waits for a
// user. Accepting makes them a member with the role it was for. Either way
// the invitation is gone.
func (s *Service) AnswerInvitation(ctx context.Context, userID, id int64, accept bool) (Membership, error) {
	var m Membership
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `DELETE FROM toolrack.namespace_invitations i USING toolrack.namespaces n
			WHERE i.id = $1 AND i.user_id = $2 AND n.id = i.namespace_id
			RETURNING n.id, n.name, i.role, n.frozen_at IS NOT NULL`, id, userID).Scan(&m.NamespaceID, &m.Name, &m.Role, &m.Frozen)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil || !accept {
			return err
		}
		if m.Frozen {
			// Nobody joins a frozen namespace. The invitation stays, for
			// when it is thawed.
			return ErrNamespaceFrozen
		}
		// The namespace's row is locked so that its members are counted
		// once at a time.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM toolrack.namespaces WHERE id = $1 FOR UPDATE`, m.NamespaceID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO toolrack.namespace_members (namespace_id, user_id, role, added_at)
			SELECT $1, $2, $3, $5 WHERE (SELECT count(*) FROM toolrack.namespace_members WHERE namespace_id = $1) < $4
			ON CONFLICT (namespace_id, user_id) DO NOTHING`, m.NamespaceID, userID, m.Role, maxMembers, s.clock.Now())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			// Already in it, which keeps the role they have; or it is full,
			// and the invitation stays for when it is not.
			var in bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM toolrack.namespace_members WHERE namespace_id = $1 AND user_id = $2)`,
				m.NamespaceID, userID).Scan(&in); err != nil {
				return err
			}
			if !in {
				return ErrTooManyMembers
			}
		}
		return nil
	})
	if err != nil {
		return Membership{}, err
	}
	s.log.Info("invitation answered", "namespace_id", m.NamespaceID, "user_id", userID, "accepted", accept)
	return m, nil
}

// member finds a member of a shared namespace by username, with the
// namespace's row locked: what is decided about its owners is decided once
// at a time. owners is how many owners it has.
func member(ctx context.Context, tx pgx.Tx, nsID int64, username string) (id int64, role string, owners int, err error) {
	if _, err = tx.Exec(ctx, `SELECT 1 FROM toolrack.namespaces WHERE id = $1 FOR UPDATE`, nsID); err != nil {
		return 0, "", 0, err
	}
	err = tx.QueryRow(ctx, `SELECT u.id, m.role,
			(SELECT count(*) FROM toolrack.namespace_members WHERE namespace_id = $1 AND role = '`+RoleOwner+`')
		FROM toolrack.namespace_members m JOIN toolrack.users u ON u.id = m.user_id
		WHERE m.namespace_id = $1 AND u.username = $2`, nsID, username).Scan(&id, &role, &owners)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return id, role, owners, err
}

// SetMemberRole gives a member of a shared namespace a role. Only an owner
// (byOwner) makes or unmakes an owner, and the last owner stays one.
func (s *Service) SetMemberRole(ctx context.Context, nsID int64, username, role string, byOwner bool) error {
	if role != RoleOwner && role != RoleAdministrator && role != RoleMember {
		return ErrMemberRole
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		id, had, owners, err := member(ctx, tx, nsID, username)
		switch {
		case err != nil:
			return err
		case had == role:
			return nil
		case (had == RoleOwner || role == RoleOwner) && !byOwner:
			return ErrOwnersOnly
		case had == RoleOwner && owners <= 1:
			return ErrLastOwner
		}
		_, err = tx.Exec(ctx, `UPDATE toolrack.namespace_members SET role = $3 WHERE namespace_id = $1 AND user_id = $2`, nsID, id, role)
		return err
	})
	if err != nil {
		return err
	}
	s.log.Info("member's role set", "namespace_id", nsID, "role", role)
	return nil
}

// RemoveMember takes a member out of a shared namespace, and ends the
// access tokens they made for its racks. self is true when they leave of
// their own accord. Otherwise only an owner (byOwner) removes an owner.
// The last owner stays. What they added to the namespace stays too: it is
// the namespace's.
func (s *Service) RemoveMember(ctx context.Context, nsID int64, username string, byOwner, self bool) error {
	var revoked int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		id, had, owners, err := member(ctx, tx, nsID, username)
		switch {
		case err != nil:
			return err
		case had == RoleOwner && !byOwner && !self:
			return ErrOwnersOnly
		case had == RoleOwner && owners <= 1:
			return ErrLastOwner
		}
		if _, err := tx.Exec(ctx, `DELETE FROM toolrack.namespace_members WHERE namespace_id = $1 AND user_id = $2`, nsID, id); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE toolrack.tokens SET revoked_at = $3
			WHERE user_id = $2 AND revoked_at IS NULL
			  AND rack_id IN (SELECT r.id FROM toolrack.racks r WHERE r.namespace_id = $1)`, nsID, id, s.clock.Now())
		revoked = tag.RowsAffected()
		return err
	})
	if err != nil {
		return err
	}
	s.log.Info("member removed", "namespace_id", nsID, "left", self, "tokens_revoked", revoked)
	return nil
}
