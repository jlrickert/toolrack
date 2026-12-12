package core

import (
	"cmp"
	"context"
	"slices"

	"github.com/jlrickert/toolrack/internal/auth"
)

// The policies of a shared namespace: who is given which of its racks. A
// policy names a rack and never a tool, so that what an agent gets is
// decided in one place, the rack. Those who run a namespace use every
// rack of it. A member is served the racks a policy gives them and no
// other: with none, nothing.

type (
	// Policy is who one rack of a shared namespace is given to.
	Policy = auth.Policy
	// Grantee is who a rack is given to: everybody in the namespace, one
	// group, or one member.
	Grantee = auth.Grantee
)

// Uses reports whether the actor uses a rack of the namespace by name: any
// rack of a namespace they run, and the racks they are given in one they
// are a plain member of. An empty name is the default rack.
func (n Namespace) Uses(rack string) bool {
	return n.Runs() || slices.Contains(n.Given, cmp.Or(rack, DefaultRack))
}

// PoliciesView is who each rack of a shared namespace is given to, and
// what a rack can be given to: the namespace's groups and its members.
type PoliciesView struct {
	Namespace Namespace
	// Policies has one for every rack, the default first.
	Policies []Policy
	Groups   []string
	Members  []Member
}

// Policies lists who each rack of a shared namespace is given to.
func (s *Service) Policies(ctx context.Context, a Actor, namespace string) (PoliciesView, error) {
	ns, err := s.shared(a, Read, namespace)
	if err != nil {
		return PoliciesView{}, err
	}
	v := PoliciesView{Namespace: ns}
	if v.Policies, err = s.accounts.Policies(ctx, ns.ID); err != nil {
		return PoliciesView{}, err
	}
	groups, err := s.accounts.Groups(ctx, ns.ID)
	if err != nil {
		return PoliciesView{}, err
	}
	for _, g := range groups {
		v.Groups = append(v.Groups, g.Name)
	}
	if v.Members, err = s.accounts.Members(ctx, ns.ID); err != nil {
		return PoliciesView{}, err
	}
	return v, nil
}

// GiveRack gives a rack of a shared namespace to all its members, to one
// of its groups, or to one of its members.
func (s *Service) GiveRack(ctx context.Context, a Actor, namespace, rack string, to Grantee) error {
	ns, err := s.shared(a, Manage, namespace)
	if err != nil {
		return err
	}
	if err := s.accounts.Grant(ctx, ns.ID, rack, to); err != nil {
		return found(err)
	}
	s.log.Info("rack given", "by", a.Person.Username, "namespace", ns.Name, "rack", rack,
		"everyone", to.Everyone, "group", to.Group, "member", to.Member)
	return nil
}

// TakeRack takes back what GiveRack gave. Somebody given the rack another
// way keeps it.
func (s *Service) TakeRack(ctx context.Context, a Actor, namespace, rack string, from Grantee) error {
	ns, err := s.shared(a, Manage, namespace)
	if err != nil {
		return err
	}
	if err := s.accounts.Revoke(ctx, ns.ID, rack, from); err != nil {
		return found(err)
	}
	s.log.Info("rack taken back", "by", a.Person.Username, "namespace", ns.Name, "rack", rack,
		"everyone", from.Everyone, "group", from.Group, "member", from.Member)
	return nil
}
