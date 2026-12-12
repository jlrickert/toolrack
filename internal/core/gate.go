package core

import (
	"context"
	"fmt"
)

// The gate, and a frozen namespace.
//
// A server may be given a gate: something that is asked before a shared
// namespace is made and before somebody is invited to one, and that may
// say no. With none, the answer is yes. A gate decides nothing about who
// may ask: authorization came first, and the gate is asked only about what
// the actor may do.
//
// A shared namespace may also be frozen, by whatever was given the gate
// and by nothing else in this server. A frozen namespace is read as
// before. Nothing in it is changed, no credential is made for it, nobody
// joins it, and no agent is served from it. Its members may leave, and an
// owner may remove it.

// Gate is asked before a shared namespace grows. Either question may be
// nil, which answers yes.
//
// A question answers nil for yes. To say no in words the person reads, it
// answers Refuse's error. Any other error fails the request: nothing is
// let through on a guess.
type Gate struct {
	// Namespace is asked before a shared namespace is made.
	Namespace func(ctx context.Context, n GateNamespace) error
	// Invitation is asked before somebody is invited to a shared
	// namespace. An invitation that waits holds a place as a member does.
	Invitation func(ctx context.Context, n GateInvitation) error
}

// GateNamespace is a shared namespace that is about to be made.
type GateNamespace struct {
	// Name is the name asked for. It may still be refused as taken or as
	// no name at all.
	Name string
	// OwnerID is the account that becomes its owner, and MakerID the one
	// that asks: the same, unless an administrator of the server makes a
	// namespace for somebody else.
	OwnerID, MakerID int64
}

// GateInvitation is an invitation that is about to be sent.
type GateInvitation struct {
	// NamespaceID and Name are the shared namespace.
	NamespaceID int64
	Name        string
	// Members is how many are in it now, and Invitations how many
	// invitations to it wait.
	Members, Invitations int
	// InviterID is the account that invites.
	InviterID int64
}

// Refuse returns a gate's no, in words for the person who asked.
func Refuse(text string) error { return refusal(text) }

// ErrFrozen refuses a change to a frozen namespace, the making of a
// credential for it, and the serving of an agent from it.
const ErrFrozen = refusal("This namespace is frozen. It can be read, and nothing in it can be changed or used by an agent until it is thawed.")

func (s *Service) gateNamespace(ctx context.Context, n GateNamespace) error {
	if s.gate.Namespace == nil {
		return nil
	}
	return gated(s.gate.Namespace(ctx, n))
}

// gateInvitation asks the gate about an invitation. How many are in the
// namespace is read only when there is somebody to tell.
func (s *Service) gateInvitation(ctx context.Context, a Actor, ns Namespace) error {
	if s.gate.Invitation == nil {
		return nil
	}
	n, err := s.accounts.SharedByID(ctx, ns.ID)
	if err != nil {
		return found(err)
	}
	return gated(s.gate.Invitation(ctx, GateInvitation{
		NamespaceID: n.ID, Name: n.Name, Members: n.Members, Invitations: n.Invitations, InviterID: a.Person.ID,
	}))
}

// gated keeps a gate's worded no as it is and marks anything else as the
// gate's failure, so it is never mistaken for an answer of this server's.
func gated(err error) error {
	if err == nil || UserText(err) != "" {
		return err
	}
	return fmt.Errorf("core: the gate failed: %w", err)
}
