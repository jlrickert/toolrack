// Package core is toolrack as a library: every workflow a person or an
// agent can ask for, and the one place that decides whether they may.
//
// The web pages, the REST API and the MCP endpoint are adapters. Each turns
// a request into one call here and the answer into a page, JSON or an MCP
// message, and decides nothing itself. Whatever one of them can do, the
// others can, because all of them call the same methods.
//
// Every workflow takes an Actor: who is asking and how they signed in. A
// workflow does one whole thing and returns what its caller needs next, so
// no adapter makes a second call to finish it.
//
// The package uses no net/http type, no global and no environment variable,
// so a program other than toolrackd can build it. The auth and gateway
// packages are its engines: they do the work, and only this package calls
// them.
package core

import (
	"errors"
	"log/slog"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/gateway"
)

// The engines' types an adapter handles, under the core's names. An adapter
// imports this package and never an engine.
type (
	// Person is an account.
	Person = auth.User
	// Session is a signed-in browser.
	Session = auth.Session
	// SessionInfo is a session as its owner is shown it.
	SessionInfo = auth.SessionInfo
	// Token is an access token, without its secret.
	Token = auth.Token
	// CLISignIn is a machine the CLI is signed in on.
	CLISignIn = auth.CLISession
	// PendingSignIn is a CLI sign-in waiting for its person's answer.
	PendingSignIn = auth.PendingDevice
	// SignInStart is what the CLI is given when it starts to sign in.
	SignInStart = auth.DeviceStart
	// NewPerson describes an account to create.
	NewPerson = auth.NewUser
	// PersonFilter narrows a list of accounts.
	PersonFilter = auth.UserFilter

	// Connection is a source of tools a namespace owns.
	Connection = gateway.Connection
	// NewConnection describes a connection to add.
	NewConnection = gateway.NewConnection
	// Credential is how a connection signs in to its server.
	Credential = gateway.Credential
	// Tool is one tool of a connection.
	Tool = gateway.Tool
	// ToolFilter narrows a list of tools.
	ToolFilter = gateway.ToolFilter
	// Seen names a tool and the definition its reader was shown.
	Seen = gateway.Seen
	// ModeChange is a decision to give a tool a mode.
	ModeChange = gateway.ModeChange
	// Raise is a tool whose calls run at once in a rack until a time.
	Raise = gateway.Raise
	// Refreshed says what listing a connection's tools again found.
	Refreshed = gateway.Refreshed
	// RelayLink is a connected relay, as the gateway uses it.
	RelayLink = gateway.RelayLink
	// Relay is the handle a connected relay is driven through.
	Relay = gateway.Relay
	// ConnectorOffer is a connector service a person may add a connection
	// to, as the service describes itself.
	ConnectorOffer = gateway.ConnectorOffer
	// ConnectorInfo is what a connector service says it is, and Feature a
	// part of one that is allowed apart from the rest.
	ConnectorInfo = gateway.ConnectorInfo
	Feature       = gateway.Feature
	// Access is what a person may do with a connector.
	Access = gateway.Access
	// Setup is where a hosted connection's account stands, with its parts.
	Setup       = gateway.Setup
	SetupItem   = gateway.SetupItem
	SetupForm   = gateway.SetupForm
	SetupField  = gateway.SetupField
	SetupAction = gateway.SetupAction
	// Rack is a named set of a namespace's tools, each with a mode.
	Rack = gateway.Rack
	// Counts are the service's totals.
	Counts = gateway.Counts
)

// Values of the engines' fields an adapter shows or accepts.
const (
	RoleAdmin = auth.RoleAdmin
	RoleUser  = auth.RoleUser

	MethodProvider = auth.MethodOIDC
	MinPasswordLen = auth.MinPasswordLen

	KindRemote = gateway.KindRemote
	KindRelay  = gateway.KindRelay
	KindHosted = gateway.KindHosted

	SetupNeeded      = gateway.SetupNeeded
	SetupWaiting     = gateway.SetupWaiting
	SetupReady       = gateway.SetupReady
	SetupFailed      = gateway.SetupFailed
	SetupOff         = gateway.SetupOff
	SetupUnreachable = gateway.SetupUnreachable

	ShowText  = gateway.ShowText
	ShowCode  = gateway.ShowCode
	ShowImage = gateway.ShowImage

	AuthNone   = gateway.AuthNone
	AuthBearer = gateway.AuthBearer
	AuthHeader = gateway.AuthHeader

	// DefaultRack is the rack every namespace starts with, and the one an
	// agent is served when nothing names another.
	DefaultRack = gateway.DefaultRack

	ModeOff     = gateway.ModeOff
	ModeDirect  = gateway.ModeDirect
	ModeInherit = gateway.ModeInherit
	ModeDraft   = gateway.ModeDraft
	ModeCustom  = gateway.ModeCustom
	// NewestVersion names the rule a tool was last given, for ModeChange.
	NewestVersion = gateway.NewestVersion

	StateDirect  = gateway.StateDirect
	StateOff     = gateway.StateOff
	StateLate    = gateway.StateLate
	StateDraft   = gateway.StateDraft
	StateCustom  = gateway.StateCustom
	StateChanged = gateway.StateChanged
	StateMissing = gateway.StateMissing

	// MaxResponse bounds what one tool call returns.
	MaxResponse = gateway.MaxResponse

	// ProviderLoginPath and ProviderCallbackPath are where sign-in through
	// a provider starts and where the provider sends the browser back. The
	// provider is told the second, so it is fixed here.
	ProviderLoginPath    = auth.OIDCLoginPath
	ProviderCallbackPath = auth.OIDCCallbackPath
	// ProviderUsernamePath is where a person the provider vouched for
	// chooses their username, the first time they sign in.
	ProviderUsernamePath = auth.OIDCUsernamePath

	// TokenPrefix and CLISecretPrefix tell an access token from a CLI
	// sign-in's secret.
	TokenPrefix     = auth.TokenPrefix
	CLISecretPrefix = auth.CLISecretPrefix

	// DefaultSignInInterval is how often the CLI may ask whether its
	// sign-in was approved.
	DefaultSignInInterval = auth.DefaultDeviceInterval
	// SessionLifetime is how long a browser session lasts without use.
	SessionLifetime = auth.SessionLifetime
)

