package core

import (
	"context"

	"github.com/jlrickert/toolrack/internal/gateway"
)

// Relays: the programs on a person's machine that run MCP servers and
// offer them here. There are two. The relay of a machine offers its
// servers, and its person adds the ones they want as connections. The
// relay of a project's directory, which the CLI runs while an agent works
// there, declares its servers with the modes the project's file gives
// their tools.
//
// A project's file is so the one thing that sets a mode without a person
// at a page. It reaches no further: a project's connections are apart from
// every other, no workflow here changes one, and they are offered only to
// a request that names the project beside its rack.

type (
	// RelayInfo is one of a namespace's relays, connected or remembered.
	RelayInfo = gateway.RelayInfo
	// RelayOffer is a server of a machine's relay.
	RelayOffer = gateway.RelayOffer
	// ProjectServer is one server of a project's relay, with its tools.
	ProjectServer = gateway.ProjectServer
	// ProjectName is how a relay names the project it forwards.
	ProjectName = gateway.ProjectName
	// ProjectDeclaration is what a project's relay says of its servers.
	ProjectDeclaration = gateway.Declaration
)

// AttachRelay connects a relay for the actor and returns the credential it
// came with. With no project it is the relay of a machine, which calls
// itself name: it puts that machine's servers in front of the person, who
// adds the ones they want. With a project it is the relay of that
// project's directory. A credential made for an agent attaches neither.
func (s *Service) AttachRelay(ctx context.Context, a Actor, name string, project *ProjectName, link RelayLink) (*Relay, RelayCredential, error) {
	if s.gateway == nil {
		return nil, RelayCredential{}, ErrNoGateway
	}
	if !a.MayRelay() {
		return nil, RelayCredential{}, errRelayNeedsCredential
	}
	by := RelayCredential{}
	if a.Via == ViaToken {
		by.tokenID = a.Token.ID
	} else {
		by.signInID = a.CLI.ID
	}
	r, err := s.gateway.AttachRelay(ctx, a.Person.ID, name, project, link)
	if err == nil && project != nil {
		s.log.Info("a project is forwarded", "by", a.Person.Username, "project", project.Key)
	}
	return r, by, err
}

// RelaysView is a namespace's relays, the one that connected last first.
type RelaysView struct {
	Namespace Namespace
	Relays    []RelayInfo
}

// Relays lists a namespace's relays: those of machines and those of
// projects, connected or not.
func (s *Service) Relays(ctx context.Context, a Actor, namespace string) (RelaysView, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return RelaysView{}, err
	}
	v := RelaysView{Namespace: ns}
	if v.Relays, err = s.gateway.Relays(ctx, ns.ID); err != nil {
		return RelaysView{}, err
	}
	return v, nil
}

// RelayView is one relay with its servers. A machine's relay has Offers:
// the servers it offers now and the ones a connection uses. A project's
// has Servers: each with its tools and the mode the project's file gives.
type RelayView struct {
	Namespace Namespace
	Relay     RelayInfo
	Offers    []RelayOffer
	Servers   []ProjectServer
}

// Relay returns one of a namespace's relays by its name.
func (s *Service) Relay(ctx context.Context, a Actor, namespace, name string) (RelayView, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return RelayView{}, err
	}
	d, err := s.gateway.Relay(ctx, ns.ID, name)
	if err != nil {
		return RelayView{}, found(err)
	}
	return RelayView{Namespace: ns, Relay: d.RelayInfo, Offers: d.Offers, Servers: d.Servers}, nil
}

// DisconnectRelay ends the connection of one of a namespace's relays. The
// relay stays remembered, with the connections that use it. One that is
// not connected is what was asked for.
func (s *Service) DisconnectRelay(ctx context.Context, a Actor, namespace, name string) error {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return err
	}
	return found(s.gateway.DisconnectRelay(ctx, ns.ID, name))
}

// ForgetRelay removes a relay with the connections that use it and their
// tools, and ends its connection.
func (s *Service) ForgetRelay(ctx context.Context, a Actor, namespace, name string) error {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return err
	}
	if err := s.gateway.ForgetRelay(ctx, ns.ID, name); err != nil {
		return found(err)
	}
	s.log.Info("a relay was forgotten", "by", a.Person.Username, "namespace", ns.Name, "relay", name)
	return nil
}
