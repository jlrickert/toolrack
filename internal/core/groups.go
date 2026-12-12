package core

import (
	"context"

	"github.com/jlrickert/toolrack/internal/auth"
)

// The groups of a shared namespace: named sets of its members, there to be
// named where a rack is given. They are for those who run the namespace: a
// plain member is shown none, and changes none.

// Group is a named set of a shared namespace's members.
type Group = auth.Group

// GroupsView is a shared namespace's groups, and its members: who can be
// put in one.
type GroupsView struct {
	Namespace Namespace
	Groups    []Group
	Members   []Member
}

// Groups lists a shared namespace's groups and its members.
func (s *Service) Groups(ctx context.Context, a Actor, namespace string) (GroupsView, error) {
	ns, err := s.shared(a, Read, namespace)
	if err != nil {
		return GroupsView{}, err
	}
	v := GroupsView{Namespace: ns}
	if v.Groups, err = s.accounts.Groups(ctx, ns.ID); err != nil {
		return GroupsView{}, err
	}
	if v.Members, err = s.accounts.Members(ctx, ns.ID); err != nil {
		return GroupsView{}, err
	}
	return v, nil
}

// AddGroup makes a group in a shared namespace, with nobody in it.
func (s *Service) AddGroup(ctx context.Context, a Actor, namespace, name string) (Group, error) {
	ns, err := s.shared(a, Manage, namespace)
	if err != nil {
		return Group{}, err
	}
	g, err := s.accounts.AddGroup(ctx, ns.ID, name)
	if err != nil {
		return Group{}, err
	}
	s.log.Info("group made", "by", a.Person.Username, "namespace", ns.Name, "group", g.Name)
	return g, nil
}

// RemoveGroup removes a group of a shared namespace. Its members stay in
// the namespace.
func (s *Service) RemoveGroup(ctx context.Context, a Actor, namespace, group string) error {
	ns, err := s.shared(a, Manage, namespace)
	if err != nil {
		return err
	}
	if err := s.accounts.RemoveGroup(ctx, ns.ID, group); err != nil {
		return found(err)
	}
	s.log.Info("group removed", "by", a.Person.Username, "namespace", ns.Name, "group", group)
	return nil
}

// AddGroupMember puts a member of a shared namespace in one of its groups.
func (s *Service) AddGroupMember(ctx context.Context, a Actor, namespace, group, username string) error {
	ns, err := s.shared(a, Manage, namespace)
	if err != nil {
		return err
	}
	if err := s.accounts.AddToGroup(ctx, ns.ID, group, username); err != nil {
		return found(err)
	}
	s.log.Info("group member added", "by", a.Person.Username, "namespace", ns.Name, "group", group, "member", username)
	return nil
}

// RemoveGroupMember takes a member out of a group of a shared namespace.
// They stay in the namespace.
func (s *Service) RemoveGroupMember(ctx context.Context, a Actor, namespace, group, username string) error {
	ns, err := s.shared(a, Manage, namespace)
	if err != nil {
		return err
	}
	if err := s.accounts.RemoveFromGroup(ctx, ns.ID, group, username); err != nil {
		return found(err)
	}
	s.log.Info("group member removed", "by", a.Person.Username, "namespace", ns.Name, "group", group, "member", username)
	return nil
}
