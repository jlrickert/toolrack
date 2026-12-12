package core

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jlrickert/toolrack/internal/gateway"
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
//   - An access token that cannot manage is served the rack it was made
//     for. An address that names another is ErrRefused, never ignored: the
//     token's holder asked for something it was not given.
//   - A CLI sign-in, a browser session, or an access token made to manage
//     is served the rack the address names, and the person's default rack
//     when the address is empty. A token that manages can already change
//     any of the person's racks, so holding it to one would keep nothing
//     from it.
//
// A rack that does not exist and one in a namespace the actor is not in
// get the same answer, ErrNotFound. The address comes from the request
// that carries the agent's messages and never from one of them, so nothing
// an agent says changes its rack.
func (s *Service) Serve(ctx context.Context, a Actor, address string) (Actor, error) {
	return s.ServeProject(ctx, a, address, "")
}

// ServeProject is Serve for an agent that works in a project: the key
// names it, as the CLI that serves the agent made it. The tools of that
// project's servers are then served beside the rack's, with the modes the
// project's file gives.
//
// A project is a person's own. It is served to that person in a rack of
// their own namespace, and to nobody else: an access token that cannot
// manage is served its rack alone, and a rack of a shared namespace comes
// without it. A key that names no project of theirs serves none, which is
// no error: a project nobody forwards offers nothing. Like the rack, the
// key comes from the request and never from one of an agent's messages.
func (s *Service) ServeProject(ctx context.Context, a Actor, address, project string) (Actor, error) {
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
	if a.Via == ViaToken && a.Token != nil && !a.Token.Manage {
		return s.serveToken(a, namespace, name)
	}
	ns, err := s.authorize(a, Use, namespace)
	if err != nil {
		return Actor{}, err
	}
	if ns.Frozen {
		return Actor{}, ErrFrozen
	}
	if !ns.Uses(name) {
		// A rack a member is not given is, to them, not there.
		return Actor{}, ErrNotFound
	}
	served := Served{Namespace: ns, Name: DefaultRack}
	if name != "" && name != DefaultRack {
		r, err := s.gateway.Rack(ctx, ns.ID, name)
		if err != nil {
			return Actor{}, found(err)
		}
		served.Name, served.id = r.Name, r.ID
	}
	if project != "" && ns.Personal {
		if served.project, err = s.gateway.ProjectID(ctx, ns.ID, project); err != nil {
			return Actor{}, err
		}
	}
	a.rack = &served
	return a, nil
}

