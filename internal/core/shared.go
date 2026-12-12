package core

import (
	"context"
	"errors"

	"github.com/jlrickert/toolrack/internal/auth"
)

// Shared namespaces: namespaces that are nobody's own. Each has members,
// and each member a role. By default only an administrator of the server
// makes one, naming the person who becomes its owner. An administrator may
// let every person make their own, up to a number.
//
// Making one gives nobody a view into it: the administrator who made a
// namespace for somebody else is not in it, and it is not found for them.

type (
	// Membership is a shared namespace a person is in, with their role.
	Membership = auth.Membership
	// Sharing is what an administrator has decided about shared
	// namespaces.
	Sharing = auth.Sharing
)

// The roles of a member of a shared namespace.
const (
	RoleOwner         = auth.RoleOwner
	RoleAdministrator = auth.RoleAdministrator
	RoleMember        = auth.RoleMember
)

// Errors of shared namespaces an adapter answers in its own way.
var (
	ErrNamespaceTaken    = auth.ErrNamespaceTaken
	ErrInvalidNamespace  = auth.ErrInvalidNamespace
	ErrTooManyNamespaces = auth.ErrTooManyNamespaces
	ErrNamespacesClosed  = auth.ErrNamespacesClosed
	ErrNamespaceFrozen   = auth.ErrNamespaceFrozen
)

// NamespacesView is the namespaces an actor is in.
type NamespacesView struct {
	// Own is the actor's personal namespace.
	Own Namespace
	// Shared are the shared namespaces they are a member of, by name.
	Shared []Namespace
	// MayMake is whether the actor may make a shared namespace now: they
	// are an administrator of the server, or people may make their own.
	// Whether they already own as many as one person may is said when
	// they try.
	MayMake bool
	// Most is how many one person may own, when people make their own.
	Most int
	// Invitations are the invitations to shared namespaces that wait for
	// the actor's answer, for an actor who may answer one.
	Invitations []Invitation
}

// Namespaces lists the namespaces the actor is in: their own, and the
// shared ones they are a member of.
func (s *Service) Namespaces(ctx context.Context, a Actor) (NamespacesView, error) {
	own, err := s.authorize(a, Use, Own)
	if err != nil {
		return NamespacesView{}, err
	}
	v := NamespacesView{Own: own}
	for _, m := range a.Person.Shared {
		v.Shared = append(v.Shared, Namespace{ID: m.NamespaceID, Name: m.Name, Role: m.Role, Frozen: m.Frozen})
	}
	sh, err := s.accounts.Sharing(ctx)
	if err != nil {
		return NamespacesView{}, err
	}
	v.Most = sh.MostPerPerson
	v.MayMake = a.May(Widen) && (sh.PeopleMayMake || a.May(Administer))
	// How many wait came with the person, so nothing is read when none
	// does.
	if a.Person.Invited > 0 && a.May(Account) {
		if v.Invitations, err = s.accounts.InvitationsFor(ctx, a.Person.ID); err != nil {
			return NamespacesView{}, err
		}
	}
	return v, nil
}

// NewNamespace describes a shared namespace to make.
type NewNamespace struct {
	// Name is its name, from the pool usernames come from.
	Name string
	// Owner is the username of the person who becomes its owner. Empty is
	// the actor. Only an administrator of the server names somebody else.
	Owner string
}

// errNoSuchOwner refuses an owner who is not an account here. Only an
// administrator names an owner, and an administrator sees every account.
const errNoSuchOwner = refusal("There is no user with that username to own the namespace.")

