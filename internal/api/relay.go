package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/httpauth"
	"github.com/jlrickert/toolrack/internal/relay"
)

// RelayPath is where a relay connects. The route holds its connection open,
// so the server's request timeout must not apply to it.
const RelayPath = relay.Path

// CapRelay: the server accepts relays at RelayPath. `toolrack relay` needs
// it.
const CapRelay = "relay"

// maxRelayRequests is how many requests toolrackd has open with one relay
// at a time. One more is answered as overloaded without being sent.
const maxRelayRequests = 64

// RelayOptions configures the relay endpoint.
type RelayOptions struct {
	// Core attaches the relay, and is asked on every ping whether the
	// relay's sign-in still works. Asking counts as a use of it, so a
	// relay that stays connected stays signed in.
	Core   *core.Service
	Logger *slog.Logger
	// PingEvery is how often a relay is pinged. Zero means relay.PingEvery.
	PingEvery time.Duration
}

// MountRelay returns a function that registers the relay endpoint.
//
// A relay is the program a person runs on their own machine to offer the MCP
// servers there. Only a token made by `toolrack login` may run one: not a
// token a person made for an agent, and not a browser's session. A relay
// offers servers and answers for them. It adds no connection and changes no
// mode: a signed-in person does that.
func MountRelay(opts RelayOptions) func(chi.Router) {
	e := &relayEndpoint{core: opts.Core, log: opts.Logger, pingEvery: opts.PingEvery}
	if e.log == nil {
		e.log = slog.New(slog.DiscardHandler)
	}
	if e.pingEvery <= 0 {
		e.pingEvery = relay.PingEvery
	}
	return func(r chi.Router) {
		r.With(httpauth.RequireUserNoRedirect).Get(RelayPath, e.serve)
	}
}

type relayEndpoint struct {
	core      *core.Service
	log       *slog.Logger
	pingEvery time.Duration
}

func (e *relayEndpoint) serve(w http.ResponseWriter, r *http.Request) {
	who := actor(r)
	// Who may run a relay is the core's to say. It is asked here as well as
	// when the relay registers, so one that may not is told why in words.
	if !who.MayRelay() {
		http.Error(w, core.RelayNeeds, http.StatusForbidden)
		return
	}
	// A request from a page on another site is refused here: the origin, if
	// one is sent, must be this server's own.
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(relay.MaxFrame)

	// The connection outlives the request that opened it.
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	s := &relaySession{
		conn: conn, ctx: ctx, cancel: cancel, pending: map[uint64]chan relay.Envelope{},
		log: e.log.With("user", who.Person.ID),
	}
	defer s.Close(relay.CodeGoingAway)
	s.seen.Store(time.Now().UnixNano())

	reg, err := s.register()
	if err != nil {
		s.log.Info("a relay did not register", "error", err)
		return
	}
	s.log = s.log.With("relay", reg.Name)
	var (
		handle *core.Relay
		by     core.RelayCredential
	)
	if reg.Project != nil {
		s.log = s.log.With("project", reg.Project.Key)
		attach, cancel := context.WithTimeout(s.ctx, relay.RegisterWithin)
		handle, by, err = e.core.AttachProject(attach, who, *reg.Project, s)
		cancel()
	} else {
		handle, by, err = e.core.AttachRelay(who, reg.Name, s)
	}
	switch {
	case errors.Is(err, core.ErrRelayNameTaken):
		s.Close(relay.CodeNameTaken)
		return
	case errors.Is(err, core.ErrTooManyRelays), errors.Is(err, core.ErrTooManyProjects):
		s.Close(relay.CodeTooMany)
		return
	case err != nil:
		s.log.Warn("a relay could not be attached", "error", err)
		return
	}
	// The relay is attached before it hears so: a request that follows its
	// first message finds it.
	defer handle.Detach()
	version, _ := relay.Choose(reg.Versions)
	if err := s.send(relay.TypeRegistered, 0, relay.Registered{Version: version}); err != nil {
		return
	}
	s.log.Info("a relay connected")
	defer s.log.Info("a relay disconnected")

	go e.heartbeat(s, by)
	s.read(handle)
}

