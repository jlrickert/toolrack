package api

import (
	"encoding/json"
	"time"

	"github.com/jlrickert/toolrack/internal/core"
)

// What the REST API sends and takes, as JSON. The server writes these and
// the client reads them, so the two cannot drift apart.

// Problem is the body of every answer that is not a success.
type Problem struct {
	// Error is a short fixed name for what went wrong: one of the Problem
	// constants. A program decides by it.
	Error string `json:"error"`
	// Message says it for a person.
	Message string `json:"message"`
}

// The names a Problem carries.
const (
	// ProblemNotSignedIn: the request carried no credential (401).
	ProblemNotSignedIn = "not_signed_in"
	// ProblemRefused: whoever the request is from may not do this (403).
	ProblemRefused = "refused"
	// ProblemNotFound: there is no such thing, or it is not the caller's to
	// know about. The two are never told apart (404).
	ProblemNotFound = "not_found"
	// ProblemInvalid: what was sent cannot be used; Message says why (422).
	ProblemInvalid = "invalid"
	// ProblemBusy: too many attempts; try again later (429).
	ProblemBusy = "busy"
	// ProblemInternal: the server failed; the reason is in its log (500).
	ProblemInternal = "internal"
)

// Person is an account.
type Person struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
	Email    string `json:"email,omitempty"`
	Admin    bool   `json:"admin"`
	Disabled bool   `json:"disabled"`
	// HasPassword is false for someone who signs in only through a provider.
	HasPassword        bool      `json:"has_password"`
	MustChangePassword bool      `json:"must_change_password"`
	CreatedAt          time.Time `json:"created_at"`
}

func personOf(p core.Person) Person {
	return Person{
		ID: p.ID, Username: p.Username, Name: p.Name(), Email: p.Email,
		Admin: p.Admin(), Disabled: p.Disabled(), HasPassword: p.HasPassword,
		MustChangePassword: p.MustChangePassword, CreatedAt: p.CreatedAt,
	}
}

