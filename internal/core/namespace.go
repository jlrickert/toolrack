package core

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"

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
	// Connectors are the connector services the actor may add a hosted
	// connection to, each with the connection that already uses it.
	Connectors []ConnectorOffer
	// CanStoreCredentials is false when the server has no key to seal a
	// credential with.
	CanStoreCredentials bool
	// Publishing says whether people publish connections on this server,
	// for the reader to browse and add from.
	Publishing bool
}

// Namespace returns what a namespace holds: its connections with their
// state, and the hosted services its reader may add one from.
func (s *Service) Namespace(ctx context.Context, a Actor, namespace string) (NamespaceView, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return NamespaceView{}, err
	}
	// Whether people publish came with the person.
	v := NamespaceView{Namespace: ns, CanStoreCredentials: s.gateway.CanStoreCredentials(), Publishing: a.Person.Publishing}
	list, err := s.gateway.Connections(ctx, ns.ID)
	if err != nil {
		return NamespaceView{}, err
	}
	for _, c := range list {
		v.Connections = append(v.Connections, s.stateOf(c))
	}
	// A connector reaches a person's own account somewhere, so only their
	// own namespace is offered one.
	if !ns.Personal {
		return v, nil
	}
	if v.Connectors, err = s.gateway.ConnectorOffers(ctx, a.Person.ID); err != nil {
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
	// Rack is the rack the tools' modes, and the connection's count of
	// offered tools, are read for. Racks are the namespace's, the default
	// first, and In those of them that include the connection, each with
	// its starting mode there.
	Rack  Rack
	Racks []Rack
	In    map[int64]string
	// Setup is where a hosted connection's account stands, and nil for any
	// other connection. Allowed says which of its tools' features the
	// actor may use.
	Setup   *Setup
	Allowed Access
	// Publishable says the actor may publish the connection, now or once
	// publishing is turned on: it is one added by its address or of a
	// relay, in their own namespace.
	Publishable bool
}

// ChangedShown is how many changed tools a ConnectionView carries.
const ChangedShown = 20

// Connection returns one connection, the tools a filter chooses with the
// mode each has in a rack, and the tools that wait for their changed
// definition to be read. rack names one of the namespace's racks; empty is
// the default.
func (s *Service) Connection(ctx context.Context, a Actor, namespace string, ref ConnectionRef, rack string, f ToolFilter) (ConnectionView, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return ConnectionView{}, err
	}
	v := ConnectionView{CanStoreCredentials: s.gateway.CanStoreCredentials()}
	if v.Racks, err = s.gateway.Racks(ctx, ns.ID); err != nil {
		return ConnectionView{}, err
	}
	if rack == "" {
		rack = DefaultRack
	}
	i := slices.IndexFunc(v.Racks, func(r Rack) bool { return r.Name == rack })
	if i < 0 {
		return ConnectionView{}, ErrNotFound
	}
	v.Rack = v.Racks[i]
	var c Connection
	if ref.Name != "" {
		c, err = s.gateway.ConnectionByNameInRack(ctx, ns.ID, v.Rack.ID, ref.Name)
	} else {
		c, err = s.gateway.ConnectionInRack(ctx, ns.ID, v.Rack.ID, ref.ID)
	}
	if err != nil {
		return ConnectionView{}, found(err)
	}
	v.Connection = s.stateOf(c)
	v.Publishable = ns.Personal && (c.Kind == KindRemote || c.Kind == KindRelay)
	if v.In, err = s.gateway.RacksIncluding(ctx, ns.ID, c.ID); err != nil {
		return ConnectionView{}, err
	}
	if v.Tools, v.Total, err = s.gateway.Tools(ctx, ns.ID, c.ID, v.Rack.ID, f); err != nil {
		return ConnectionView{}, found(err)
	}
	if v.Changed, _, err = s.gateway.Tools(ctx, ns.ID, c.ID, v.Rack.ID, ToolFilter{State: StateChanged, Limit: ChangedShown}); err != nil {
		return ConnectionView{}, found(err)
	}
	if c.Kind == KindHosted {
		setup, err := s.gateway.ConnectionSetup(ctx, ns.ID, c.ID, a.Person.ID)
		if err != nil {
			return ConnectionView{}, found(err)
		}
		v.Setup = &setup
		if v.Allowed, err = s.gateway.AccessTo(ctx, a.Person.ID, c.Connector); err != nil {
			return ConnectionView{}, err
		}
	}
	return v, nil
}

