package core

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/jlrickert/toolrack/internal/gateway"
)

// What a namespace holds: its connections, their tools, and the calls made
// through them.

// ConnectionState is a connection and whether it can be used right now,
// which only a connection behind a relay can fail.
type ConnectionState struct {
	Connection
	Online bool
}

func (s *Service) stateOf(c Connection) ConnectionState {
	return ConnectionState{Connection: c, Online: s.gateway.Online(c)}
}

// NamespaceView is a namespace at a glance.
type NamespaceView struct {
	Namespace   Namespace
	Connections []ConnectionState
	// Relays are the actor's own connected relays and what they offer. A
	// relay is a person's, whichever namespace is being looked at.
	Relays []RelayInfo
	// CanStoreCredentials is false when the server has no key to seal a
	// credential with.
	CanStoreCredentials bool
}

// Namespace returns what a namespace holds: its connections with their
// state, and the relays its reader has connected.
func (s *Service) Namespace(ctx context.Context, a Actor, namespace string) (NamespaceView, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return NamespaceView{}, err
	}
	v := NamespaceView{Namespace: ns, CanStoreCredentials: s.gateway.CanStoreCredentials()}
	list, err := s.gateway.Connections(ctx, ns.ID)
	if err != nil {
		return NamespaceView{}, err
	}
	for _, c := range list {
		v.Connections = append(v.Connections, s.stateOf(c))
	}
	if v.Relays, err = s.gateway.Relays(ctx, a.Person.ID); err != nil {
		return NamespaceView{}, err
	}
	return v, nil
}

// ConnectionRef names one of a namespace's connections: by the id a page
// carries, or by the name a person types. The zero value names none.
type ConnectionRef struct {
	ID   int64
	Name string
}

// ByID names a connection by its id.
func ByID(id int64) ConnectionRef { return ConnectionRef{ID: id} }

// ByName names a connection by its name in its namespace.
func ByName(name string) ConnectionRef { return ConnectionRef{Name: name} }

// find returns the id a reference names in a namespace. A name is looked
// up; an id is taken as given, because every engine method asks for the
// namespace with it and finds nothing for an id that is not the
// namespace's.
func (s *Service) find(ctx context.Context, ns Namespace, ref ConnectionRef) (int64, error) {
	if ref.Name == "" {
		return ref.ID, nil
	}
	c, err := s.connection(ctx, ns, ref)
	return c.ID, err
}

// connection returns the connection a reference names in a namespace, in
// one lookup whichever way it is named.
func (s *Service) connection(ctx context.Context, ns Namespace, ref ConnectionRef) (Connection, error) {
	var (
		c   Connection
		err error
	)
	if ref.Name != "" {
		c, err = s.gateway.ConnectionByName(ctx, ns.ID, ref.Name)
	} else {
		c, err = s.gateway.Connection(ctx, ns.ID, ref.ID)
	}
	return c, found(err)
}

// ConnectionView is one connection with a page of its tools.
type ConnectionView struct {
	Connection ConnectionState
	// Tools are the tools the filter chose, and Total how many it matches.
	Tools []Tool
	Total int
	// Changed are tools whose definition changed since it was accepted,
	// with both definitions. At most ChangedShown of them.
	Changed             []Tool
	CanStoreCredentials bool
}

// ChangedShown is how many changed tools a ConnectionView carries.
const ChangedShown = 20

// Connection returns one connection, the tools a filter chooses, and the
// tools that wait for their changed definition to be read.
func (s *Service) Connection(ctx context.Context, a Actor, namespace string, ref ConnectionRef, f ToolFilter) (ConnectionView, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return ConnectionView{}, err
	}
	c, err := s.connection(ctx, ns, ref)
	if err != nil {
		return ConnectionView{}, err
	}
	id := c.ID
	v := ConnectionView{Connection: s.stateOf(c), CanStoreCredentials: s.gateway.CanStoreCredentials()}
	if v.Tools, v.Total, err = s.gateway.Tools(ctx, ns.ID, id, f); err != nil {
		return ConnectionView{}, found(err)
	}
	if v.Changed, _, err = s.gateway.Tools(ctx, ns.ID, id, ToolFilter{State: StateChanged, Limit: ChangedShown}); err != nil {
		return ConnectionView{}, found(err)
	}
	return v, nil
}