// Token describes an access token. Its secret is not part of it.
type Token struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Prefix string `json:"prefix"`
	// Manage is true when the token may change what a namespace holds.
	Manage bool `json:"manage"`
	// Rack is the rack the token was made for, as @namespace/rack: the one
	// an agent holding it is served.
	Rack      string     `json:"rack,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	LastUsed  *time.Time `json:"last_used,omitempty"`
}

func tokenOf(t core.Token) Token {
	return Token{
		ID: t.ID, Name: t.Name, Prefix: t.Prefix, Manage: t.Manage, Rack: rackAddress(t),
		CreatedAt: t.CreatedAt, ExpiresAt: t.ExpiresAt, LastUsed: t.LastUsed,
	}
}

// rackAddress is the rack a token was made for, as a person writes it, or
// empty for a token whose rack is gone.
func rackAddress(t core.Token) string {
	if t.Rack == "" {
		return ""
	}
	return "@" + t.RackNamespace + "/" + t.Rack
}

func tokensOf(in []core.Token) []Token {
	out := make([]Token, 0, len(in))
	for _, t := range in {
		out = append(out, tokenOf(t))
	}
	return out
}

// SignIn is a machine the CLI is signed in on.
type SignIn struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Prefix    string    `json:"prefix"`
	CreatedAt time.Time `json:"created_at"`
	LastUsed  time.Time `json:"last_used"`
	ExpiresAt time.Time `json:"expires_at"`
}

func signInsOf(in []core.CLISignIn) []SignIn {
	out := make([]SignIn, 0, len(in))
	for _, s := range in {
		out = append(out, SignIn{ID: s.ID, Name: s.Name, Prefix: s.Prefix, CreatedAt: s.CreatedAt, LastUsed: s.LastUsed, ExpiresAt: s.ExpiresAt})
	}
	return out
}

// Session is a browser a person is signed in with.
type Session struct {
	Method    string    `json:"method"`
	CreatedAt time.Time `json:"created_at"`
	LastSeen  time.Time `json:"last_seen"`
	// Current marks the session the request came with.
	Current bool `json:"current"`
}

// Account is a person's own account: who they are, where they are signed
// in, and the tokens they made.
type Account struct {
	Person   Person    `json:"person"`
	Sessions []Session `json:"sessions"`
	SignIns  []SignIn  `json:"sign_ins"`
	Tokens   []Token   `json:"tokens"`
}

// Tokens are a person's access tokens that still work, the newest first.
type Tokens struct {
	Tokens []Token `json:"tokens"`
}

// NewToken asks for an access token.
type NewToken struct {
	Name string `json:"name"`
	// ExpiresIn is how many seconds the token lasts. Zero is until it is
	// revoked.
	ExpiresIn int64 `json:"expires_in,omitempty"`
	// Manage lets the token change what a namespace holds. Without it the
	// token reads and calls.
	Manage bool `json:"manage,omitempty"`
	// Rack names the rack an agent holding the token is served: a rack of
	// the caller's own namespace by its name, or one of a shared namespace
	// they run by its address, "@namespace/rack". Empty is the caller's
	// own default rack.
	Rack string `json:"rack,omitempty"`
}

// CreatedToken is a new access token. Secret is the token itself, and this
// is the only answer that ever carries it.
type CreatedToken struct {
	Token
	Secret string `json:"secret"`
}

// NewPassword changes the caller's password.
type NewPassword struct {
	// Current is the password they have, when they have one.
	Current string `json:"current,omitempty"`
	New     string `json:"new"`
}

// SignInDecision answers a CLI that asked to sign in as the caller. The
// code travels in the body: it is never part of an address.
type SignInDecision struct {
	UserCode string `json:"user_code"`
	Approve  bool   `json:"approve"`
}

// Connection is a source of tools a namespace owns.
type Connection struct {
	Name string `json:"name"`
	// Kind is "remote" for a server reached by its address, "relay" for
	// one a person's relay offers, or "hosted" for an account on a
	// connector service, which Connector names.
	Kind        string `json:"kind"`
	Address     string `json:"address,omitempty"`
	Relay       string `json:"relay,omitempty"`
	RelayServer string `json:"relay_server,omitempty"`
	Connector   string `json:"connector,omitempty"`
	// Auth is how the connection signs in to its server: "none", "bearer"
	// or "header", and AuthHeader the header's name for the last. The
	// credential itself is never sent.
	Auth          string `json:"auth"`
	AuthHeader    string `json:"auth_header,omitempty"`
	HasCredential bool   `json:"has_credential"`
	// Online is false for a connection whose relay is not connected.
	Online     bool       `json:"online"`
	ListedAt   *time.Time `json:"listed_at,omitempty"`
	ListFailed bool       `json:"list_failed"`
	// Tools counts the tools the server offers; Direct, Draft and Custom,
	// those an agent is offered, by their mode; Changed, those held until
	// their new definition is accepted.
	Tools   int `json:"tools"`
	Direct  int `json:"direct"`
	Draft   int `json:"draft"`
	Custom  int `json:"custom"`
	Changed int `json:"changed"`
	// Start and Late are filled when the connection is read as one rack has
	// it. Start is its starting mode there, "off" or "direct", and empty
	// when the rack does not include it. Late counts the tools the server
	// added after that mode was set and nobody has set since.
	Start string `json:"start,omitempty"`
	Late  int    `json:"late,omitempty"`
	// Published is true for a connection its owner published, and
	// Description what they say it is for. Added counts the namespaces
	// that added it.
	Published   bool   `json:"published,omitempty"`
	Description string `json:"description,omitempty"`
	Added       int    `json:"added,omitempty"`
	// Source is set for a connection of kind "shared": the published
	// connection it was added from, as @PUBLISHER/NAME. Its tools run
	// through that one, with its publisher's credential. Paused is true
	// while publishing is turned off on the server, and nobody is served
	// its tools.
	Source string `json:"source,omitempty"`
	Paused bool   `json:"paused,omitempty"`
}

func connectionOf(c core.ConnectionState) Connection {
	out := connectionFields(c)
	out.Published, out.Description, out.Added, out.Paused = c.Published(), c.Description, c.Added, c.Paused
	if c.Shared() {
		out.Source = "@" + c.Publisher + "/" + c.SourceName
	}
	return out
}

func connectionFields(c core.ConnectionState) Connection {
	return Connection{
		Name: c.Name, Kind: c.Kind, Address: c.Address, Relay: c.RelayName, RelayServer: c.RelayServer,
		Connector: c.Connector,
		Auth:      c.AuthKind, AuthHeader: c.AuthHeader, HasCredential: c.HasCredential, Online: c.Online,
		ListedAt: c.ListedAt, ListFailed: c.ListFailed, Tools: c.Tools, Direct: c.Direct, Draft: c.Draft, Custom: c.Custom, Changed: c.Changed,
		Start: c.Start, Late: c.Late,
	}
}

// Connector is a connector service the caller may add a hosted connection
// to. Its title, summary, warning and features are the service's own text.
type Connector struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Summary string `json:"summary,omitempty"`
	// Warning is what a person is to read before adding the connection.
	Warning  string             `json:"warning,omitempty"`
	Features []ConnectorFeature `json:"features"`
	// Unreachable is true when the service did not answer just now.
	Unreachable bool `json:"unreachable"`
	// Connection names the caller's connection that uses the connector, and
	// is empty when there is none.
	Connection string `json:"connection,omitempty"`
}

// ConnectorFeature is a part of a connector that is allowed apart from the
// rest: the tools it covers are offered only to a person allowed it.
type ConnectorFeature struct {
	Name    string   `json:"name"`
	Title   string   `json:"title"`
	Summary string   `json:"summary,omitempty"`
	Tools   []string `json:"tools"`
}

// Setup is where a hosted connection's account stands and what its person
// can do next. Every string but State is the connector service's own text.
type Setup struct {
	// State is "needed" when the person has something to do, "waiting",
	// "ready" when the account works, "failed", "off" when the caller is
	// not allowed the connector, or "unreachable" when the service did not
	// answer.
	State   string      `json:"state"`
	Message string      `json:"message,omitempty"`
	Show    []SetupItem `json:"show"`
	// Form is what the service asks for. Its fields go back with its
	// action.
	Form    *SetupForm    `json:"form,omitempty"`
	Actions []SetupAction `json:"actions"`
	// RefreshSeconds is how soon to ask again, or zero for not at all.
	RefreshSeconds int `json:"refresh_seconds,omitempty"`
}

// SetupItem is one thing to show: "text", a "code" to type somewhere else,
// or an "image", which is a PNG in base64.
type SetupItem struct {
	Kind  string `json:"kind"`
	Label string `json:"label,omitempty"`
	Text  string `json:"text,omitempty"`
	Image []byte `json:"image,omitempty"`
}

// SetupForm is fields to fill and the action that takes them.
type SetupForm struct {
	Action string       `json:"action"`
	Submit string       `json:"submit"`
	Fields []SetupField `json:"fields"`
}

// SetupField is one field of a form. Kind is "text" or "tel".
type SetupField struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Hint     string `json:"hint,omitempty"`
	Kind     string `json:"kind"`
	Required bool   `json:"required"`
}

// SetupAction is something the person can choose. Confirm, when set, is to
// be asked first.
type SetupAction struct {
	Name    string `json:"name"`
	Label   string `json:"label"`
	Confirm string `json:"confirm,omitempty"`
	Danger  bool   `json:"danger,omitempty"`
}

// SetupStep is one step of a setup: an action the service offered, with the
// fields of its form.
type SetupStep struct {
	Action string            `json:"action"`
	Fields map[string]string `json:"fields,omitempty"`
}

func setupOf(in core.Setup) Setup {
	out := Setup{
		State: in.State, Message: in.Message, RefreshSeconds: in.RefreshSeconds,
		Show: make([]SetupItem, 0, len(in.Show)), Actions: make([]SetupAction, 0, len(in.Actions)),
	}
	for _, it := range in.Show {
		out.Show = append(out.Show, SetupItem{Kind: it.Kind, Label: it.Label, Text: it.Text, Image: it.Image})
	}
	if f := in.Form; f != nil {
		form := &SetupForm{Action: f.Action, Submit: f.Submit, Fields: make([]SetupField, 0, len(f.Fields))}
		for _, field := range f.Fields {
			form.Fields = append(form.Fields, SetupField{Name: field.Name, Label: field.Label, Hint: field.Hint, Kind: field.Kind, Required: field.Required})
		}
		out.Form = form
	}
	for _, a := range in.Actions {
		out.Actions = append(out.Actions, SetupAction{Name: a.Name, Label: a.Label, Confirm: a.Confirm, Danger: a.Danger})
	}
	return out
}

// Namespace is a namespace at a glance.
type Namespace struct {
	Name string `json:"name"`
	// Personal is true for a person's own namespace.
	Personal bool `json:"personal"`
	// Role is the caller's role in a shared namespace: "owner",
	// "administrator" or "member". It is absent in a personal one.
	Role        string       `json:"role,omitempty"`
	Connections []Connection `json:"connections"`
	// Connectors are the connector services the caller may add a hosted
	// connection to.
	Connectors []Connector `json:"connectors"`
	// CanStoreCredentials is false when the server has no key to seal a
	// connection's credential with.
	CanStoreCredentials bool `json:"can_store_credentials"`
}

// NamespaceRef names a namespace the caller is in.
type NamespaceRef struct {
	Name string `json:"name"`
	// Personal is true for the caller's own namespace.
	Personal bool `json:"personal"`
	// Role is the caller's role in a shared namespace: "owner",
	// "administrator" or "member". It is absent for their own, and for a
	// namespace an administrator of the server made for somebody else,
	// which they are not in.
	Role string `json:"role,omitempty"`
	// Frozen is true while a shared namespace is frozen: it is read, and
	// nothing in it is changed or served to an agent.
	Frozen bool `json:"frozen,omitempty"`
}

func namespaceRef(ns core.Namespace) NamespaceRef {
	return NamespaceRef{Name: ns.Name, Personal: ns.Personal, Role: ns.Role, Frozen: ns.Frozen}
}

// Namespaces are the namespaces the caller is in: their own first, then
// the shared ones by name.
type Namespaces struct {
	Namespaces []NamespaceRef `json:"namespaces"`
	// MayMake is whether the caller may make a shared namespace: they are
	// an administrator of the server, or people may make their own here.
	MayMake bool `json:"may_make"`
	// MostPerPerson is how many one person may own where people make
	// their own. An administrator of the server is not held to it.
	MostPerPerson int `json:"most_per_person"`
}

// NewNamespace asks for a shared namespace.
type NewNamespace struct {
	// Name is 1 to 63 lower-case letters, digits, dots, hyphens or
	// underscores, starting with a letter or digit. Usernames and
	// namespaces share their names.
	Name string `json:"name"`
	// Owner is the username of the person who becomes its owner. Empty is
	// the caller. Only an administrator of the server names somebody else.
	Owner string `json:"owner,omitempty"`
}

// Member is a person in a shared namespace.
type Member struct {
	Username string `json:"username"`
	Name     string `json:"name,omitempty"`
	// Role is "owner", "administrator" or "member".
	Role  string    `json:"role"`
	Since time.Time `json:"since"`
}

// Invitation is an invitation to a shared namespace that waits for its
// person's answer.
type Invitation struct {
	ID        int64  `json:"id"`
	Namespace string `json:"namespace"`
	// Username is who was invited, as it was typed. An invitation is
	// listed whether or not anybody has that username.
	Username string `json:"username"`
	// Role is the role the person will have: "member" or "administrator".
	Role string `json:"role"`
	// InvitedBy is the username of who sent it.
	InvitedBy string    `json:"invited_by,omitempty"`
	InvitedAt time.Time `json:"invited_at"`
}

func invitationsOf(list []core.Invitation) []Invitation {
	out := make([]Invitation, 0, len(list))
	for _, i := range list {
		out = append(out, Invitation{ID: i.ID, Namespace: i.Namespace, Username: i.Username, Role: i.Role, InvitedBy: i.InvitedBy, InvitedAt: i.InvitedAt})
	}
	return out
}

// Members are the members of a shared namespace: its owners first, then
// its administrators, then the rest.
type Members struct {
	Members []Member `json:"members"`
	// Invitations are the ones that wait. They are listed for a caller
	// who runs the namespace, and empty for anybody else.
	Invitations []Invitation `json:"invitations"`
}

// NewInvitation invites whoever has a username to a shared namespace.
type NewInvitation struct {
	Username string `json:"username"`
	// Role is "member" or "administrator".
	Role string `json:"role"`
}

// MemberChange gives a member a role: "owner", "administrator" or
// "member".
type MemberChange struct {
	Role string `json:"role"`
}

// Group is a named set of a shared namespace's members.
type Group struct {
	Name string `json:"name"`
	// Members are the usernames of who is in it.
	Members []string `json:"members"`
}

// Groups are the groups of a shared namespace, by name.
type Groups struct {
	Groups []Group `json:"groups"`
}

// NewGroup makes a group with nobody in it.
type NewGroup struct {
	Name string `json:"name"`
}

// Policy is who one rack of a shared namespace is given to. Its owners and
// administrators use every rack and are not listed.
type Policy struct {
	Rack string `json:"rack"`
	// Everyone is true when every member of the namespace is given it.
	Everyone bool `json:"everyone"`
	// Groups and Members are the groups and the members given it by name.
	Groups  []string `json:"groups"`
	Members []string `json:"members"`
}

// Policies has one policy for each rack of a shared namespace, the default
// rack first.
type Policies struct {
	Policies []Policy `json:"policies"`
}

// Grantee is who a rack is given to or taken back from: everybody, one
// group, or one member. Exactly one is set.
type Grantee struct {
	Everyone bool
	Group    string
	Member   string
}

// Invitations are the invitations that wait for the caller's answer.
type Invitations struct {
	Invitations []Invitation `json:"invitations"`
}

// InvitationAnswer accepts or declines an invitation.
type InvitationAnswer struct {
	Accept bool `json:"accept"`
}

// Sharing is who may make shared namespaces on this server.
type Sharing struct {
	// PeopleMayMake is whether every person may make their own. When it
	// is false only an administrator of the server makes one.
	PeopleMayMake bool `json:"people_may_make"`
	// MostPerPerson is how many one person may own when they may.
	MostPerPerson int `json:"most_per_person"`
	// Namespaces is how many shared namespaces the server holds.
	Namespaces int `json:"namespaces"`
}

// NewSharing decides who may make shared namespaces.
type NewSharing struct {
	PeopleMayMake bool `json:"people_may_make"`
	// MostPerPerson is a number from 1 to 1000.
	MostPerPerson int `json:"most_per_person"`
}

func namespaceOf(v core.NamespaceView) Namespace {
	out := Namespace{
		Name: v.Namespace.Name, Personal: v.Namespace.Personal, Role: v.Namespace.Role, CanStoreCredentials: v.CanStoreCredentials,
		Connections: make([]Connection, 0, len(v.Connections)),
		Connectors:  make([]Connector, 0, len(v.Connectors)),
	}
	for _, c := range v.Connectors {
		connector := Connector{
			Name: c.Name, Title: c.Title, Summary: c.Summary, Warning: c.Warning, Unreachable: c.Unreachable,
			Connection: c.ConnectionName, Features: make([]ConnectorFeature, 0, len(c.Features)),
		}
		for _, f := range c.Features {
			connector.Features = append(connector.Features, ConnectorFeature{Name: f.Name, Title: f.Title, Summary: f.Summary, Tools: append([]string{}, f.Tools...)})
		}
		out.Connectors = append(out.Connectors, connector)
	}
	for _, c := range v.Connections {
		out.Connections = append(out.Connections, connectionOf(c))
	}
	return out
}

// Credential is how a connection signs in to its server. Value is taken and
// never sent back.
type Credential struct {
	// Kind is "none", "bearer" or "header".
	Kind   string `json:"kind"`
	Header string `json:"header,omitempty"`
	Value  string `json:"value,omitempty"`
}

func (c *Credential) core() core.Credential {
	if c == nil {
		return core.Credential{}
	}
	return core.Credential{Kind: c.Kind, Header: c.Header, Value: c.Value}
}

// NewConnection adds a connection: to a server by its Address, to the
// Server one of the caller's relays offers, or to a Connector.
type NewConnection struct {
	Name       string      `json:"name"`
	Address    string      `json:"address,omitempty"`
	Credential *Credential `json:"credential,omitempty"`
	Relay      string      `json:"relay,omitempty"`
	Server     string      `json:"server,omitempty"`
	Connector  string      `json:"connector,omitempty"`
	// Published adds a connection somebody published, named as
	// @PUBLISHER/NAME. Name is then its name here, and its own when empty.
	Published string `json:"published,omitempty"`
}

// AddedConnection is a connection that was added. Its tools were listed at
// once; when that failed the connection stays and ListError says why.
type AddedConnection struct {
	Connection Connection `json:"connection"`
	ListError  string     `json:"list_error,omitempty"`
}

// Tool is one tool of a connection. Its name, title, description and schema
// are its server's own text.
type Tool struct {
	ID int64 `json:"id"`
	// Name is the tool's name at its server, and FullName the one an agent
	// sees.
	Name        string          `json:"name"`
	FullName    string          `json:"full_name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"`
	// ReadOnly is the server's claim that the tool changes nothing.
	ReadOnly bool `json:"read_only"`
	// Destructive, Idempotent and OpenWorld are the server's other claims:
	// that the tool may delete or overwrite, that repeating a call changes
	// nothing more, and that the tool reaches outside its own system.
	// Destructive and OpenWorld are left out when the server did not say.
	// OutputSchema is the schema of what the tool returns, when the server
	// sent one. None of them is part of the definition Hash names.
	Destructive  *bool           `json:"destructive,omitempty"`
	Idempotent   bool            `json:"idempotent"`
	OpenWorld    *bool           `json:"open_world,omitempty"`
	OutputSchema json.RawMessage `json:"output_schema,omitempty"`
	// Hash names this definition. A decision about the tool sends it back,
	// and is left alone when the definition has changed since.
	Hash string `json:"hash"`
	// Mode is the mode a call to the tool meets in the rack: "off",
	// "direct", "draft" or "custom". Setting is the tool's own setting
	// there: one of those, or "inherit" when it has none and follows its
	// connection's starting mode. Rule is the rule of a custom tool: a call
	// runs at once when it is true of the call's arguments, and needs a
	// draft otherwise. Late is true for a tool the server added after that
	// starting mode was set, which is off until it is set. Offered is
	// whether an agent is offered the tool right now, which also needs it
	// neither changed nor missing.
	//
	// RaisedUntil is set while the tool is raised in the rack: until then
	// a call to it runs at once though it is draft or custom.
	RaisedUntil *time.Time `json:"raised_until,omitempty"`
	Mode        string     `json:"mode"`
	Setting     string     `json:"setting"`
	Rule        string     `json:"rule,omitempty"`
	Late        bool       `json:"late"`
	Offered     bool       `json:"offered"`
	Changed     bool       `json:"changed"`
	Missing     bool       `json:"missing"`
	// Feature names the connector's feature the tool belongs to, for a
	// hosted connection's tool that has one. Allowed is false for a tool
	// the caller is not allowed, which no agent of theirs is offered
	// whatever its mode.
	Feature string `json:"feature,omitempty"`
	Allowed bool   `json:"allowed"`
	// Accepted is the definition last accepted, for a changed tool.
	Accepted *ToolDefinition `json:"accepted,omitempty"`
}

// ToolDefinition is the text of a tool as its owner last accepted it.
type ToolDefinition struct {
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"`
}

