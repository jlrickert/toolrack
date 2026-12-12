package core

import (
	"context"
	"errors"
	"strings"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/gateway"
)

// Via is how an actor signed in.
type Via int

const (
	// ViaSession is a person signed in with a browser.
	ViaSession Via = iota + 1
	// ViaCLI is a person signed in with the CLI. It acts as the person.
	ViaCLI
	// ViaToken is an access token a person made. It is narrower than its
	// maker: it reads and calls, and manages only when granted.
	ViaToken
)

// Actor is who asks for a workflow, and how they came to be asking.
type Actor struct {
	// Person is the account that acts, or that the credential acts for.
	Person Person
	// Via is how they signed in. Zero means nobody is signed in.
	Via Via
	// rack is the rack a request made through the agent endpoint is
	// served, and nil for any other request. Only Serve sets it. Whoever
	// the request is from, what comes that way reads and calls and nothing
	// more: an agent never widens what it was given.
	rack *Served
	// Session, Token and CLI are the credential, by Via. The other two are
	// nil.
	Session *Session
	Token   *Token
	CLI     *CLISignIn
}

// SignedIn reports whether there is an actor at all.
func (a Actor) SignedIn() bool { return a.Via != 0 }

// ByCredential reports whether the actor presented something a program
// holds, an access token or the CLI's secret, and not a browser's session.
func (a Actor) ByCredential() bool { return a.Via == ViaCLI || a.Via == ViaToken }

// Served is the one rack a request through the agent endpoint is served.
type Served struct {
	// Namespace is the rack's namespace.
	Namespace Namespace
	// Name is the rack's name in it.
	Name string
	// id is the rack's id, or zero for the namespace's default rack.
	id int64
	// project is the project the agent works in, or zero: its servers'
	// tools are served beside the rack's.
	project int64
}

// Address is the rack as a person writes it: @namespace/rack.
func (r Served) Address() string { return "@" + r.Namespace.Name + "/" + r.Name }

// Rack returns the rack the actor is served, and false for an actor that
// did not come through the agent endpoint.
func (a Actor) Rack() (Served, bool) {
	if a.rack == nil {
		return Served{}, false
	}
	return *a.rack, true
}

// ThroughRack reports whether the actor came through the agent endpoint.
func (a Actor) ThroughRack() bool { return a.rack != nil }

// asPerson reports whether the actor has the person's own standing: a
// browser session or a CLI sign-in, and not through a rack.
func (a Actor) asPerson() bool { return a.rack == nil && (a.Via == ViaSession || a.Via == ViaCLI) }

// managing reports whether the actor is an access token its maker let
// manage, used somewhere other than the agent endpoint.
func (a Actor) managing() bool {
	return a.rack == nil && a.Via == ViaToken && a.Token != nil && a.Token.Manage
}

// Action is a kind of thing an actor asks to do. Every workflow names one.
type Action int

const (
	// Use is being in a namespace: opening it, seeing the names of its
	// racks and of its members, and being served a rack. Every member of
	// a shared namespace may.
	Use Action = iota + 1
	// Read sees what a namespace holds: its connections, their tools, its
	// drafts and its record of calls.
	Read
	// Call runs a tool.
	Call
	// Manage changes what a namespace holds: its connections, their
	// credentials, and which tools are offered.
	Manage
	// Widen makes a credential, or gives one more than it had.
	Widen
	// Account changes the person's own sign-ins and password, and answers
	// for them when a CLI asks to sign in.
	Account
	// Administer runs the service: other people's accounts.
	Administer
)

// May reports whether the actor may take an action, by how they signed in
// and what they are. It is the only place that says so.
//
//	              session   CLI    token       through a rack
//	Use, Read, Call yes     yes    yes             yes
//	Manage          yes     yes    if granted      never
//	Widen           yes     yes    if granted      never
//	Account         yes     yes    never           never
//	Administer     admin   admin   never           never
//
// "If granted" is the token's Manage, which its maker sets when making it.
// The last column is what keeps an agent from widening itself: a request
// through the agent endpoint reads and calls, whoever it is from and
// whatever their token was granted.
func (a Actor) May(act Action) bool {
	if !a.SignedIn() {
		return false
	}
	switch act {
	case Use, Read, Call:
		return true
	case Manage, Widen:
		return a.asPerson() || a.managing()
	case Account:
		return a.asPerson()
	case Administer:
		return a.asPerson() && a.Person.Admin()
	}
	return false
}

// Own names the actor's own namespace wherever a workflow takes a
// namespace's name.
const Own = ""

// Namespace is a namespace an actor may act in.
type Namespace struct {
	ID   int64
	Name string
	// Personal is true for a person's own namespace.
	Personal bool
	// Role is the actor's role in a shared namespace: owner, administrator
	// or member. It is empty in a personal one.
	Role string
	// Given are the names of the racks a plain member of a shared
	// namespace is given by its policies. It is empty for anybody else,
	// who uses every rack of the namespace.
	Given []string
	// Frozen is true while a shared namespace is frozen: it is read, and
	// nothing in it is changed or served to an agent.
	Frozen bool
}

// Shared reports whether the namespace has members: it is nobody's own.
func (n Namespace) Shared() bool { return !n.Personal }

// Owner reports whether the actor may remove the namespace. A personal
// namespace is never removed: it goes with its person.
func (n Namespace) Owner() bool { return n.Role == auth.RoleOwner }