// serveToken is Serve for an access token that cannot manage: its rack
// came with it when it was authenticated, so nothing more is read.
func (s *Service) serveToken(a Actor, namespace, name string) (Actor, error) {
	t := a.Token
	if name == "" {
		namespace = t.RackNamespace
	}
	ns, err := s.authorize(a, Use, namespace)
	if err != nil {
		return Actor{}, err
	}
	if ns.Frozen {
		return Actor{}, ErrFrozen
	}
	if t.RackID == 0 {
		// Its rack is gone, and it is served no other.
		return Actor{}, ErrNotFound
	}
	if ns.Name != t.RackNamespace || (name != "" && name != t.Rack) {
		return Actor{}, ErrRefused
	}
	if !ns.Uses(t.Rack) {
		// The rack it was made for is no longer given to its person.
		return Actor{}, ErrNotFound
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
	ns, err := s.tools(a, Use, namespace)
	if err != nil {
		return RacksView{}, err
	}
	v := RacksView{Namespace: ns}
	if v.Racks, err = s.gateway.Racks(ctx, ns.ID); err != nil {
		return RacksView{}, err
	}
	if !ns.Runs() {
		// A member sees the names of the racks they are given. How many
		// tokens were made for one is for those who run the namespace.
		v.Racks = slices.DeleteFunc(v.Racks, func(r Rack) bool { return !ns.Uses(r.Name) })
		for i := range v.Racks {
			v.Racks[i].Tokens = 0
		}
	}
	return v, nil
}

// RackView is one rack and the namespace's connections, each with the
// tools it offers in the rack counted.
type RackView struct {
	Namespace   Namespace
	Rack        Rack
	Connections []ConnectionState
	// Raises are the raises that are live in the rack.
	Raises []Raise
	// Open is the connection that was asked for with the rack, as the
	// rack has it, with a page of its tools. It is nil when none was.
	Open *RackConnectionView
}

// Rack returns one of a namespace's racks by name. open names one
// connection the rack includes, to be returned with the tools of it that f
// chooses, as RackConnection returns them: a rack's page shows the rack
// and one of its connections, opened, in one go. An empty open asks for
// none, and a connection the rack does not include is not found.
func (s *Service) Rack(ctx context.Context, a Actor, namespace, name, open string, f ToolFilter) (RackView, error) {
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
	if v.Raises, err = s.gateway.Raises(ctx, ns.ID, v.Rack.ID); err != nil {
		return RackView{}, err
	}
	if open == "" {
		return v, nil
	}
	i := slices.IndexFunc(list, func(c Connection) bool { return c.Name == open && c.Included() })
	if i < 0 {
		return RackView{}, ErrNotFound
	}
	in := RackConnectionView{Namespace: ns, Rack: v.Rack, Connection: s.stateOf(list[i])}
	if in.Tools, in.Total, err = s.gateway.Tools(ctx, ns.ID, list[i].ID, v.Rack.ID, f); err != nil {
		return RackView{}, found(err)
	}
	if list[i].Kind == KindHosted {
		if in.Allowed, err = s.gateway.AccessTo(ctx, a.Person.ID, list[i].Connector); err != nil {
			return RackView{}, err
		}
	}
	v.Open = &in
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

// rackID finds one of a namespace's racks by name for the engine, which
// knows the default rack as zero.
func (s *Service) rackID(ctx context.Context, ns Namespace, name string) (int64, error) {
	if name == "" || name == DefaultRack {
		return 0, nil
	}
	r, err := s.gateway.Rack(ctx, ns.ID, name)
	if err != nil {
		return 0, found(err)
	}
	return r.ID, nil
}

// IncludeConnection puts one of a namespace's connections in a rack with a
// starting mode: the mode every tool of it has there until the tool is
// given its own. For a connection the rack already includes it sets the
// starting mode again, which also takes in the tools the server added
// since.
func (s *Service) IncludeConnection(ctx context.Context, a Actor, namespace, rack string, ref ConnectionRef, mode string) error {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return err
	}
	id, err := s.find(ctx, ns, ref)
	if err != nil {
		return err
	}
	rackID, err := s.rackID(ctx, ns, rack)
	if err != nil {
		return err
	}
	if err := s.gateway.IncludeConnection(ctx, ns.ID, rackID, id, mode); err != nil {
		return found(err)
	}
	s.log.Info("connection included in a rack", "by", a.Person.Username, "namespace", ns.Name, "connection", id, "rack", cmp.Or(rack, DefaultRack), "mode", mode)
	return nil
}

// ExcludeConnection takes a connection out of a rack, with the settings
// its tools had there. An agent served the rack no longer sees any of
// them.
func (s *Service) ExcludeConnection(ctx context.Context, a Actor, namespace, rack string, ref ConnectionRef) error {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return err
	}
	id, err := s.find(ctx, ns, ref)
	if err != nil {
		return err
	}
	rackID, err := s.rackID(ctx, ns, rack)
	if err != nil {
		return err
	}
	if err := s.gateway.ExcludeConnection(ctx, ns.ID, rackID, id); err != nil {
		return found(err)
	}
	s.log.Info("connection taken out of a rack", "by", a.Person.Username, "namespace", ns.Name, "connection", id, "rack", cmp.Or(rack, DefaultRack))
	return nil
}