// toolsOf writes tools for the wire. allowed is what their reader may do
// with the connector they come from, and is not asked for a tool that
// comes from none.
func toolsOf(in []core.Tool, allowed core.Access) []Tool {
	out := make([]Tool, 0, len(in))
	for _, t := range in {
		may := t.Connector == "" || allowed.Allows(t.Feature)
		tool := Tool{
			Feature: t.Feature, Allowed: may,
			ID: t.ID, Name: t.Name, FullName: t.FullName, Title: t.Title, Description: t.Description,
			Schema: t.Schema, ReadOnly: t.ReadOnly, Hash: t.Hash, Mode: t.Mode, Setting: t.Own, Rule: t.Rule, Late: t.Late,
			Offered: t.Offered() && may, Changed: t.Changed(), Missing: t.Missing(),
			RaisedUntil: t.RaisedUntil,
			Destructive: t.Destructive, Idempotent: t.Idempotent, OpenWorld: t.OpenWorld, OutputSchema: t.OutputSchema,
		}
		if t.Changed() {
			tool.Accepted = &ToolDefinition{Title: t.AcceptedTitle, Description: t.AcceptedDescription, Schema: t.AcceptedSchema}
		}
		out = append(out, tool)
	}
	return out
}

// ConnectionDetail is one connection with a page of its tools.
type ConnectionDetail struct {
	Connection Connection `json:"connection"`
	// Tools are the tools the request's filter chose, and Total how many it
	// matches.
	Tools []Tool `json:"tools"`
	Total int    `json:"total"`
	// Changed are tools that wait for their new definition to be accepted.
	Changed             []Tool `json:"changed"`
	CanStoreCredentials bool   `json:"can_store_credentials"`
	// Rack names the rack each tool's mode, and the connection's count of
	// direct tools, are given for.
	Rack string `json:"rack"`
	// Racks are the racks that include the connection, each with the
	// connection's starting mode in it.
	Racks []InRack `json:"racks"`
	// Setup is where a hosted connection's account stands. Any other
	// connection has none.
	Setup *Setup `json:"setup,omitempty"`
}

