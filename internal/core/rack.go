package core

import (
	"context"
	"strings"
)

// Racks: the named sets of a namespace's tools, and the one of them a
// request through the agent endpoint is served.

// maxRackAddress bounds what Serve reads as a rack's address.
const maxRackAddress = 128

// rackAddress reads a rack's address as a person or a harness writes it:
// @namespace/rack, or the rack's name alone for one of the actor's own.
// Empty names none. Whether the names are of anything is the caller's to
// find out.
func rackAddress(address string) (namespace, rack string, ok bool) {
	if address == "" {
		return Own, "", true
	}
	if len(address) > maxRackAddress {
		return "", "", false
	}
	if rest, at := strings.CutPrefix(address, "@"); at {
		namespace, rack, ok = strings.Cut(rest, "/")
		if !ok || namespace == "" {
			return "", "", false
		}
	} else {
		namespace, rack = Own, address
	}
	if rack == "" || strings.Contains(rack, "/") {
		return "", "", false
	}
	return namespace, rack, true
}

// Serve returns the actor as the agent endpoint sees it, with the one rack
// its request is served. It is the only place that chooses that rack:
//
//   - An access token is served the rack it was made for. An address that
//     names another is ErrRefused, never ignored: the token's holder asked
//     for something it was not given.
//   - A CLI sign-in or a browser session is served the rack the address
//     names, and its own default rack when the address is empty.
//
// A rack that does not exist and one in a namespace the actor is not in
// get the same answer, ErrNotFound. The address comes from the request
// that carries the agent's messages and never from one of them, so nothing
// an agent says changes its rack.
func (s *Service) Serve(ctx context.Context, a Actor, address string) (Actor, error) {
	if s.gateway == nil {
		return Actor{}, ErrNoGateway
	}
	namespace, name, ok := rackAddress(address)
	if !ok {
		// Still nobody's to learn anything from.
		if !a.SignedIn() {
			return Actor{}, ErrNotSignedIn
		}
		return Actor{}, ErrNotFound
	}
	if a.Via == ViaToken && a.Token != nil {
		return s.serveToken(a, namespace, name)
	}
	ns, err := s.authorize(a, Read, namespace)
	if err != nil {
		return Actor{}, err
	}
	served := Served{Namespace: ns, Name: DefaultRack}
	if name != "" && name != DefaultRack {
		r, err := s.gateway.Rack(ctx, ns.ID, name)
		if err != nil {
			return Actor{}, found(err)
		}
		served.Name, served.id = r.Name, r.ID
	}
	a.rack = &served
	return a, nil
}

// serveToken is Serve for an access token: its rack came with it when it
// was authenticated, so nothing more is read.
func (s *Service) serveToken(a Actor, namespace, name string) (Actor, error) {
	t := a.Token
	if name == "" {
		namespace = t.RackNamespace
	}
	ns, err := s.authorize(a, Read, namespace)
	if err != nil {
		return Actor{}, err
	}
	if t.RackID == 0 {
		// Its rack is gone, and it is served no other.
		return Actor{}, ErrNotFound
	}
	if ns.Name != t.RackNamespace || (name != "" && name != t.Rack) {
		return Actor{}, ErrRefused
	}
	a.rack = &Served{Namespace: ns, Name: t.Rack, id: t.RackID}
	return a, nil
}

// served returns the rack an actor is served, for a workflow of the agent
// endpoint.
func (s *Service) served(a Actor, act Action) (Served, error) {
	if s.gateway == nil {
		return Served{}, ErrNoGateway
	}
	if !a.SignedIn() {
		return Served{}, ErrNotSignedIn
	}
	if a.rack == nil {
		return Served{}, ErrNoRack
	}
	if !a.May(act) {
		return Served{}, ErrRefused
	}
	return *a.rack, nil
}

// RacksView is a namespace's racks, the default first.
type RacksView struct {
	Namespace Namespace
	Racks     []Rack
}

// Racks lists a namespace's racks, each with how many tools it offers and
// how many access tokens were made for it.
func (s *Service) Racks(ctx context.Context, a Actor, namespace string) (RacksView, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return RacksView{}, err
	}
	v := RacksView{Namespace: ns}
	if v.Racks, err = s.gateway.Racks(ctx, ns.ID); err != nil {
		return RacksView{}, err
	}
	return v, nil
}

// RackView is one rack and the namespace's connections, each with the
// tools it offers in the rack counted.
type RackView struct {
	Namespace   Namespace
	Rack        Rack
	Connections []ConnectionState
}

// Rack returns one of a namespace's racks by name.
func (s *Service) Rack(ctx context.Context, a Actor, namespace, name string) (RackView, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return RackView{}, err
	}
	v := RackView{Namespace: ns}
	if v.Rack, err = s.gateway.Rack(ctx, ns.ID, name); err != nil {
		return RackView{}, found(err)
	}
	list, err := s.gateway.ConnectionsInRack(ctx, ns.ID, v.Rack.ID)
	if err != nil {
		return RackView{}, err
	}
	for _, c := range list {
		v.Connections = append(v.Connections, s.stateOf(c))
	}
	return v, nil
}

// AddRack makes an empty rack in a namespace.
func (s *Service) AddRack(ctx context.Context, a Actor, namespace, name string) (Rack, error) {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return Rack{}, err
	}
	r, err := s.gateway.CreateRack(ctx, ns.ID, name)
	if err != nil {
		return Rack{}, err
	}
	s.log.Info("rack added", "by", a.Person.Username, "namespace", ns.Name, "rack", r.Name)
	return r, nil
}

// RemoveRack removes one of a namespace's racks and ends the access tokens
// made for it. The default rack stays.
func (s *Service) RemoveRack(ctx context.Context, a Actor, namespace, name string) error {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return err
	}
	if err := s.gateway.RemoveRack(ctx, ns.ID, name); err != nil {
		return found(err)
	}
	s.log.Info("rack removed", "by", a.Person.Username, "namespace", ns.Name, "rack", name)
	return nil
}