// RackConnectionView is one connection as a rack has it: the tools a filter
// chose, each with its setting and the mode a call to it meets there.
type RackConnectionView struct {
	Namespace  Namespace
	Rack       Rack
	Connection ConnectionState
	// Tools are the tools the filter chose, and Total how many it matches.
	Tools []Tool
	Total int
	// Allowed says which features of a hosted connection's connector the
	// actor may use.
	Allowed Access
}

// RackConnection returns one of a rack's connections with a page of its
// tools. A connection the rack does not include is not found: it is
// included first.
func (s *Service) RackConnection(ctx context.Context, a Actor, namespace, rack string, ref ConnectionRef, f ToolFilter) (RackConnectionView, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return RackConnectionView{}, err
	}
	v := RackConnectionView{Namespace: ns}
	if v.Rack, err = s.gateway.Rack(ctx, ns.ID, cmp.Or(rack, DefaultRack)); err != nil {
		return RackConnectionView{}, found(err)
	}
	var c Connection
	if ref.Name != "" {
		c, err = s.gateway.ConnectionByNameInRack(ctx, ns.ID, v.Rack.ID, ref.Name)
	} else {
		c, err = s.gateway.ConnectionInRack(ctx, ns.ID, v.Rack.ID, ref.ID)
	}
	if err != nil {
		return RackConnectionView{}, found(err)
	}
	if !c.Included() {
		return RackConnectionView{}, ErrNotFound
	}
	v.Connection = s.stateOf(c)
	if v.Tools, v.Total, err = s.gateway.Tools(ctx, ns.ID, c.ID, v.Rack.ID, f); err != nil {
		return RackConnectionView{}, found(err)
	}
	if c.Kind == KindHosted {
		if v.Allowed, err = s.gateway.AccessTo(ctx, a.Person.ID, c.Connector); err != nil {
			return RackConnectionView{}, err
		}
	}
	return v, nil
}

// How long a raise lasts when nothing says, and the most it may.
const (
	DefaultRaise = gateway.DefaultRaise
	MaxRaise     = gateway.MaxRaise
)

// Raise makes calls to the named tools run at once in a rack for d, where
// they would have needed a draft, and returns the rack's live raises. tools
// are the names an agent knows them by, and d zero is DefaultRaise.
//
// It is a managing act: a person's, or an access token's that was made to
// manage. Nothing that comes through the agent endpoint has it, so an
// agent never raises its own tools.
func (s *Service) Raise(ctx context.Context, a Actor, namespace, rack string, tools []string, d time.Duration) ([]Raise, error) {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return nil, err
	}
	rackID, err := s.rackID(ctx, ns, rack)
	if err != nil {
		return nil, err
	}
	live, err := s.gateway.Raise(ctx, ns.ID, rackID, a.Person.ID, tools, d)
	if err != nil {
		return nil, found(err)
	}
	s.log.Info("tools raised in a rack", "by", a.Person.Username, "namespace", ns.Name, "rack", cmp.Or(rack, DefaultRack), "tools", len(tools), "for", cmp.Or(d, DefaultRaise).String())
	return live, nil
}

// Raises lists the raises that are live in a rack.
func (s *Service) Raises(ctx context.Context, a Actor, namespace, rack string) ([]Raise, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return nil, err
	}
	rackID, err := s.rackID(ctx, ns, rack)
	if err != nil {
		return nil, err
	}
	live, err := s.gateway.Raises(ctx, ns.ID, rackID)
	return live, found(err)
}

// EndRaises ends the raises of the named tools in a rack, or every raise
// there when tools is nil, and returns how many it ended.
func (s *Service) EndRaises(ctx context.Context, a Actor, namespace, rack string, tools []string) (int, error) {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return 0, err
	}
	rackID, err := s.rackID(ctx, ns, rack)
	if err != nil {
		return 0, err
	}
	n, err := s.gateway.EndRaises(ctx, ns.ID, rackID, tools)
	if err != nil {
		return 0, found(err)
	}
	s.log.Info("raises ended in a rack", "by", a.Person.Username, "namespace", ns.Name, "rack", cmp.Or(rack, DefaultRack), "ended", n)
	return int(n), nil
}