// InRack is a rack that includes a connection.
type InRack struct {
	Rack string `json:"rack"`
	// Start is the connection's starting mode in the rack.
	Start string `json:"start"`
}

// ToolFilter chooses which of a connection's tools to list.
type ToolFilter struct {
	// Query matches part of a name, title or description.
	Query string
	// State is "direct", "off", "late", "changed" or "missing", or empty
	// for every tool.
	State         string
	Limit, Offset int
	// Rack names the rack to give each tool's mode for. Empty is the
	// default rack.
	Rack string
}

// ToolDecision names a tool and the definition the decision was made about.
type ToolDecision struct {
	Tool int64  `json:"tool"`
	Hash string `json:"hash"`
	// Mode is "off", "direct", "draft" or "custom", or "inherit" to take
	// the tool's own setting away so that it follows its connection's
	// starting mode. It is not used when accepting.
	Mode string `json:"mode,omitempty"`
	// Rule goes with "custom": an expression on the call's arguments, as
	// args, that is true when the call may run at once.
	Rule string `json:"rule,omitempty"`
	// Version goes with "custom" in place of Rule: the number of a rule
	// already submitted for the tool in the rack.
	Version int `json:"version,omitempty"`
}

// RuleVersion is one rule submitted for a tool in a rack.
type RuleVersion struct {
	Version int    `json:"version"`
	Rule    string `json:"rule"`
	// MadeBy is the username of who submitted it.
	MadeBy string    `json:"made_by,omitempty"`
	MadeAt time.Time `json:"made_at"`
	// Live says a call to the tool reads this version now.
	Live bool `json:"live"`
}

