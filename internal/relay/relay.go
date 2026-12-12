// Package relay is the contract between toolrackd and a relay: the program a
// person runs on their own machine (`toolrack relay`) to offer MCP servers
// that exist only there.
//
// The relay opens one WebSocket to toolrackd at Path and keeps it. Every
// message is an Envelope. The relay registers and says which servers it
// offers; from then on toolrackd asks it to list a server's tools or to call
// one, and the relay answers.
//
// toolrackd names only a server and a tool the relay offered. What a server
// is (a command, an address, its environment) stays on the relay's machine
// and has no place in any message here.
//
// A relay that `toolrack mcp` runs for a project registers with that
// project and sends a Declare in place of an Offer: the project's servers
// and the mode its file gives each of their tools. That is protocol
// version 2.
//
// Both ends treat the other as hostile: a message is decoded strictly, held
// to the limits below, and checked before it is used.
package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
	"unicode/utf8"
)

// Path is where a relay connects.
const Path = "/api/v1/relay"

// Limits. Both ends hold to them.
const (
	// MaxFrame bounds one message.
	MaxFrame = 8 << 20
	// MaxResult bounds the result of one call.
	MaxResult = 4 << 20
	// MaxServers is how many servers one relay may offer.
	MaxServers = 32
	// MaxNameLen bounds the name of a relay and of a server.
	MaxNameLen = 32
	// MaxMessageLen bounds the text of an Error. It is for a log.
	MaxMessageLen = 1024
	// MaxProjectServers is how many servers one project may declare, and
	// MaxDeclaredTools how many tools of one server it may give a mode.
	MaxProjectServers = 16
	MaxDeclaredTools  = 256
	// MaxLabelLen bounds a project's label, MaxToolLen the name of a tool
	// in a declaration, and MaxRuleLen a rule, in characters.
	MaxLabelLen = 64
	MaxToolLen  = 256
	MaxRuleLen  = 1000
)

// Times.
const (
	// PingEvery is how often toolrackd pings a relay. Either end gives up
	// on the other after SilentAfter without a message.
	PingEvery   = 25 * time.Second
	SilentAfter = 3 * PingEvery
	// RegisterWithin is how long a relay has to register after connecting.
	RegisterWithin = 10 * time.Second
	// WriteWithin bounds sending one message.
	WriteWithin = 10 * time.Second
)

// Versions are the protocol versions this build speaks, oldest first.
var Versions = []int{1, 2}

// ProjectVersion is the first version a project's relay can speak.
const ProjectVersion = 2

// Choose returns the newest version both ends speak, or false.
func Choose(offered []int) (int, bool) {
	best, ok := 0, false
	for _, v := range offered {
		if slices.Contains(Versions, v) && v > best {
			best, ok = v, true
		}
	}
	return best, ok
}

// Message types.
const (
	// TypeRegister is the relay's first message; TypeRegistered answers it.
	TypeRegister   = "register"
	TypeRegistered = "registered"
	// TypeOffer is the relay's whole list of servers, sent whenever it
	// changes.
	TypeOffer = "offer"
	// TypeList and TypeCall are toolrackd's requests. TypeListed and
	// TypeCalled answer them, or TypeError does, under the same id.
	TypeList   = "list"
	TypeListed = "listed"
	TypeCall   = "call"
	TypeCalled = "called"
	// TypeError with an id is the answer to that request. Without one it
	// says why the sender is about to close the connection.
	TypeError = "error"
	// TypeCancel tells the relay that nobody waits for a request any more.
	TypeCancel = "cancel"
	// TypeDeclare is a project's whole list of servers with the modes of
	// their tools, sent by a project's relay whenever it changes. Such a
	// relay sends no TypeOffer.
	TypeDeclare = "declare"
	// TypeChanged is the relay saying one server's tools changed.
	TypeChanged = "changed"
	TypePing    = "ping"
	TypePong    = "pong"
)

// Error codes.
const (
	// Answers to one request.
	CodeUnknownServer = "unknown_server"
	CodeUnknownTool   = "unknown_tool"
	// CodeUnavailable: the server is not running just now.
	CodeUnavailable = "unavailable"
	// CodeRefused: the server answered and would not run the request.
	CodeRefused    = "refused"
	CodeTimeout    = "timeout"
	CodeOverloaded = "overloaded"
	CodeCancelled  = "cancelled"
	CodeTooLarge   = "too_large"

	// Reasons a connection ends.
	CodeBadMessage  = "bad_message"
	CodeUnsupported = "unsupported_version"
	CodeNameTaken   = "name_taken"
	CodeTooMany     = "too_many_relays"
	CodeRevoked     = "credential_revoked"
	CodeDisconnect  = "disconnected"
	CodeGoingAway   = "going_away"
)