// ToolView is one tool of a connection: everything its server says about
// it, and its mode in a rack.
type ToolView struct {
	Namespace Namespace
	Tool      Tool
	// Allowed says which features of a hosted connection's connector the
	// actor may use.
	Allowed Access
}

// Tool returns one tool of a connection by its id, with the mode it has in
// a rack. rack names one of the namespace's racks; empty is the default.
func (s *Service) Tool(ctx context.Context, a Actor, namespace string, ref ConnectionRef, rack string, tool int64) (ToolView, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return ToolView{}, err
	}
	id, err := s.find(ctx, ns, ref)
	if err != nil {
		return ToolView{}, err
	}
	rackID, err := s.rackID(ctx, ns, rack)
	if err != nil {
		return ToolView{}, err
	}
	v := ToolView{Namespace: ns}
	if v.Tool, err = s.gateway.Tool(ctx, ns.ID, id, rackID, tool); err != nil {
		return ToolView{}, found(err)
	}
	if v.Tool.Connector != "" {
		if v.Allowed, err = s.gateway.AccessTo(ctx, a.Person.ID, v.Tool.Connector); err != nil {
			return ToolView{}, err
		}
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
// tools. No rack includes it yet, so none of them is offered.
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

// What a shared namespace is told when it is asked to take what is a
// person's.
const (
	errRelaysArePersonal     = refusal("A relay runs on one person's machine, so its servers are added to that person's own namespace. A shared namespace takes connections to servers by their address.")
	errConnectorsArePersonal = refusal("A hosted service reaches one person's account, so it is added to that person's own namespace. A shared namespace takes connections to servers by their address.")
)

// AddRelayConnection adds a connection to a server one of the actor's own
// relays offers. A relay offers, and only its person adds. A relay is a
// person's, so the namespace it is added to is their own.
func (s *Service) AddRelayConnection(ctx context.Context, a Actor, namespace, name, relay, server string) (Added, error) {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return Added{}, err
	}
	if !ns.Personal {
		return Added{}, errRelaysArePersonal
	}
	c, err := s.gateway.AddRelayConnection(ctx, a.Person.ID, name, relay, server)
	if err != nil {
		return Added{}, found(err)
	}
	s.log.Info("connection added", "by", a.Person.Username, "namespace", ns.Name, "connection", c.ID, "relay", relay)
	return s.listed(ctx, ns, c), nil
}

// AddHostedConnection adds a connection to a connector service the
// operator runs, for an actor allowed that connector. What a connector
// reaches is a person's own account somewhere, so the namespace it is added
// to is their own. Its account is set up afterwards (SetUpConnection), and
// its tools are listed once that is done.
func (s *Service) AddHostedConnection(ctx context.Context, a Actor, namespace, name, connector string) (Added, error) {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return Added{}, err
	}
	if !ns.Personal {
		return Added{}, errConnectorsArePersonal
	}
	c, err := s.gateway.AddHostedConnection(ctx, a.Person.ID, name, connector)
	if err != nil {
		return Added{}, found(err)
	}
	s.log.Info("connection added", "by", a.Person.Username, "namespace", ns.Name, "connection", c.ID, "connector", connector)
	return Added{Connection: c}, nil
}

// ConnectionSetup returns where a hosted connection's account stands: what
// its person is shown and can do next, in the connector service's words.
// A connection that is not a hosted one is ErrNotFound.
func (s *Service) ConnectionSetup(ctx context.Context, a Actor, namespace string, ref ConnectionRef) (Setup, error) {
	ns, err := s.tools(a, Read, namespace)
	if err != nil {
		return Setup{}, err
	}
	id, err := s.find(ctx, ns, ref)
	if err != nil {
		return Setup{}, err
	}
	out, err := s.gateway.ConnectionSetup(ctx, ns.ID, id, a.Person.ID)
	return out, found(err)
}

// SetUpConnection takes one step of a hosted connection's setup, such as
// starting a sign-in or ending one, and returns where the account stands
// afterwards. The step is one the connector service offered.
func (s *Service) SetUpConnection(ctx context.Context, a Actor, namespace string, ref ConnectionRef, action string, fields map[string]string) (Setup, error) {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return Setup{}, err
	}
	id, err := s.find(ctx, ns, ref)
	if err != nil {
		return Setup{}, err
	}
	out, err := s.gateway.SetUpConnection(ctx, ns.ID, id, a.Person.ID, action, fields)
	if err != nil {
		return Setup{}, found(err)
	}
	// The action is logged; what was typed into the form is not.
	s.log.Info("connection set up", "by", a.Person.Username, "namespace", ns.Name, "connection", id, "action", action, "state", out.State)
	return out, nil
}

