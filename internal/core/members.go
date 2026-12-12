package core

import (
	"context"

	"github.com/jlrickert/toolrack/internal/auth"
)

// The members of a shared namespace. A person joins by an invitation to
// their username, which they answer themselves on their own pages. Those
// who run a namespace, its owners and administrators, invite, change a
// role and remove; only an owner makes, unmakes or removes an owner; and
// anybody leaves, except the last owner.

type (
	// Member is a person in a shared namespace.
	Member = auth.Member
	// Invitation is an invitation that waits for its person's answer.
	Invitation = auth.Invitation
)

// MembersView is who is in a shared namespace.
type MembersView struct {
	Namespace Namespace
	Members   []Member
	// Invitations are the ones that wait, for an actor who runs the
	// namespace. Nobody else is shown them.
	Invitations []Invitation
}

// shared is authorize for a workflow only a shared namespace has. A
// personal namespace has no members: asked for one, it is not found.
func (s *Service) shared(a Actor, act Action, namespace string) (Namespace, error) {
	ns, err := s.authorize(a, act, namespace)
	if err != nil {
		return Namespace{}, err
	}
	if ns.Personal {
		return Namespace{}, ErrNotFound
	}
	return ns, nil
}

// Members lists the members of a shared namespace, for anybody in it, and
// the invitations that wait, for those who run it.
func (s *Service) Members(ctx context.Context, a Actor, namespace string) (MembersView, error) {
	ns, err := s.shared(a, Use, namespace)
	if err != nil {
		return MembersView{}, err
	}
	v := MembersView{Namespace: ns}
	if v.Members, err = s.accounts.Members(ctx, ns.ID); err != nil {
		return MembersView{}, err
	}
	if ns.Runs() && a.May(Manage) {
		if v.Invitations, err = s.accounts.Invitations(ctx, ns.ID); err != nil {
			return MembersView{}, err
		}
	}
	return v, nil
}

// Invite sends an invitation to a shared namespace to whoever has a
// username, as a member or an administrator. The answer is the same
// whether or not anybody has that username.
func (s *Service) Invite(ctx context.Context, a Actor, namespace, username, role string) error {
	ns, err := s.shared(a, Manage, namespace)
	if err != nil {
		return err
	}
	if err := s.gateInvitation(ctx, a, ns); err != nil {
		return err
	}
	if err := s.accounts.Invite(ctx, ns.ID, username, role, a.Person.ID); err != nil {
		return err
	}
	s.log.Info("invitation sent", "by", a.Person.Username, "namespace", ns.Name, "role", role)
	return nil
}

// WithdrawInvitation takes back an invitation of a shared namespace.
func (s *Service) WithdrawInvitation(ctx context.Context, a Actor, namespace string, id int64) error {
	ns, err := s.shared(a, Manage, namespace)
	if err != nil {
		return err
	}
	return found(s.accounts.WithdrawInvitation(ctx, ns.ID, id))
}

// SetMemberRole gives a member of a shared namespace a role. Only an owner
// makes or unmakes an owner, and the last owner stays one.
func (s *Service) SetMemberRole(ctx context.Context, a Actor, namespace, username, role string) error {
	ns, err := s.shared(a, Manage, namespace)
	if err != nil {
		return err
	}
	if err := s.accounts.SetMemberRole(ctx, ns.ID, username, role, ns.Owner()); err != nil {
		return found(err)
	}
	s.log.Info("member's role set", "by", a.Person.Username, "namespace", ns.Name, "member", username, "role", role)
	return nil
}

// RemoveMember takes somebody else out of a shared namespace. The access
// tokens they made for its racks stop working, and what they added to it
// stays. Only an owner removes an owner. Leaving is LeaveNamespace.
func (s *Service) RemoveMember(ctx context.Context, a Actor, namespace, username string) error {
	ns, err := s.shared(a, Manage, namespace)
	if err != nil {
		return err
	}
	if username == a.Person.Username {
		return errLeaveInstead
	}
	if err := s.accounts.RemoveMember(ctx, ns.ID, username, ns.Owner(), false); err != nil {
		return found(err)
	}
	s.log.Info("member removed", "by", a.Person.Username, "namespace", ns.Name, "member", username)
	return nil
}

// errLeaveInstead refuses removing oneself as somebody else is removed.
const errLeaveInstead = refusal("To take yourself out of a namespace, leave it.")

// LeaveNamespace takes the actor out of a shared namespace. It is the
// person's own decision, like the rest of their account: they do it
// themselves, and no token does it for them. The access tokens they made
// for its racks stop working. The last owner cannot leave.
func (s *Service) LeaveNamespace(ctx context.Context, a Actor, namespace string) error {
	ns, err := s.shared(a, Account, namespace)
	if err != nil {
		return err
	}
	if err := s.accounts.RemoveMember(ctx, ns.ID, a.Person.Username, ns.Owner(), true); err != nil {
		return found(err)
	}
	s.log.Info("member left", "namespace", ns.Name, "member", a.Person.Username)
	return nil
}

// Invitations lists the invitations to shared namespaces that wait for
// the actor's answer.
func (s *Service) Invitations(ctx context.Context, a Actor) ([]Invitation, error) {
	if err := s.allow(a, Account); err != nil {
		return nil, err
	}
	return s.accounts.InvitationsFor(ctx, a.Person.ID)
}

// AnswerInvitation accepts or declines an invitation that waits for the
// actor, and returns the namespace it was to. Joining a namespace is the
// person's own decision: they answer themselves, and no token answers for
// them.
func (s *Service) AnswerInvitation(ctx context.Context, a Actor, id int64, accept bool) (Namespace, error) {
	if err := s.allow(a, Account); err != nil {
		return Namespace{}, err
	}
	m, err := s.accounts.AnswerInvitation(ctx, a.Person.ID, id, accept)
	if err != nil {
		return Namespace{}, found(err)
	}
	s.log.Info("invitation answered", "by", a.Person.Username, "namespace", m.Name, "accepted", accept)
	ns := Namespace{ID: m.NamespaceID, Name: m.Name, Frozen: m.Frozen}
	if accept {
		ns.Role = m.Role
	}
	return ns, nil
}