// Rule is the rule of a tool in a rack, as its person works on it.
type Rule struct {
	// Tool is the tool's id, Hash its definition's, and Mode its own
	// setting in the rack.
	Tool int64  `json:"tool"`
	Hash string `json:"hash"`
	Mode string `json:"mode"`
	// Versions are the rules submitted, newest first.
	Versions []RuleVersion `json:"versions"`
	// Edit is the caller's working copy, when they have one, and Problem
	// why it cannot be submitted as it is.
	Edit     string     `json:"edit,omitempty"`
	EditedAt *time.Time `json:"edited_at,omitempty"`
	Problem  string     `json:"problem,omitempty"`
}

// RuleText is a rule being written or submitted.
type RuleText struct {
	Rule string `json:"rule"`
}

// RuleChecked says how a working copy that was kept stands. Problem is
// empty when it could be submitted. Unlisted names the arguments it reads
// that the tool's own schema does not list, and Tidy is the rule in the
// standard layout, when it has no problem.
type RuleChecked struct {
	Problem  string   `json:"problem,omitempty"`
	Unlisted []string `json:"unlisted,omitempty"`
	Tidy     string   `json:"tidy,omitempty"`
}

// ToolChanges is one batch of decisions about a connection's tools: modes
// to set, and changed definitions to accept.
type ToolChanges struct {
	// Rack names the rack the modes are set in. Empty is the default rack.
	// Accepting a definition is of the tool, in every rack.
	Rack   string         `json:"rack,omitempty"`
	Modes  []ToolDecision `json:"modes,omitempty"`
	Accept []ToolDecision `json:"accept,omitempty"`
}