// heartbeat pings the relay, and ends it when the credential it came with
// stops working or it has been silent too long.
func (e *relayEndpoint) heartbeat(s *relaySession, by core.RelayCredential) {
	tick := time.NewTicker(e.pingEvery)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
		}
		ctx, cancel := context.WithTimeout(s.ctx, relay.WriteWithin)
		live, err := e.core.RelayStands(ctx, by)
		cancel()
		switch {
		case err != nil:
			// The database, not the relay. It is asked again next time.
			if s.ctx.Err() == nil {
				s.log.Warn("checking a relay's credential failed", "error", err)
			}
		case !live:
			s.Close(relay.CodeRevoked)
			return
		}
		if time.Since(time.Unix(0, s.seen.Load())) > 3*e.pingEvery {
			s.Close(relay.CodeGoingAway)
			return
		}
		if s.send(relay.TypePing, 0, nil) != nil {
			return
		}
	}
}

// relaySession is one relay's connection. It is the gateway's link to the
// relay.
type relaySession struct {
	conn   *websocket.Conn
	log    *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc
	// seen is when the relay last sent anything, in nanoseconds.
	seen atomic.Int64
	end  sync.Once

	mu sync.Mutex
	// pending is the requests waiting for an answer, by id.
	pending map[uint64]chan relay.Envelope
	next    uint64
}

// send writes one message. It runs under the session's context and never
// under a caller's: a write that stops half way leaves the connection
// unusable for everyone.
func (s *relaySession) send(typ string, id uint64, body interface{ Validate() error }) error {
	frame, err := relay.Encode(typ, id, body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(s.ctx, relay.WriteWithin)
	defer cancel()
	if err := s.conn.Write(ctx, websocket.MessageText, frame); err != nil {
		s.Close(relay.CodeGoingAway)
		return err
	}
	return nil
}

// Close ends the connection, telling the relay why if it can still hear.
func (s *relaySession) Close(code string) {
	s.end.Do(func() {
		if frame, err := relay.Encode(relay.TypeError, 0, relay.Error{Code: code}); err == nil {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 2*time.Second)
			_ = s.conn.Write(ctx, websocket.MessageText, frame)
			cancel()
		}
		s.cancel()
		_ = s.conn.CloseNow()
	})
}

// register reads the relay's first message.
func (s *relaySession) register() (relay.Register, error) {
	ctx, cancel := context.WithTimeout(s.ctx, relay.RegisterWithin)
	defer cancel()
	env, err := s.receive(ctx)
	if err != nil {
		return relay.Register{}, err
	}
	if env.Type != relay.TypeRegister {
		s.Close(relay.CodeBadMessage)
		return relay.Register{}, relay.ErrInvalid
	}
	reg, err := relay.Decode[relay.Register](env)
	if err != nil {
		s.Close(relay.CodeBadMessage)
		return reg, err
	}
	if _, ok := relay.Choose(reg.Versions); !ok {
		s.Close(relay.CodeUnsupported)
		return reg, relay.Fail(relay.CodeUnsupported, "")
	}
	return reg, nil
}

// receive reads one message.
func (s *relaySession) receive(ctx context.Context) (relay.Envelope, error) {
	typ, data, err := s.conn.Read(ctx)
	if err != nil {
		return relay.Envelope{}, err
	}
	if typ != websocket.MessageText {
		s.Close(relay.CodeBadMessage)
		return relay.Envelope{}, relay.ErrInvalid
	}
	env, err := relay.Open(data)
	if err != nil {
		s.Close(relay.CodeBadMessage)
		return env, err
	}
	s.seen.Store(time.Now().UnixNano())
	return env, nil
}

// read handles what the relay sends until the connection ends. A message
// that breaks the contract ends it.
func (s *relaySession) read(handle *core.Relay) {
	for {
		env, err := s.receive(s.ctx)
		if err != nil {
			return
		}
		switch env.Type {
		case relay.TypePong:
		case relay.TypePing:
			if s.send(relay.TypePong, 0, nil) != nil {
				return
			}
		case relay.TypeOffer:
			offer, err := relay.Decode[relay.Offer](env)
			if err != nil {
				s.Close(relay.CodeBadMessage)
				return
			}
			handle.Offer(offer.Servers)
		case relay.TypeDeclare:
			declared, err := relay.Decode[relay.Declare](env)
			if err != nil {
				s.Close(relay.CodeBadMessage)
				return
			}
			ctx, cancel := context.WithTimeout(s.ctx, relay.WriteWithin)
			err = handle.Declare(ctx, declared)
			cancel()
			if err != nil {
				s.log.Warn("a project's declaration could not be kept", "error", err)
				s.Close(relay.CodeGoingAway)
				return
			}
		case relay.TypeChanged:
			changed, err := relay.Decode[relay.Changed](env)
			if err != nil {
				s.Close(relay.CodeBadMessage)
				return
			}
			handle.Changed(changed.Server)
		case relay.TypeListed, relay.TypeCalled, relay.TypeError:
			if env.ID == 0 {
				if e, err := relay.Decode[relay.Error](env); err == nil && env.Type == relay.TypeError {
					s.log.Info("a relay is leaving", "code", e.Code)
					return
				}
				s.Close(relay.CodeBadMessage)
				return
			}
			s.deliver(env)
		default:
			s.Close(relay.CodeBadMessage)
			return
		}
	}
}

