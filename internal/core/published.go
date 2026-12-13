package core

import (
	"context"

	"github.com/jlrickert/toolrack/internal/gateway"
)

// Published connections.
//
// A person may publish a connection of their own namespace: one they
// added by its address, or one of a relay of theirs. Anybody, signed in or
// not, may then read what it is called, what its owner says it is for, and
// its tools. Any person on the server may add it to a namespace they run,
// and their agents then call its tools through the published connection:
// with its owner's credential, or on its owner's machine. Its owner reads
// who did.
//
// It is the one thing a namespace owns that is shown outside it, and only
// because its owner chose so. An administrator of the server decides
// whether anybody may: until they do, nothing is published, listed or
// served.

type (
	// Published is a published connection as anybody may read it.
	Published = gateway.Published
	// PublishedTool is one of its tools, as its publisher accepted it.
	PublishedTool = gateway.PublishedTool
	// PublishedFilter narrows and pages the published connections.
	PublishedFilter = gateway.PublishedFilter
	// Publishing is what an administrator has decided about publishing.
	Publishing = gateway.Publishing
)

// KindShared is the kind of a connection that was added from a published
// one.
const KindShared = gateway.KindShared

// MaxDescription is how long a published connection's description may be.
const MaxDescription = gateway.MaxDescription

// errSharedPublishesNothing refuses publishing from a shared namespace.
const errSharedPublishesNothing = refusal("A shared namespace publishes nothing: that would tell everybody it exists. Publish from your own namespace.")

// Publish publishes one of the actor's own connections, with what they
// say it is for, or changes that description. It is theirs to decide and
// a change to what the namespace holds: a person does it, or a token they
// let manage, and nothing that came through a rack.
//
// From then on any person on the server may call every tool of the
// connection as its owner does. The adapters say so before it is done.
func (s *Service) Publish(ctx context.Context, a Actor, namespace string, ref ConnectionRef, description string) error {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return err
	}
	if !ns.Personal {
		return errSharedPublishesNothing
	}
	c, err := s.connection(ctx, ns, ref)
	if err != nil {
		return err
	}
	if err := s.gateway.Publish(ctx, ns.ID, c, description); err != nil {
		return found(err)
	}
	s.log.Info("connection published", "by", a.Person.Username, "namespace", ns.Name, "connection", c.Name)
	return nil
}

// Unpublish stops publishing a connection. It is removed from every
// namespace that added it, with what their racks said about it, and the
// number of those is returned.
func (s *Service) Unpublish(ctx context.Context, a Actor, namespace string, ref ConnectionRef) (int, error) {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return 0, err
	}
	id, err := s.find(ctx, ns, ref)
	if err != nil {
		return 0, err
	}
	removed, err := s.gateway.Unpublish(ctx, ns.ID, id)
	if err != nil {
		return 0, found(err)
	}
	s.log.Info("connection no longer published", "by", a.Person.Username, "namespace", ns.Name, "connection", id, "removed_from", removed)
	return removed, nil
}

// PublishedView is a page of the published connections.
type PublishedView struct {
	Connections []Published
	// Total is how many the filter matches.
	Total int
}

// PublishedConnections lists the published connections. It answers
// anybody, signed in or not: what is listed is what its owners chose to
// show everybody. Where publishing is turned off it is ErrNotFound.
func (s *Service) PublishedConnections(ctx context.Context, _ Actor, f PublishedFilter) (PublishedView, error) {
	if s.gateway == nil {
		return PublishedView{}, ErrNotFound
	}
	list, total, err := s.gateway.Published(ctx, f)
	if err != nil {
		return PublishedView{}, found(err)
	}
	return PublishedView{Connections: list, Total: total}, nil
}

// PublishedConnectionView is one published connection with a page of its
// tools.
type PublishedConnectionView struct {
	Connection Published
	Tools      []PublishedTool
	// Total is how many tools the filter matches.
	Total int
	// Into are the namespaces the actor may add it to, by name: the ones
	// they run, but for the one that published it. It is empty for nobody
	// and for an actor who may add nothing.
	Into []string
}

// PublishedConnection returns one published connection by its publisher's
// username and its name there, with its tools. It answers anybody, as
// PublishedConnections does. One that is not published, or whose owner
// stopped, is ErrNotFound, as one nobody has is.
func (s *Service) PublishedConnection(ctx context.Context, a Actor, publisher, name string, f ToolFilter) (PublishedConnectionView, error) {
	if s.gateway == nil {
		return PublishedConnectionView{}, ErrNotFound
	}
	p, tools, total, err := s.gateway.PublishedConnection(ctx, publisher, name, f)
	if err != nil {
		return PublishedConnectionView{}, found(err)
	}
	v := PublishedConnectionView{Connection: p, Tools: tools, Total: total}
	if a.May(Manage) {
		// The namespaces a person runs came with them.
		if a.Person.Username != p.Publisher {
			v.Into = append(v.Into, a.Person.Username)
		}
		for _, m := range a.Person.Shared {
			if ns := (Namespace{Role: m.Role}); ns.Runs() && !m.Frozen {
				v.Into = append(v.Into, m.Name)
			}
		}
	}
	return v, nil
}

// AddPublished adds a published connection to a namespace the actor runs,
// under a name there: the connection's own when none is given. No rack
// includes it yet, so none of its tools is offered. It is a connection of
// the namespace's from then on, of kind KindShared: its racks, modes,
// rules, raises and drafts are the namespace's, and its tools' server and
// credential stay its publisher's.
func (s *Service) AddPublished(ctx context.Context, a Actor, namespace, publisher, connection, name string) (Added, error) {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return Added{}, err
	}
	c, err := s.gateway.AddShared(ctx, ns.ID, publisher, connection, name)
	if err != nil {
		return Added{}, found(err)
	}
	s.log.Info("published connection added", "by", a.Person.Username, "namespace", ns.Name, "connection", c.ID, "source", c.SourceID)
	return Added{Connection: c}, nil
}

// Publishing returns what is decided about publishing, and how many
// connections are published. It names none of them.
func (s *Service) Publishing(ctx context.Context, a Actor) (Publishing, error) {
	if err := s.allow(a, Administer); err != nil {
		return Publishing{}, err
	}
	if s.gateway == nil {
		return Publishing{}, ErrNoGateway
	}
	return s.gateway.Publishing(ctx)
}

// SetPublishing decides whether anybody may publish a connection. Turned
// off, what is published stays marked and is neither listed nor served;
// turned on again, it is as it was.
func (s *Service) SetPublishing(ctx context.Context, a Actor, on bool) error {
	if err := s.allow(a, Administer); err != nil {
		return err
	}
	if s.gateway == nil {
		return ErrNoGateway
	}
	if err := s.gateway.SetPublishing(ctx, on); err != nil {
		return err
	}
	s.log.Info("publishing changed", "by", a.Person.Username, "people_may_publish", on)
	return nil
}
