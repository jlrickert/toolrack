// Package gateway is the part of toolrackd between an agent and the MCP
// servers it uses. It keeps each user's connections to those servers, a
// catalog of the tools they offer, and the mode the user gave each tool,
// and it carries out the calls an agent makes.
//
// Three rules shape it:
//
//   - A connection, its tools, and its calls belong to one user. Every
//     exported method that takes a user scopes its query by that user; see
//     canUse. The unexported helpers that take only a connection's id
//     (target, store, record) are called after such a check, and Counts and
//     Reseal name no user: one gives totals, the other touches every row.
//   - What an upstream server says (tool names, descriptions, schemas,
//     results, errors) is someone else's text. It is stored and passed on,
//     never interpreted, and a definition that changes is held back until
//     its owner has seen it.
//   - A connection's credential goes only to the server it is for. No
//     method returns it.
//
// The files: connections.go and credentials.go hold what a person sets up,
// session.go the sessions to their servers, catalog.go what those servers
// offer, decisions.go what the person decided about each tool, call.go the
// calls, and service.go the service itself. limits.go has every limit.
package gateway

import "errors"

// UserError is an error whose text is written for the person using toolrack
// and is safe to show them.
type UserError string

func (e UserError) Error() string { return string(e) }

// Errors a caller can tell apart.
const (
	// ErrNotFound means there is no such connection or tool for this user.
	ErrNotFound = UserError("There is no such connection or tool.")
	// ErrNoKey means a credential cannot be stored because the server has no
	// key to seal it with.
	ErrNoKey = UserError("This server cannot store credentials yet. Ask its administrator to set TOOLRACK_SECRET_KEY.")
	// ErrArguments means a call's arguments are not a JSON object, or are
	// larger than MaxArguments.
	ErrArguments = UserError("The arguments must be a JSON object of at most 1 MiB.")
)

// ErrNoSuchTool is the answer to a call for a tool the caller is not
// offered, whatever the reason: it does not exist, belongs to someone else,
// is off, changed, or gone.
var ErrNoSuchTool = errors.New("gateway: no such tool")

// Errors that are toolrackd's own and are shown to nobody.
var (
	// errClosed is the answer to anything asked of a closed service.
	errClosed = errors.New("gateway: closed")
	// errCredential means a connection's stored credential did not open:
	// the key that sealed it is gone, or the row was changed by hand. The
	// connection cannot be used until its owner enters the credential again.
	errCredential = errors.New("gateway: the stored credential cannot be read")
	// errNoResult means a server answered a call with nothing.
	errNoResult = errors.New("gateway: the server sent no result")
	// errTooLarge means a server's answer is larger than MaxResponse.
	errTooLarge = errors.New("gateway: the server's answer is too large")
)

// ReservedName is the connection name toolrack keeps for its own tools.
const ReservedName = "toolrack"

// separator joins a connection's name and a tool's name into the name an
// agent sees.
const separator = "__"

// How a connection's credential is sent.
const (
	AuthNone   = "none"
	AuthBearer = "bearer"
	AuthHeader = "header"
)

// The modes of a tool in a rack.
const (
	// ModeOff: agents served the rack do not see the tool.
	ModeOff = "off"
	// ModeDirect: a call runs at once.
	ModeDirect = "direct"
	// ModeDraft: agents see the tool, and a call to it never runs by
	// itself. It runs as a step of a draft, when a person applies the draft.
	ModeDraft = "draft"
	// ModeCustom: agents see the tool, and a rule on a call's arguments
	// says whether that call runs at once. Every other call to it is as a
	// call to a draft tool.
	ModeCustom = "custom"
	// ModeInherit is not a mode a call meets: it is the setting of a tool
	// that has none of its own in a rack, and so follows its connection's
	// starting mode there.
	ModeInherit = "inherit"
)

// The outcomes of a call, as recorded.
const (
	outcomeOK        = "ok"
	outcomeToolError = "tool_error"
	outcomeFailed    = "failed"
	// outcomeDrafted is a call to a draft-only tool: it was not run, and
	// the agent was told to put it in a draft.
	outcomeDrafted = "drafted"
)

// The kinds of connection.
const (
	// KindRemote is an MCP server toolrackd reaches over HTTP.
	KindRemote = "remote"
	// KindRelay is an MCP server on its owner's machine, reached through a
	// relay the owner runs there.
	KindRelay = "relay"
	// KindHosted is an account on a connector service the operator runs.
	KindHosted = "hosted"
	// KindShared is another namespace's connection that its owner
	// published, added to this one. It holds no address and no
	// credential: its tools are the published connection's.
	KindShared = "shared"
)