// Rack is a named set of a namespace's tools. An agent is served one rack,
// and sees the tools that are direct in it.
type Rack struct {
	Name string `json:"name"`
	// Address is the rack as a person writes it: @namespace/rack.
	Address string `json:"address"`
	// Tools counts the tools an agent served the rack sees, and Tokens the
	// access tokens made for it.
	Tools     int       `json:"tools"`
	Tokens    int       `json:"tokens"`
	CreatedAt time.Time `json:"created_at"`
}

// Relays is a namespace's relays, the one that connected last first.
type Relays struct {
	Relays []Relay `json:"relays"`
}

// Relay is a program on a person's machine that runs MCP servers and
// offers them: the relay of a machine, which `toolrack relay` runs, or the
// relay of a project's directory, which `toolrack mcp` runs while an agent
// works there.
type Relay struct {
	// Name tells the relay from the namespace's others. Directory is true
	// for a project's: Name is then the key its machine made for the
	// directory, and Label the directory's name, in that machine's own
	// text.
	Name      string `json:"name"`
	Label     string `json:"label,omitempty"`
	Directory bool   `json:"directory"`
	// Connected is whether it is connected now, Since from when, and
	// SeenAt when it last connected.
	Connected bool       `json:"connected"`
	Since     *time.Time `json:"since,omitempty"`
	SeenAt    time.Time  `json:"seen_at"`
	// Servers counts the connections that use it. Tools counts the tools
	// of a project an agent that works there is offered.
	Servers int `json:"servers"`
	Tools   int `json:"tools"`
}

func relayOf(r core.RelayInfo) Relay {
	out := Relay{Name: r.Name, Label: r.Label, Directory: r.Directory, Connected: r.Connected, SeenAt: r.SeenAt, Servers: r.Servers, Tools: r.Tools}
	if r.Connected {
		out.Since = &r.Since
	}
	return out
}

// RelayDetail is one relay with its servers: Offers for a machine's,
// Servers for a project's.
type RelayDetail struct {
	Relay   Relay           `json:"relay"`
	Offers  []RelayOffer    `json:"offers"`
	Servers []ProjectServer `json:"servers"`
}

// RelayOffer is a server of a machine's relay. Offered is whether the
// relay offers it now. Connection names the connection that uses it, and
// is empty when it has not been added.
type RelayOffer struct {
	Server     string `json:"server"`
	Offered    bool   `json:"offered"`
	Connection string `json:"connection,omitempty"`
}

// ProjectServer is one server of a project's relay. The mode of each of
// its tools is the one the project's file gives, and nothing here changes
// it.
type ProjectServer struct {
	Name     string     `json:"name"`
	Online   bool       `json:"online"`
	ListedAt *time.Time `json:"listed_at,omitempty"`
	Tools    []Tool     `json:"tools"`
}

func rackOf(ns core.Namespace, r core.Rack) Rack {
	return Rack{Name: r.Name, Address: "@" + ns.Name + "/" + r.Name, Tools: r.Tools, Tokens: r.Tokens, CreatedAt: r.CreatedAt}
}

// Raise is a tool whose calls run at once in a rack until a time, though
// the tool is draft or custom there.
type Raise struct {
	// Tool is the name an agent knows the tool by.
	Tool  string    `json:"tool"`
	Until time.Time `json:"until"`
	// GrantedBy is the username of who granted it.
	GrantedBy string `json:"granted_by,omitempty"`
}

// Raises are the raises that are live in a rack.
type Raises struct {
	Raises []Raise `json:"raises"`
}

func raisesOf(in []core.Raise) Raises {
	out := Raises{Raises: make([]Raise, 0, len(in))}
	for _, r := range in {
		out.Raises = append(out.Raises, Raise{Tool: r.FullName, Until: r.Until, GrantedBy: r.GrantedBy})
	}
	return out
}

// NewRaise raises tools in a rack. Tools are the names an agent knows them
// by. For is how many seconds the raise lasts: zero is thirty minutes, and
// eight hours is the most.
type NewRaise struct {
	Tools []string `json:"tools"`
	For   int64    `json:"for,omitempty"`
}

// Ended says how many raises a request ended.
type Ended struct {
	Ended int `json:"ended"`
}