// Added is a connection that was added. Its tools are listed at once; when
// that fails the connection stays, and ListErr says why.
type Added struct {
	Connection Connection
	ListErr    error
}

// AddConnection adds a connection to a server by its address and lists its
// tools. Every tool starts hidden.
func (s *Service) AddConnection(ctx context.Context, a Actor, namespace string, n NewConnection) (Added, error) {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return Added{}, err
	}
	c, err := s.gateway.CreateConnection(ctx, ns.ID, n)
	if err != nil {
		return Added{}, err
	}
	s.log.Info("connection added", "by", a.Person.Username, "namespace", ns.Name, "connection", c.ID)
	return s.listed(ctx, ns, c), nil
}

// AddRelayConnection adds a connection to a server one of the actor's own
// relays offers. A relay offers, and only its person adds. A relay is a
// person's, so the namespace it is added to is their own.
func (s *Service) AddRelayConnection(ctx context.Context, a Actor, namespace, name, relay, server string) (Added, error) {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return Added{}, err
	}
	c, err := s.gateway.AddRelayConnection(ctx, a.Person.ID, name, relay, server)
	if err != nil {
		return Added{}, found(err)
	}
	s.log.Info("connection added", "by", a.Person.Username, "namespace", ns.Name, "connection", c.ID, "relay", relay)
	return s.listed(ctx, ns, c), nil
}

func (s *Service) listed(ctx context.Context, ns Namespace, c Connection) Added {
	_, err := s.gateway.Refresh(ctx, ns.ID, c.ID)
	return Added{Connection: c, ListErr: err}
}

// DisconnectRelay drops one of the actor's connected relays. One that left
// by itself meanwhile is what was asked for.
func (s *Service) DisconnectRelay(_ context.Context, a Actor, name string) error {
	if _, err := s.tools(a, Manage, Own); err != nil {
		return err
	}
	if err := found(s.gateway.DisconnectRelay(a.Person.ID, name)); !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

// RefreshConnection lists a connection's tools again.
func (s *Service) RefreshConnection(ctx context.Context, a Actor, namespace string, ref ConnectionRef) (Refreshed, error) {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return Refreshed{}, err
	}
	id, err := s.find(ctx, ns, ref)
	if err != nil {
		return Refreshed{}, err
	}
	r, err := s.gateway.Refresh(ctx, ns.ID, id)
	return r, found(err)
}

// SetCredential replaces how a connection signs in to its server. The
// secret is sealed and nothing returns it.
func (s *Service) SetCredential(ctx context.Context, a Actor, namespace string, ref ConnectionRef, cred Credential) error {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return err
	}
	id, err := s.find(ctx, ns, ref)
	if err != nil {
		return err
	}
	return found(s.gateway.SetCredential(ctx, ns.ID, id, cred))
}

// RemoveConnection removes a connection, its tools and its credential.
func (s *Service) RemoveConnection(ctx context.Context, a Actor, namespace string, ref ConnectionRef) error {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return err
	}
	id, err := s.find(ctx, ns, ref)
	if err != nil {
		return err
	}
	return found(s.gateway.RemoveConnection(ctx, ns.ID, id))
}

// ToolChanges is one batch of decisions about a connection's tools.
type ToolChanges struct {
	// Modes gives tools a mode. Each names the definition its reader saw.
	Modes []ModeChange
	// Accept takes the new definition of tools that changed.
	Accept []Seen
}

// ToolsChanged says what a batch did.
type ToolsChanged struct {
	// Changed is how many modes were set. Stale is how many decisions were
	// left alone because the tool's definition changed after it was read.
	Changed, Stale int
}

