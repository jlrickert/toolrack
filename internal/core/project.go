package core

import (
	"context"

	"github.com/jlrickert/toolrack/internal/gateway"
)

// Projects: the directories on a person's machine whose own MCP servers
// the CLI forwards while an agent works there.
//
// A project's file sets the modes of the project's own tools, and so is the
// one thing that sets a mode without a person at a page. It reaches no
// further: a project's connections are apart from every other, no workflow
// here changes one, and they are offered only to a request that names the
// project beside its rack.

type (
	// Project is one of a namespace's projects.
	Project = gateway.Project
	// ProjectServer is one server of a project, with its tools.
	ProjectServer = gateway.ProjectServer
	// ProjectName is how a relay names the project it forwards.
	ProjectName = gateway.ProjectName
	// ProjectDeclaration is what a project's relay says of its servers.
	ProjectDeclaration = gateway.Declaration
)

// ErrTooManyProjects: the person has as many projects remembered as one
// person can have.
var ErrTooManyProjects = gateway.ErrTooManyProjects

// AttachProject connects the relay that forwards one project's servers
// for the actor, and returns the credential it came with. It asks what a
// relay asks: a credential made for an agent forwards nothing.
func (s *Service) AttachProject(ctx context.Context, a Actor, p ProjectName, link RelayLink) (*Relay, RelayCredential, error) {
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
	r, err := s.gateway.AttachProject(ctx, a.Person.ID, p, link)
	if err == nil {
		s.log.Info("a project is forwarded", "by", a.Person.Username, "project", p.Key)
	}
	return r, by, err
}

// ProjectsView is a namespace's projects, the one forwarded last first.
type ProjectsView struct {
	Namespace Namespace
	Projects  []Project
}

// Projects lists a namespace's projects.
func (s *Service) Projects(ctx context.Context, a Actor, namespace string) (ProjectsView, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return ProjectsView{}, err
	}
	v := ProjectsView{Namespace: ns}
	if v.Projects, err = s.gateway.Projects(ctx, ns.ID); err != nil {
		return ProjectsView{}, err
	}
	return v, nil
}

// ProjectView is one project, its servers, and each server's tools with
// the mode the project's file gives.
type ProjectView struct {
	Namespace Namespace
	Project   Project
	Servers   []ProjectServer
}

// Project returns one of a namespace's projects by its key.
func (s *Service) Project(ctx context.Context, a Actor, namespace, key string) (ProjectView, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return ProjectView{}, err
	}
	v := ProjectView{Namespace: ns}
	if v.Project, v.Servers, err = s.gateway.Project(ctx, ns.ID, key); err != nil {
		return ProjectView{}, found(err)
	}
	return v, nil
}

// ForgetProject removes a project with its servers and their tools, and
// stops the relay that forwards it.
func (s *Service) ForgetProject(ctx context.Context, a Actor, namespace, key string) error {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return err
	}
	if err := s.gateway.ForgetProject(ctx, ns.ID, key); err != nil {
		return found(err)
	}
	s.log.Info("a project was forgotten", "by", a.Person.Username, "namespace", ns.Name, "project", key)
	return nil
}