// Envelope is one message. V is the envelope's own format and is always 1;
// the protocol version is agreed when the relay registers.
type Envelope struct {
	V int `json:"v"`
	// ID ties an answer to its request. Zero means the message is neither.
	ID      uint64          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Register is the relay introducing itself.
type Register struct {
	// Name tells one person's relays apart, such as "laptop".
	Name     string `json:"name"`
	Versions []int  `json:"versions"`
	// Project, when set, makes this the relay of one project: what it
	// offers is the project's, and is served only where the project is.
	Project *Project `json:"project,omitempty"`
}

// Project names a directory on the relay's machine. Key tells it from the
// person's other projects and is made on that machine; Label is what the
// person is shown, and is text like any other the relay sends.
type Project struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// The modes a declaration may give. They are toolrack's modes by name.
const (
	ModeOff    = "off"
	ModeDirect = "direct"
	ModeDraft  = "draft"
	ModeCustom = "custom"
)

// Declare is every server of a project, with the modes its file gives.
type Declare struct {
	Servers []Declared `json:"servers"`
}

// Declared is one server of a project. Up says it is running now. Mode is
// the mode of each of its tools that Tools does not name: off, direct or
// draft.
type Declared struct {
	Name  string         `json:"name"`
	Up    bool           `json:"up"`
	Mode  string         `json:"mode"`
	Tools []DeclaredTool `json:"tools,omitempty"`
}

// DeclaredTool is the mode of one tool, by its exact name. Rule is the
// rule of a tool whose mode is custom, and is empty otherwise.
type DeclaredTool struct {
	Name string `json:"name"`
	Mode string `json:"mode"`
	Rule string `json:"rule,omitempty"`
}

// Registered tells the relay it may begin.
type Registered struct {
	Version int `json:"version"`
}

// Offer is every server the relay offers now.
type Offer struct {
	Servers []string `json:"servers"`
}

// List asks for a server's tools.
type List struct {
	Server string `json:"server"`
}

// Listed is a server's tools, each an MCP tool definition as the server
// gave it.
type Listed struct {
	Tools []json.RawMessage `json:"tools"`
}

// Call asks for one tool to be run.
type Call struct {
	Server    string          `json:"server"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
}

// Called is the MCP result of a call, as the server gave it.
type Called struct {
	Result json.RawMessage `json:"result"`
}

// Changed names a server whose tools changed.
type Changed struct {
	Server string `json:"server"`
}

// Error says what went wrong. Message is the sender's own text: it goes to
// a log and is never shown to a person or an agent.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

func (e *Error) Error() string {
	if e.Message == "" {
		return "relay: " + e.Code
	}
	return "relay: " + e.Code + ": " + e.Message
}

// Fail returns an Error with a message cut to MaxMessageLen.
func Fail(code, message string) *Error {
	if len(message) > MaxMessageLen {
		message = message[:MaxMessageLen]
	}
	return &Error{Code: code, Message: message}
}

var name = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidName reports whether s can name a relay or a server: lower-case
// letters and digits in groups joined by single hyphens.
func ValidName(s string) bool {
	return len(s) <= MaxNameLen && name.MatchString(s)
}

// ErrInvalid is what a message that breaks the contract fails with.
var ErrInvalid = errors.New("relay: invalid message")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// Validate reports whether the payload is one the contract allows.
func (r Register) Validate() error {
	if !ValidName(r.Name) {
		return invalid("the relay's name")
	}
	if len(r.Versions) == 0 || len(r.Versions) > 16 {
		return invalid("the versions")
	}
	if p := r.Project; p != nil {
		if !ValidName(p.Key) || !slices.Contains(r.Versions, ProjectVersion) {
			return invalid("the project")
		}
		if utf8.RuneCountInString(p.Label) > MaxLabelLen || !printable(p.Label) {
			return invalid("the project's label")
		}
	}
	return nil
}

// printable reports whether s is text with no control characters.
func printable(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// Validate reports whether the payload is one the contract allows.
func (d Declare) Validate() error {
	if len(d.Servers) > MaxProjectServers {
		return invalid("more than %d servers", MaxProjectServers)
	}
	seen := make(map[string]bool, len(d.Servers))
	for _, s := range d.Servers {
		if !ValidName(s.Name) || seen[s.Name] {
			return invalid("a server's name")
		}
		seen[s.Name] = true
		if s.Mode != ModeOff && s.Mode != ModeDirect && s.Mode != ModeDraft {
			return invalid("the mode of the server %s", s.Name)
		}
		if len(s.Tools) > MaxDeclaredTools {
			return invalid("more than %d tools", MaxDeclaredTools)
		}
		tools := make(map[string]bool, len(s.Tools))
		for _, t := range s.Tools {
			if t.Name == "" || len(t.Name) > MaxToolLen || !printable(t.Name) || tools[t.Name] {
				return invalid("a tool's name")
			}
			tools[t.Name] = true
			switch t.Mode {
			case ModeOff, ModeDirect, ModeDraft:
				if t.Rule != "" {
					return invalid("a rule goes with custom")
				}
			case ModeCustom:
				if t.Rule == "" || utf8.RuneCountInString(t.Rule) > MaxRuleLen || !utf8.ValidString(t.Rule) {
					return invalid("a tool's rule")
				}
			default:
				return invalid("a tool's mode")
			}
		}
	}
	return nil
}

// Validate reports whether the payload is one the contract allows.
func (r Registered) Validate() error {
	if !slices.Contains(Versions, r.Version) {
		return invalid("version %d", r.Version)
	}
	return nil
}

// Validate reports whether the payload is one the contract allows.
func (o Offer) Validate() error {
	if len(o.Servers) > MaxServers {
		return invalid("more than %d servers", MaxServers)
	}
	seen := make(map[string]bool, len(o.Servers))
	for _, s := range o.Servers {
		if !ValidName(s) || seen[s] {
			return invalid("a server's name")
		}
		seen[s] = true
	}
	return nil
}

// Validate reports whether the payload is one the contract allows.
func (l List) Validate() error {
	if !ValidName(l.Server) {
		return invalid("the server's name")
	}
	return nil
}

// Validate reports whether the payload is one the contract allows.
func (Listed) Validate() error { return nil }

// Validate reports whether the payload is one the contract allows.
func (c Call) Validate() error {
	if !ValidName(c.Server) || c.Tool == "" {
		return invalid("the server or the tool")
	}
	if a := bytes.TrimSpace(c.Arguments); len(a) == 0 || a[0] != '{' {
		return invalid("the arguments")
	}
	return nil
}

// Validate reports whether the payload is one the contract allows.
func (c Called) Validate() error {
	if len(c.Result) == 0 {
		return invalid("no result")
	}
	if len(c.Result) > MaxResult {
		return Fail(CodeTooLarge, "")
	}
	return nil
}

// Validate reports whether the payload is one the contract allows.
func (c Changed) Validate() error {
	if !ValidName(c.Server) {
		return invalid("the server's name")
	}
	return nil
}

// Validate reports whether the payload is one the contract allows.
func (e Error) Validate() error {
	if e.Code == "" || len(e.Code) > 64 || len(e.Message) > MaxMessageLen {
		return invalid("the error")
	}
	return nil
}

// payload is what every message body can do.
type payload interface{ Validate() error }

// Encode returns the message of typ carrying body. A nil body means the
// message has none, as a ping does.
func Encode(typ string, id uint64, body payload) ([]byte, error) {
	env := Envelope{V: 1, ID: id, Type: typ}
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("relay: encode %s: %w", typ, err)
		}
		env.Payload = raw
	}
	out, err := json.Marshal(env)
	if err != nil {
		return nil, fmt.Errorf("relay: encode %s: %w", typ, err)
	}
	if len(out) > MaxFrame {
		return nil, Fail(CodeTooLarge, "")
	}
	return out, nil
}

// strict decodes data into v, refusing a field v does not have and anything
// after the value.
func strict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return invalid("%v", err)
	}
	if dec.More() {
		return invalid("more than one value")
	}
	return nil
}

// Open reads one message's envelope.
func Open(frame []byte) (Envelope, error) {
	var env Envelope
	if len(frame) > MaxFrame {
		return env, invalid("too large")
	}
	if err := strict(frame, &env); err != nil {
		return env, err
	}
	if env.V != 1 || env.Type == "" {
		return env, invalid("the envelope")
	}
	return env, nil
}

// Decode reads and checks a message's body as a T.
func Decode[T payload](env Envelope) (T, error) {
	var body T
	if len(env.Payload) == 0 {
		return body, invalid("%s has no body", env.Type)
	}
	if err := strict(env.Payload, &body); err != nil {
		return body, err
	}
	return body, body.Validate()
}
