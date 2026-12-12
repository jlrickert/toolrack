package daemon

import (
	"context"
	"errors"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/core"
)

// Namespaces is an extension's handle on shared namespaces: namespaces
// that have members and are nobody's own. toolrackd passes one to Init in
// Env.
//
// Without an extension, whoever may make a shared namespace makes one, and
// whoever runs one invites whom they like. An extension that calls Gate is
// asked first, each time, and may say no. It may also freeze a shared
// namespace and thaw it. toolrackd freezes none by itself.
//
// The handle says how many people a shared namespace holds, never who they
// are or what it holds. It answers whoever asks: an extension shows a
// namespace only to somebody who is in it, which the namespace a page is
// served in (NamespaceFrom) already says.
type Namespaces struct {
	reg      *namespaceRegistry
	accounts *auth.Service
}

// NamespaceGate is asked before a shared namespace grows. Either question
// may be nil, which answers yes.
//
// A question answers nil for yes. To say no it answers Refuse's error,
// whose text the person who asked is shown. Any other error fails the
// request: nobody is let through on a guess.
//
// A question is asked once toolrackd knows that whoever asks may do such a
// thing at all, and before it is done. What is asked for may still be
// refused afterwards: a name that is taken, a person who owns as many
// namespaces as one may. Two requests at the same moment are both asked
// before either is done. An extension that counts allows for both, or
// counts again afterwards with ByID.
type NamespaceGate struct {
	// Make is asked before a shared namespace is made.
	Make func(ctx context.Context, n NewNamespace) error
	// Invite is asked before somebody is invited to a shared namespace.
	// An invitation that waits holds a place, as a member does.
	Invite func(ctx context.Context, n SharedNamespace, inviterID int64) error
}

// NewNamespace is a shared namespace that is about to be made.
type NewNamespace struct {
	// Name is the name asked for. toolrackd may still refuse it, as taken
	// or as no name at all.
	Name string
	// OwnerID is the account that becomes its owner, and MakerID the one
	// that asks. They are the same unless an administrator makes a
	// namespace for somebody else. Both are a Person's ID.
	OwnerID, MakerID int64
}

// SharedNamespace is a shared namespace, as an extension may know it.
type SharedNamespace struct {
	// ID is stable for the life of the namespace, and is what an extension
	// stores to refer to it.
	ID   int64
	Name string
	// Members is how many people are in it, and Invitations how many
	// invitations to it wait for an answer.
	Members, Invitations int
	// Frozen is true while it is frozen.
	Frozen bool
}

// Refuse returns a gate's no. text is shown to the person who asked, as it
// is: say what they can do about it.
func Refuse(text string) error { return core.Refuse(text) }

// namespaceRegistry collects gates while Init runs.
type namespaceRegistry struct {
	gates  []NamespaceGate
	sealed bool
}

// Gate registers what is asked before a shared namespace grows. Call it
// from Init; later calls fail. When more than one extension has a gate,
// each is asked in turn and the first no is the answer.
func (n *Namespaces) Gate(g NamespaceGate) error {
	switch {
	case n == nil || n.reg == nil:
		return errors.New("namespaces: there is no server to gate")
	case n.reg.sealed:
		return errors.New("namespaces: a gate can only be registered from Init")
	case g.Make == nil && g.Invite == nil:
		return errors.New("namespaces: Gate needs a question to ask")
	}
	n.reg.gates = append(n.reg.gates, g)
	return nil
}

// ByID returns the shared namespace with an id. It is false when there is
// none, and for a person's own namespace.
func (n *Namespaces) ByID(ctx context.Context, id int64) (SharedNamespace, bool, error) {
	return sharedNamespace(n.accounts.SharedByID(ctx, id))
}

// ByName returns the shared namespace with a name. It is false when there
// is none, and for a person's own namespace.
func (n *Namespaces) ByName(ctx context.Context, name string) (SharedNamespace, bool, error) {
	return sharedNamespace(n.accounts.SharedByName(ctx, name))
}

func sharedNamespace(s auth.SharedNamespace, err error) (SharedNamespace, bool, error) {
	switch {
	case errors.Is(err, auth.ErrNotFound):
		return SharedNamespace{}, false, nil
	case err != nil:
		return SharedNamespace{}, false, err
	}
	return SharedNamespace{ID: s.ID, Name: s.Name, Members: s.Members, Invitations: s.Invitations, Frozen: s.Frozen}, true, nil
}

// ErrNoNamespace means Freeze or Thaw was given an id that is no shared
// namespace's.
var ErrNoNamespace = errors.New("namespaces: there is no shared namespace with that id")

// Freeze freezes a shared namespace, from the next request on. A frozen
// namespace is read as before: its pages open and its record of calls
// stays. Nothing in it is changed, no access token is made for it, nobody
// joins it, and no agent is served from it. Its members may leave, and an
// owner may remove it. Freezing one that is frozen changes nothing.
func (n *Namespaces) Freeze(ctx context.Context, id int64) error { return n.set(ctx, id, true) }

// Thaw ends a freeze. Thawing a namespace that is not frozen changes
// nothing.
func (n *Namespaces) Thaw(ctx context.Context, id int64) error { return n.set(ctx, id, false) }

func (n *Namespaces) set(ctx context.Context, id int64, frozen bool) error {
	err := n.accounts.SetFrozen(ctx, id, frozen)
	if errors.Is(err, auth.ErrNotFound) {
		return ErrNoNamespace
	}
	return err
}

// gate is what the core asks. With no extension gating, it is the zero
// gate, which says yes.
func (r *namespaceRegistry) gate() core.Gate {
	var g core.Gate
	if len(r.gates) == 0 {
		return g
	}
	g.Namespace = func(ctx context.Context, n core.GateNamespace) error {
		for _, one := range r.gates {
			if one.Make == nil {
				continue
			}
			if err := one.Make(ctx, NewNamespace{Name: n.Name, OwnerID: n.OwnerID, MakerID: n.MakerID}); err != nil {
				return err
			}
		}
		return nil
	}
	g.Invitation = func(ctx context.Context, n core.GateInvitation) error {
		for _, one := range r.gates {
			if one.Invite == nil {
				continue
			}
			sn := SharedNamespace{ID: n.NamespaceID, Name: n.Name, Members: n.Members, Invitations: n.Invitations}
			if err := one.Invite(ctx, sn, n.InviterID); err != nil {
				return err
			}
		}
		return nil
	}
	return g
}