// Racks are a namespace's racks, the default first.
type Racks struct {
	Racks []Rack `json:"racks"`
}

// RackDetail is one rack with the namespace's connections. Each says
// whether the rack includes it, and its count of direct tools is for this
// rack.
type RackDetail struct {
	Rack        Rack         `json:"rack"`
	Connections []Connection `json:"connections"`
	// Raises are the raises that are live in the rack.
	Raises []Raise `json:"raises"`
	// Open is the connection the request asked for with the rack, as the
	// rack has it, with a page of its tools. It is left out when the
	// request asked for none.
	Open *RackConnection `json:"open,omitempty"`
}

// Included is how a rack includes a connection.
type Included struct {
	// Mode is the starting mode, "off" or "direct": the mode every tool of
	// the connection has in the rack until the tool is given its own.
	Mode string `json:"mode"`
}

// RackConnection is one connection as a rack has it, with a page of its
// tools.
type RackConnection struct {
	Rack       string     `json:"rack"`
	Connection Connection `json:"connection"`
	// Tools are the tools the request's filter chose, and Total how many it
	// matches.
	Tools []Tool `json:"tools"`
	Total int    `json:"total"`
}

// NewRack asks for a rack.
type NewRack struct {
	// Name is lower-case letters and digits, in groups joined by single
	// hyphens.
	Name string `json:"name"`
}

// ToolsChanged says what a batch did: how many modes were set, and how many
// decisions were left alone because the definition changed after it was
// read.
type ToolsChanged struct {
	Changed int `json:"changed"`
	Stale   int `json:"stale"`
}

// Refreshed says what listing a connection's tools again found.
type Refreshed struct {
	Tools   int `json:"tools"`
	New     int `json:"new"`
	Changed int `json:"changed"`
	Missing int `json:"missing"`
	Skipped int `json:"skipped"`
}

// Call is one call made through a namespace's connections. Nothing of its
// arguments or result is kept, so nothing of them is here.
type Call struct {
	ID         int64     `json:"id"`
	At         time.Time `json:"at"`
	Tool       string    `json:"tool"`
	Connection string    `json:"connection,omitempty"`
	Username   string    `json:"username"`
	// Credential names the access token or the CLI sign-in that made the
	// call, and CredentialKind says which: "token" or "cli".
	Credential     string `json:"credential,omitempty"`
	CredentialKind string `json:"credential_kind,omitempty"`
	// Rack names the rack the call came through. It is absent once that
	// rack has been removed.
	Rack string `json:"rack,omitempty"`
	// Outcome is "ok", "tool_error" or "failed", or "drafted" for a call to
	// a draft-only tool, which was not run.
	Outcome    string `json:"outcome"`
	DurationMS int64  `json:"duration_ms"`
	// Draft is the id of the draft the call was a step of. It is absent
	// for a call an agent made itself.
	Draft int64 `json:"draft,omitempty"`
	// Lent is true for a call somebody outside the namespace made through
	// a connection it published. It names no rack and no credential.
	Lent bool `json:"lent,omitempty"`
}

// Draft is a list of calls an agent wrote for a person to read and apply.
type Draft struct {
	ID int64 `json:"id"`
	// Rack names the rack the draft was written in.
	Rack string `json:"rack"`
	// Title and Summary are the agent's own words.
	Title   string `json:"title"`
	Summary string `json:"summary,omitempty"`
	// State is "open", "applying", "applied" or "discarded".
	State string `json:"state"`
	// Version counts the changes the agent made. Applying names the
	// version that was read.
	Version int `json:"version"`
	// Note is what a person said when sending the draft back.
	Note  string `json:"note,omitempty"`
	Steps int    `json:"steps"`
	// Username is who the agent that made it acts for, and Credential the
	// access token or CLI sign-in it used, as for a call.
	Username       string     `json:"username,omitempty"`
	Credential     string     `json:"credential,omitempty"`
	CredentialKind string     `json:"credential_kind,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	ClosedAt       *time.Time `json:"closed_at,omitempty"`
}

func draftOf(d core.Draft) Draft {
	return Draft{
		ID: d.ID, Rack: d.Rack, Title: d.Title, Summary: d.Summary, State: d.State, Version: d.Version, Note: d.Note, Steps: d.Steps,
		Username: d.Username, Credential: d.Credential, CredentialKind: d.CredentialKind,
		CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt, ClosedAt: d.ClosedAt,
	}
}

// Drafts is a page of a namespace's drafts: those still to decide about
// first, then the newest.
type Drafts struct {
	Drafts []Draft `json:"drafts"`
	Total  int     `json:"total"`
}

// DraftFilter chooses which drafts to list.
type DraftFilter struct {
	// State is "open", "applying", "applied" or "discarded", or empty for
	// all. Query matches part of a title.
	State, Query  string
	Limit, Offset int
}

// DraftStep is one call of a draft.
type DraftStep struct {
	ID       int64 `json:"id"`
	Position int   `json:"position"`
	// Tool is the tool's full name, as an agent sees it.
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	// State is "pending", "skipped", "ok", "tool_error", "failed", or
	// "unknown" for a step that was sent and may or may not have run.
	State string `json:"state"`
	// Mode is the tool's mode in the draft's rack now. Problem says why the
	// step would not run if the draft were applied now.
	Mode    string `json:"mode"`
	Problem string `json:"problem,omitempty"`
	// Detail says why a step did not run, or what is not known about it.
	// Result is the server's answer, when the step ran and it was kept.
	Detail string          `json:"detail,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	RanAt  *time.Time      `json:"ran_at,omitempty"`
}