// Options are the engines a Service drives.
type Options struct {
	// Accounts holds people and their credentials.
	Accounts *auth.Service
	// Provider is sign-in through an OpenID Connect provider, or nil.
	Provider *auth.OIDC
	// Gateway holds connections, tools and calls. Nil builds a service
	// without them: its namespace workflows answer ErrNoGateway.
	Gateway *gateway.Service
	// Logger receives what a workflow did and for whom. Nil discards it.
	Logger *slog.Logger
	// Gate is asked before a shared namespace is made and before somebody
	// is invited to one. The zero Gate says yes.
	Gate Gate
}

// Service is the core. Its methods are the workflows.
type Service struct {
	accounts *auth.Service
	provider *auth.OIDC
	gateway  *gateway.Service
	log      *slog.Logger
	gate     Gate
}

// New returns a Service over its engines.
func New(opts Options) *Service {
	s := &Service{accounts: opts.Accounts, provider: opts.Provider, gateway: opts.Gateway, log: opts.Logger, gate: opts.Gate}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	return s
}

// HasGateway reports whether the service has connections and tools.
func (s *Service) HasGateway() bool { return s.gateway != nil }

// HasProvider reports whether people can sign in through a provider.
func (s *Service) HasProvider() bool { return s.provider != nil }

// Errors a workflow answers with, besides the ones written for a person
// (see UserText).
var (
	// ErrNotSignedIn means the workflow needs an actor and was given none.
	ErrNotSignedIn = errors.New("core: nobody is signed in")
	// ErrRefused means the actor is known and may not do this, by the way
	// they signed in or by what they are.
	ErrRefused = errors.New("core: the actor may not do this")
	// ErrNotFound means what the workflow was about does not exist, or is
	// not the actor's to know about. The two are never told apart.
	ErrNotFound = errors.New("core: not found")
	// ErrNoGateway means the service was built without connections.
	ErrNoGateway = errors.New("core: this server has no gateway")
	// ErrNoRack means a workflow of the agent endpoint was asked by an
	// actor that Serve gave no rack. It is the adapter's mistake, not the
	// actor's.
	ErrNoRack = errors.New("core: the actor is served no rack")
	// ErrInvalidCredential means a presented token or CLI secret is not
	// one, has ended, or belongs to a disabled account.
	ErrInvalidCredential = errors.New("core: the credential is not valid")
)

// Errors of the engines an adapter answers in its own way.
var (
	ErrThrottled       = auth.ErrThrottled
	ErrSignInBusy      = auth.ErrDeviceBusy
	ErrNoSuchTool      = gateway.ErrNoSuchTool
	ErrArguments       = gateway.ErrArguments
	ErrRelayOffline    = gateway.ErrRelayOffline
	ErrRelayNameTaken  = gateway.ErrRelayNameTaken
	ErrRelayNameOther  = gateway.ErrRelayNameOther
	ErrTooManyRelays   = gateway.ErrTooManyRelays
	ErrProviderFailed  = auth.ErrOIDCFailed
	ErrProviderRefused = auth.ErrOIDCNotAllowed
	// ErrUsernameTaken and ErrInvalidUsername refuse a username a person
	// chose: one a user or a namespace has, and one that breaks the rule.
	ErrUsernameTaken   = auth.ErrUsernameTaken
	ErrInvalidUsername = auth.ErrInvalidUsername
)

// SignInError is how a CLI's poll for its sign-in ended, in the words of
// RFC 8628.
type SignInError = auth.DeviceError

// found turns an engine's "no such thing" into the core's, so an adapter
// tests for one error. Anything else passes through.
func found(err error) error {
	if errors.Is(err, auth.ErrNotFound) || errors.Is(err, gateway.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// UserText returns the text of an error written for the person using
// toolrack, or "" when err is anything else and must stay in the log.
func UserText(err error) string {
	var ue auth.UserError
	if errors.As(err, &ue) {
		return ue.Error()
	}
	var pe *auth.PasswordError
	if errors.As(err, &pe) {
		return pe.Error()
	}
	var ge gateway.UserError
	if errors.As(err, &ge) {
		return ge.Error()
	}
	var re refusal
	if errors.As(err, &re) {
		return re.Error()
	}
	return ""
}

// refusal is a workflow's own refusal, worded for the person.
type refusal string

func (r refusal) Error() string { return string(r) }

// errPasswordsDiffer refuses a new password typed two different ways.
func errPasswordsDiffer() error {
	return &auth.PasswordError{Reason: "The two new passwords are not the same."}
}

// LoginPath is the sign-in page.
const LoginPath = auth.LoginPath

// SafeNext returns next when it is a path on this server, and "/"
// otherwise: where a person is sent after signing in never points at
// another site.
func SafeNext(next string) string { return auth.SafeNext(next) }