// deliver hands an answer to whoever asked. Nobody may be waiting any more;
// then it is dropped.
func (s *relaySession) deliver(env relay.Envelope) {
	s.mu.Lock()
	ch := s.pending[env.ID]
	delete(s.pending, env.ID)
	s.mu.Unlock()
	if ch != nil {
		ch <- env
	}
}

// ask sends a request and waits for its answer.
func (s *relaySession) ask(ctx context.Context, typ string, body interface{ Validate() error }) (relay.Envelope, error) {
	ch := make(chan relay.Envelope, 1)
	s.mu.Lock()
	if len(s.pending) >= maxRelayRequests {
		s.mu.Unlock()
		return relay.Envelope{}, relay.Fail(relay.CodeOverloaded, "")
	}
	s.next++
	id := s.next
	s.pending[id] = ch
	s.mu.Unlock()
	forget := func() {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
	}

	if err := s.send(typ, id, body); err != nil {
		forget()
		var tooLarge *relay.Error
		if errors.As(err, &tooLarge) {
			return relay.Envelope{}, err
		}
		return relay.Envelope{}, core.ErrRelayOffline
	}
	select {
	case env := <-ch:
		return env, nil
	case <-s.ctx.Done():
		forget()
		return relay.Envelope{}, core.ErrRelayOffline
	case <-ctx.Done():
		forget()
		// Nobody waits for the answer now. Telling the relay is a favor to
		// it, and must not hold the caller up.
		go func() { _ = s.send(relay.TypeCancel, id, nil) }()
		return relay.Envelope{}, ctx.Err()
	}
}

// answer reads the answer to a request as a T, or as the error the relay
// gave in its place.
func answer[T interface{ Validate() error }](s *relaySession, env relay.Envelope, want string) (T, error) {
	var zero T
	switch env.Type {
	case want:
		body, err := relay.Decode[T](env)
		var said *relay.Error
		if err != nil && !errors.As(err, &said) {
			s.Close(relay.CodeBadMessage)
			return zero, core.ErrRelayOffline
		}
		return body, err
	case relay.TypeError:
		e, err := relay.Decode[relay.Error](env)
		if err != nil {
			s.Close(relay.CodeBadMessage)
			return zero, core.ErrRelayOffline
		}
		return zero, &e
	}
	s.Close(relay.CodeBadMessage)
	return zero, core.ErrRelayOffline
}

// ListTools asks the relay for a server's tools. A definition that is not
// an MCP tool is left out.
func (s *relaySession) ListTools(ctx context.Context, server string) ([]*mcp.Tool, error) {
	env, err := s.ask(ctx, relay.TypeList, relay.List{Server: server})
	if err != nil {
		return nil, err
	}
	listed, err := answer[relay.Listed](s, env, relay.TypeListed)
	if err != nil {
		return nil, err
	}
	tools := make([]*mcp.Tool, 0, len(listed.Tools))
	for _, raw := range listed.Tools {
		var t mcp.Tool
		if json.Unmarshal(raw, &t) == nil {
			tools = append(tools, &t)
		}
	}
	return tools, nil
}

// CallTool asks the relay to run one tool.
func (s *relaySession) CallTool(ctx context.Context, server, tool string, args json.RawMessage) (*mcp.CallToolResult, error) {
	env, err := s.ask(ctx, relay.TypeCall, relay.Call{Server: server, Tool: tool, Arguments: args})
	if err != nil {
		return nil, err
	}
	called, err := answer[relay.Called](s, env, relay.TypeCalled)
	if err != nil {
		return nil, err
	}
	var res mcp.CallToolResult
	if err := json.Unmarshal(called.Result, &res); err != nil {
		return nil, relay.Fail(relay.CodeRefused, "the result is not an MCP result")
	}
	return &res, nil
}