// Runs reports whether the actor runs the namespace: it is their own, or
// they are an owner or an administrator of it. Only somebody who runs a
// namespace changes what it holds or makes a credential for it.
func (n Namespace) Runs() bool {
	return n.Personal || n.Role == auth.RoleOwner || n.Role == auth.RoleAdministrator
}

// authorize is the one question every workflow asks first: may this actor
// take this action in this namespace? It answers with the namespace, so no
// caller finds one another way.
//
// A person is in their own namespace, which carries their username, and in
// the shared namespaces they are a member of, which came with them when
// they were authenticated. Being an administrator of the server puts
// nobody in a namespace. A namespace the actor is not in and one that does
// not exist get the same answer, ErrNotFound: nobody outside a namespace
// can tell it is there.
//
// In a shared namespace the role narrows what May allows and never widens
// it. An owner or an administrator does what a person does in their own
// namespace. A member uses it: they open it, see its racks' names and its
// members, are served a rack and call its tools, and leave. What it holds
// is not theirs to read, and they change nothing in it.
//
// A frozen namespace is read as before, and left. Nothing in it is
// changed and no credential is made for it: Manage and Widen answer
// ErrFrozen, to somebody who could otherwise have done them.
func (s *Service) authorize(a Actor, act Action, namespace string) (Namespace, error) {
	ns, err := s.enter(a, act, namespace)
	if err != nil {
		return Namespace{}, err
	}
	if ns.Frozen && (act == Manage || act == Widen) {
		return Namespace{}, ErrFrozen
	}
	return ns, nil
}

// enter is authorize without what a frozen namespace refuses. Only the
// removal of a namespace asks it: an owner removes a frozen one.
func (s *Service) enter(a Actor, act Action, namespace string) (Namespace, error) {
	if !a.SignedIn() {
		return Namespace{}, ErrNotSignedIn
	}
	ns := Namespace{ID: a.Person.NamespaceID, Name: a.Person.Username, Personal: true}
	if namespace != Own && namespace != a.Person.Username {
		m, ok := membership(a.Person, namespace)
		if !ok {
			return Namespace{}, ErrNotFound
		}
		ns = Namespace{ID: m.NamespaceID, Name: m.Name, Role: m.Role, Frozen: m.Frozen}
		if !ns.Runs() {
			ns.Given = m.Racks
		}
	}
	if !a.May(act) {
		return Namespace{}, ErrRefused
	}
	if (act == Read || act == Manage || act == Widen) && !ns.Runs() {
		return Namespace{}, ErrRefused
	}
	return ns, nil
}

// membership finds a shared namespace a person is in by its name.
func membership(p Person, name string) (auth.Membership, bool) {
	for _, m := range p.Shared {
		if m.Name == name {
			return m, true
		}
	}
	return auth.Membership{}, false
}

// Open returns a namespace by its name, for an actor who is in it. It is
// what a door asks when it needs to know only that the namespace is there
// for whoever is asking, and what it is called.
func (s *Service) Open(_ context.Context, a Actor, namespace string) (Namespace, error) {
	return s.authorize(a, Use, namespace)
}

// allow is authorize for a workflow that is about the actor and no
// namespace.
func (s *Service) allow(a Actor, act Action) error {
	_, err := s.authorize(a, act, Own)
	return err
}

// tools is authorize for a workflow that needs the gateway.
func (s *Service) tools(a Actor, act Action, namespace string) (Namespace, error) {
	if s.gateway == nil {
		return Namespace{}, ErrNoGateway
	}
	return s.authorize(a, act, namespace)
}

// Authenticate returns the actor a presented credential stands for: an
// access token or the CLI's secret, told apart by prefix. Anything that is
// not one, has ended, or belongs to a disabled account is
// ErrInvalidCredential.
func (s *Service) Authenticate(ctx context.Context, presented string) (Actor, error) {
	if strings.HasPrefix(presented, auth.CLISecretPrefix) {
		c, person, err := s.accounts.AuthenticateCLISession(ctx, presented)
		if err != nil {
			return Actor{}, invalid(err)
		}
		return Actor{Person: person, Via: ViaCLI, CLI: &c}, nil
	}
	tok, person, err := s.accounts.AuthenticateToken(ctx, presented)
	if err != nil {
		return Actor{}, invalid(err)
	}
	return Actor{Person: person, Via: ViaToken, Token: &tok}, nil
}

func invalid(err error) error {
	if errors.Is(err, auth.ErrInvalidToken) {
		return ErrInvalidCredential
	}
	return err
}

// Browser returns the actor behind a browser's session value, or
// ErrNotFound when the session has ended, was never one, or belongs to a
// disabled account.
func (s *Service) Browser(ctx context.Context, session string) (Actor, error) {
	sess, person, err := s.accounts.SessionByCookie(ctx, session)
	if err != nil {
		return Actor{}, found(err)
	}
	return Actor{Person: person, Via: ViaSession, Session: &sess}, nil
}

// caller is the actor as a call record names them.
func (a Actor) caller() gateway.Caller {
	c := gateway.Caller{UserID: a.Person.ID}
	if a.Token != nil {
		c.TokenID = a.Token.ID
	}
	if a.CLI != nil {
		c.CLISessionID = a.CLI.ID
	}
	if a.rack != nil {
		c.ProjectID = a.rack.project
	}
	return c
}