// AddNamespace makes a shared namespace and the rack it starts with. Its
// owner is the actor, or the person an administrator of the server names.
// An administrator makes as many as they like. Anybody else makes one only
// where people may make their own, and owns no more than one person may.
//
// Making a namespace makes a place credentials are made for, so it is a
// widening: a person does it, or a token they let manage, and nothing that
// came through a rack. Naming somebody else is running the service, which
// no token does.
func (s *Service) AddNamespace(ctx context.Context, a Actor, n NewNamespace) (Namespace, error) {
	if err := s.allow(a, Widen); err != nil {
		return Namespace{}, err
	}
	owner := a.Person
	if n.Owner != "" && n.Owner != a.Person.Username {
		if !a.May(Administer) {
			return Namespace{}, ErrRefused
		}
		name, ok := auth.NormalizeUsername(n.Owner)
		if !ok {
			return Namespace{}, errNoSuchOwner
		}
		p, err := s.accounts.UserByUsername(ctx, name)
		if err != nil {
			if errors.Is(found(err), ErrNotFound) {
				return Namespace{}, errNoSuchOwner
			}
			return Namespace{}, err
		}
		owner = p
	}
	if err := s.gateNamespace(ctx, GateNamespace{Name: n.Name, OwnerID: owner.ID, MakerID: a.Person.ID}); err != nil {
		return Namespace{}, err
	}
	m, err := s.accounts.MakeNamespace(ctx, n.Name, owner.ID, !a.May(Administer))
	if err != nil {
		return Namespace{}, err
	}
	s.log.Info("shared namespace added", "by", a.Person.Username, "namespace", m.Name, "owner", owner.Username)
	ns := Namespace{ID: m.NamespaceID, Name: m.Name}
	if owner.ID == a.Person.ID {
		ns.Role = m.Role
	}
	return ns, nil
}

// errPersonalStays refuses the removal of a personal namespace.
const errPersonalStays = refusal("Your own namespace cannot be removed: it goes with your account.")

// RemoveNamespace removes a shared namespace with everything it holds: its
// connections and their credentials, its racks, its drafts and its record
// of calls. The access tokens made for its racks stop working. Only an
// owner removes it, and removes it frozen or not.
func (s *Service) RemoveNamespace(ctx context.Context, a Actor, namespace string) error {
	ns, err := s.enter(a, Widen, namespace)
	if err != nil {
		return err
	}
	if ns.Personal {
		return errPersonalStays
	}
	if !ns.Owner() {
		return ErrRefused
	}
	// The sessions to its connections' servers are closed once the
	// connections are gone, so they are found first.
	var open []int64
	if s.gateway != nil {
		list, err := s.gateway.Connections(ctx, ns.ID)
		if err != nil {
			return err
		}
		for _, c := range list {
			open = append(open, c.ID)
		}
	}
	if err := s.accounts.RemoveNamespace(ctx, ns.ID); err != nil {
		return found(err)
	}
	if s.gateway != nil {
		s.gateway.Drop(open...)
	}
	s.log.Info("shared namespace removed", "by", a.Person.Username, "namespace", ns.Name)
	return nil
}

// SharingView is what is decided about shared namespaces, with how many
// there are. It names none of them: an administrator of the server counts
// namespaces and is in none by that.
type SharingView struct {
	Sharing
	// Namespaces is how many shared namespaces the server holds.
	Namespaces int
}

// Sharing returns what is decided about shared namespaces.
func (s *Service) Sharing(ctx context.Context, a Actor) (SharingView, error) {
	if err := s.allow(a, Administer); err != nil {
		return SharingView{}, err
	}
	var v SharingView
	var err error
	if v.Sharing, v.Namespaces, err = s.accounts.SharingWithCount(ctx); err != nil {
		return SharingView{}, err
	}
	return v, nil
}

// SetSharing decides whether every person may make shared namespaces of
// their own, and how many one person may own. Namespaces already made
// stay.
func (s *Service) SetSharing(ctx context.Context, a Actor, sh Sharing) error {
	if err := s.allow(a, Administer); err != nil {
		return err
	}
	if err := s.accounts.SetSharing(ctx, sh); err != nil {
		return err
	}
	s.log.Info("sharing changed", "by", a.Person.Username, "people_may_make", sh.PeopleMayMake, "most_per_person", sh.MostPerPerson)
	return nil
}