// ChangeTools sets modes and accepts changed definitions in one batch. A
// decision made about a definition that has since changed is not applied:
// what was read is not what would be turned on.
func (s *Service) ChangeTools(ctx context.Context, a Actor, namespace string, ref ConnectionRef, ch ToolChanges) (ToolsChanged, error) {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return ToolsChanged{}, err
	}
	id, err := s.find(ctx, ns, ref)
	if err != nil {
		return ToolsChanged{}, err
	}
	var out ToolsChanged
	for _, seen := range ch.Accept {
		if err := s.gateway.Accept(ctx, ns.ID, id, seen); err != nil {
			return out, found(err)
		}
	}
	if len(ch.Modes) > 0 || len(ch.Accept) == 0 {
		if out.Changed, out.Stale, err = s.gateway.SetModes(ctx, ns.ID, id, ch.Modes); err != nil {
			return out, found(err)
		}
	}
	s.log.Info("tools changed", "by", a.Person.Username, "namespace", ns.Name, "connection", id,
		"accepted", len(ch.Accept), "changed", out.Changed, "stale", out.Stale)
	return out, nil
}

// OfferedTools lists the tools an agent acting for the actor is offered in
// a namespace right now.
func (s *Service) OfferedTools(ctx context.Context, a Actor, namespace string) ([]Tool, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return nil, err
	}
	return s.gateway.OfferedTools(ctx, ns.ID)
}

// CallTool runs the tool an agent knows as fullName and records the call:
// for which namespace, by whom, and with which credential.
func (s *Service) CallTool(ctx context.Context, a Actor, namespace, fullName string, args json.RawMessage) (*mcp.CallToolResult, error) {
	ns, err := s.tools(a, Call, namespace)
	if err != nil {
		return nil, err
	}
	return s.gateway.Call(ctx, ns.ID, a.caller(), fullName, args)
}

// errRelayNeedsCLI refuses a relay that did not sign in as the CLI does.
const errRelayNeedsCLI = refusal("A relay signs in with `toolrack login`. An access token cannot run one.")

// AttachRelay connects a relay that calls itself name for the actor. Only
// a CLI sign-in may run one: it says "this machine is me", and a relay puts
// that machine's servers in front of the person's agents.
func (s *Service) AttachRelay(a Actor, name string, link RelayLink) (*Relay, error) {
	if s.gateway == nil {
		return nil, ErrNoGateway
	}
	if a.Via != ViaCLI || a.Rack {
		return nil, errRelayNeedsCLI
	}
	return s.gateway.AttachRelay(a.Person.ID, name, link)
}

// CallRecord is one call made through a namespace's connections.
type CallRecord = gateway.CallRecord

// CallFilter narrows a list of calls, and CallCursor is where a page of
// them ended.
type (
	CallFilter = gateway.CallFilter
	CallCursor = gateway.CallCursor
)

// The outcomes of a call.
const (
	OutcomeOK        = gateway.OutcomeOK
	OutcomeToolError = gateway.OutcomeToolError
	OutcomeFailed    = gateway.OutcomeFailed
)

// What made a call: an access token, or a machine's CLI sign-in.
const (
	CredentialToken = gateway.CredentialToken
	CredentialCLI   = gateway.CredentialCLI
)

// CallsView is a page of a namespace's calls, newest first.
type CallsView struct {
	Namespace Namespace
	Calls     []CallRecord
	// Next is where the next page starts, or nil when this is the last.
	Next *CallCursor
}

// Calls lists the calls made through a namespace's connections: which tool,
// through which connection, by whom and with which credential, how it
// ended and how long it took. Nothing of a call's arguments or result is
// kept, so nothing of them is here.
func (s *Service) Calls(ctx context.Context, a Actor, namespace string, f CallFilter) (CallsView, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return CallsView{}, err
	}
	v := CallsView{Namespace: ns}
	if v.Calls, v.Next, err = s.gateway.Calls(ctx, ns.ID, f); err != nil {
		return CallsView{}, err
	}
	return v, nil
}