func (s *Service) listed(ctx context.Context, ns Namespace, c Connection) Added {
	_, err := s.gateway.Refresh(ctx, ns.ID, c.ID)
	return Added{Connection: c, ListErr: err}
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
	// Rack names the rack the modes are for. Empty is the default.
	Rack string
	// Modes gives tools a mode in the rack. Each names the definition its
	// reader saw.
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

// ChangeTools sets the modes tools have in one rack and accepts changed
// definitions, in one batch. A decision made about a definition that has
// since changed is not applied: what was read is not what would be turned
// on. Accepting a definition is of the tool, in every rack.
func (s *Service) ChangeTools(ctx context.Context, a Actor, namespace string, ref ConnectionRef, ch ToolChanges) (ToolsChanged, error) {
	ns, err := s.tools(a, Manage, namespace)
	if err != nil {
		return ToolsChanged{}, err
	}
	id, err := s.find(ctx, ns, ref)
	if err != nil {
		return ToolsChanged{}, err
	}
	rack, err := s.rackID(ctx, ns, ch.Rack)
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
		if out.Changed, out.Stale, err = s.gateway.SetModes(ctx, ns.ID, id, rack, a.Person.ID, ch.Modes); err != nil {
			return out, found(err)
		}
	}
	s.log.Info("tools changed", "by", a.Person.Username, "namespace", ns.Name, "connection", id, "rack", cmp.Or(ch.Rack, DefaultRack),
		"accepted", len(ch.Accept), "changed", out.Changed, "stale", out.Stale)
	return out, nil
}

// OfferedTools lists the tools of the rack the actor is served: what an
// agent sees right now. A rack that offers any tool also offers toolrack's
// own, with which an agent writes a draft. An actor that Serve did not give
// a rack is ErrNoRack.
func (s *Service) OfferedTools(ctx context.Context, a Actor) ([]Tool, error) {
	r, err := s.served(a, Read)
	if err != nil {
		return nil, err
	}
	offered, err := s.gateway.OfferedIn(ctx, r.Namespace.ID, r.id, r.project, a.Person.ID)
	if err != nil || len(offered) == 0 {
		return offered, err
	}
	return append(offered, gateway.Builtins()...), nil
}

// CallTool runs the tool that the rack the actor is served knows as
// fullName, and records the call: for which namespace, through which rack,
// by whom, and with which credential. A tool that is not in the rack does
// not exist for the call.
func (s *Service) CallTool(ctx context.Context, a Actor, fullName string, args json.RawMessage) (*mcp.CallToolResult, error) {
	r, err := s.served(a, Call)
	if err != nil {
		return nil, err
	}
	// toolrack's own tools write drafts in the rack the actor is served,
	// which Serve chose: nothing the agent sends names another.
	if gateway.IsBuiltin(fullName) {
		return s.gateway.CallBuiltin(ctx, r.Namespace.ID, r.id, a.caller(), fullName, args)
	}
	return s.gateway.Call(ctx, r.Namespace.ID, r.id, a.caller(), fullName, args)
}

// errRelayNeedsCredential refuses a relay whose credential may not run one.
const errRelayNeedsCredential = refusal(RelayNeeds)

// RelayNeeds says what may run a relay, for a credential that may not.
const RelayNeeds = "A relay runs on the sign-in `toolrack login` makes, or on an access token made to manage. This credential cannot run one."

// RelayCredential is the credential a relay connected with, for asking
// later whether it still stands.
type RelayCredential struct{ signInID, tokenID int64 }

// MayRelay reports whether the actor may run a relay: a CLI sign-in, which
// says "this machine is me", or an access token its maker let manage. A
// token made for an agent may not, or an agent could connect under the
// name of its owner's relay and be sent the calls meant for it. A browser
// session may not, and nothing asked through a rack may.
func (a Actor) MayRelay() bool {
	return a.ByCredential() && !a.ThroughRack() && a.May(Manage)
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
	OutcomeDrafted   = gateway.OutcomeDrafted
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