// DraftDetail is one draft with its steps.
type DraftDetail struct {
	Draft Draft       `json:"draft"`
	Steps []DraftStep `json:"steps"`
}

// ApplyDraft asks for a draft's steps to run.
type ApplyDraft struct {
	// Version is the version of the draft that was read. A draft its agent
	// changed since is not applied.
	Version int `json:"version"`
	// Steps are the ids of the steps to run. The others are skipped.
	Steps []int64 `json:"steps"`
}

// DraftNote sends a draft back to its agent.
type DraftNote struct {
	Note string `json:"note"`
}

// Calls is a page of calls, newest first.
type Calls struct {
	Calls []Call `json:"calls"`
	// Next continues the list: send it as CallFilter.After. It is empty on
	// the last page.
	Next string `json:"next,omitempty"`
}

// CallFilter chooses which calls to list.
type CallFilter struct {
	// Outcome is "ok", "tool_error" or "failed", or empty for all.
	Outcome string
	// Query matches part of a tool's name.
	Query string
	// By is the username of who made the calls, or empty for anybody.
	By string
	// After is the Next of the page before.
	After string
	Limit int
}

func callsOf(v core.CallsView) Calls {
	out := Calls{Calls: make([]Call, 0, len(v.Calls)), Next: core.CursorText(v.Next)}
	for _, c := range v.Calls {
		out.Calls = append(out.Calls, Call{
			ID: c.ID, At: c.At, Tool: c.Tool, Connection: c.Connection, Username: c.Username,
			Credential: c.Credential, CredentialKind: c.CredentialKind, Rack: c.Rack,
			Outcome: c.Outcome, DurationMS: c.Duration.Milliseconds(), Draft: c.DraftID, Lent: c.Lent,
		})
	}
	return out
}

// Totals are counts for the whole service. They name no person and no tool.
type Totals struct {
	Connections int `json:"connections"`
	Tools       int `json:"tools"`
	// CallsToday is the number of calls in the last day.
	CallsToday int `json:"calls_today"`
}

// People is a page of accounts, and Total how many the filter matches.
type People struct {
	People []Person `json:"people"`
	Total  int      `json:"total"`
}

// PersonFilter chooses which accounts to list.
type PersonFilter struct {
	// Query matches part of a username or name.
	Query string
	// Role is "admin" or "user", or empty for both.
	Role          string
	Limit, Offset int
}

// NewPerson creates an account.
type NewPerson struct {
	Username string `json:"username"`
	Name     string `json:"name,omitempty"`
	Email    string `json:"email,omitempty"`
	// Password may be empty for someone who will sign in only through a
	// provider.
	Password           string `json:"password,omitempty"`
	Admin              bool   `json:"admin,omitempty"`
	MustChangePassword bool   `json:"must_change_password,omitempty"`
}

// PersonDetail is an account as an administrator sees it.
type PersonDetail struct {
	Person  Person   `json:"person"`
	SignIns []SignIn `json:"sign_ins"`
	Tokens  []Token  `json:"tokens"`
}

// PersonChanges changes an account. A field left out is left alone.
type PersonChanges struct {
	Admin    *bool `json:"admin,omitempty"`
	Disabled *bool `json:"disabled,omitempty"`
	// Password sets a new password, which its owner must change at their
	// next sign-in.
	Password *string `json:"password,omitempty"`
}

// Publication publishes a connection, or changes what it is said to be
// for.
type Publication struct {
	// Description is what the connection is for, in at most 500
	// characters. Anybody reads it.
	Description string `json:"description"`
}

// Unpublished says what stopping publishing a connection did.
type Unpublished struct {
	// RemovedFrom is how many namespaces had added it, and lost it.
	RemovedFrom int `json:"removed_from"`
}

// PublishedConnection is a connection somebody published, as anybody may
// read it. Nothing of where its server is, or how it signs in, is here.
type PublishedConnection struct {
	// Address is how it is named when it is added: @PUBLISHER/NAME.
	Address     string    `json:"address"`
	Publisher   string    `json:"publisher"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	PublishedAt time.Time `json:"published_at"`
	// Relayed is true when its server runs on its publisher's machine,
	// and Online whether that machine's relay is connected.
	Relayed bool `json:"relayed"`
	Online  bool `json:"online"`
	Tools   int  `json:"tools"`
}

func publishedOf(p core.Published) PublishedConnection {
	return PublishedConnection{
		Address: "@" + p.Publisher + "/" + p.Name, Publisher: p.Publisher, Name: p.Name, Description: p.Description,
		PublishedAt: p.At, Relayed: p.Relayed, Online: p.Online, Tools: p.Tools,
	}
}

// PublishedConnections is a page of the published connections.
type PublishedConnections struct {
	Connections []PublishedConnection `json:"connections"`
	// Total is how many match the query.
	Total int `json:"total"`
}

// PublishedTool is a tool of a published connection. Its name, title and
// description are its server's own text.
type PublishedTool struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	ReadOnly    bool   `json:"read_only"`
}

// PublishedDetail is one published connection with a page of its tools.
type PublishedDetail struct {
	Connection PublishedConnection `json:"connection"`
	Tools      []PublishedTool     `json:"tools"`
	Total      int                 `json:"total"`
}

// Publishing is what an administrator has decided about publishing.
type Publishing struct {
	// PeopleMayPublish is whether anybody may publish a connection. While
	// it is false nothing published is listed or served.
	PeopleMayPublish bool `json:"people_may_publish"`
	// Published is how many connections are published.
	Published int `json:"published"`
}

// NewPublishing decides about publishing.
type NewPublishing struct {
	PeopleMayPublish bool `json:"people_may_publish"`
}
