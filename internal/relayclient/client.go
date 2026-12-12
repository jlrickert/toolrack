package relayclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/jlrickert/toolrack/internal/relay"
)

// Options is what a relay runs with.
type Options struct {
	// Server is the toolrack server's address, and Credential the CLI
	// sign-in of the person the relay acts for.
	Server, Credential string
	UserAgent          string
	// Version is the relay's version, which it tells local servers.
	Version string
	// Name is the relay's name. It overrides the file's.
	Name   string
	Config Config
	// Environ is the relay's own environment, as os.Environ returns it,
	// and Home the person's home directory.
	Environ []string
	Home    string
	Logger  *slog.Logger
	Times   Times

	// Project, when set, makes this the relay of one project: it
	// registers as that project's and declares Modes, the mode its file
	// gives each server's tools, in place of an offer. A server Modes does
	// not name is declared draft.
	Project *relay.Project
	Modes   map[string]Modes
	// StartOnConnect leaves the local servers unstarted until the toolrack
	// server has taken this relay, so that one it will not have runs
	// nothing.
	StartOnConnect bool
	// OnListed, when set, is told each time the toolrack server was given
	// a server's tools.
	OnListed func(server string)
}

// Modes is the mode of one project server's tools: Mode for each tool that
// Tools does not name.
type Modes struct {
	Mode  string
	Tools []relay.DeclaredTool
}

// ErrStopped is what Run returns when the toolrack server told the relay to
// stay away: its owner disconnected it.
var ErrStopped = errors.New("the relay was disconnected, or forgotten, from the toolrack server's Relays page")

// Refused is what Run returns when the toolrack server will not have this
// relay, and trying again would not help.
type Refused struct{ Reason string }

func (r *Refused) Error() string { return r.Reason }

// Relay is the local servers and the connection that offers them.
type Relay struct {
	opts   Options
	log    *slog.Logger
	times  Times
	locals map[string]*local
	// changed carries what the local servers report, for whichever
	// connection is open.
	changed chan change
	// begin starts the local servers, once. Run sets it.
	begin func()
}

type change struct {
	server string
	offer  bool
}

// New returns a relay for opts. Nothing is started until Run or Check.
func New(opts Options) *Relay {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Name == "" {
		opts.Name = opts.Config.Name
	}
	r := &Relay{
		opts: opts, log: opts.Logger, times: opts.Times.orDefault(),
		locals: map[string]*local{}, changed: make(chan change, 4*relay.MaxServers),
	}
	for name, cfg := range opts.Config.Servers {
		r.locals[name] = newLocal(name, cfg, opts, r.report)
	}
	return r
}

// report queues a local server's news. When nobody has read for a long
// time the news is dropped: the next connection starts from what is true
// then.
func (r *Relay) report(server string, offer bool) {
	select {
	case r.changed <- change{server, offer}:
	default:
	}
}

// start runs every local server until ctx ends, and returns a function
// that waits for them to stop.
func (r *Relay) start(ctx context.Context) func() {
	var wg sync.WaitGroup
	for _, l := range r.locals {
		wg.Go(func() { l.run(ctx) })
	}
	return wg.Wait
}

// declare is every server of the project, with whether it is running now
// and the modes its file gives.
func (r *Relay) declare() relay.Declare {
	var d relay.Declare
	for _, name := range r.opts.Config.Names() {
		m, ok := r.opts.Modes[name]
		if !ok || m.Mode == "" {
			m.Mode = relay.ModeDraft
		}
		d.Servers = append(d.Servers, relay.Declared{Name: name, Up: r.locals[name].up(), Mode: m.Mode, Tools: m.Tools})
	}
	return d
}

// tell sends what the relay offers now: a project's declaration, or the
// list of the servers that are up.
func (s *session) tell() error {
	if s.relay.opts.Project != nil {
		return s.send(relay.TypeDeclare, 0, s.relay.declare())
	}
	return s.send(relay.TypeOffer, 0, s.relay.offer())
}

// offer is the servers that are running now.
func (r *Relay) offer() relay.Offer {
	var up []string
	for _, name := range r.opts.Config.Names() {
		if r.locals[name].up() {
			up = append(up, name)
		}
	}
	return relay.Offer{Servers: up}
}

// Checked is what Check found for one server.
type Checked struct {
	Server string
	// Tools are the names of the tools it would offer. Err says why it
	// could not be started or reached.
	Tools []string
	Err   error
}

// Check starts each server once, lists the tools the relay would offer for
// it, and stops it again. It connects to nothing else.
func (r *Relay) Check(ctx context.Context) []Checked {
	out := make([]Checked, len(r.opts.Config.Servers))
	var wg sync.WaitGroup
	for i, name := range r.opts.Config.Names() {
		wg.Go(func() {
			l := newLocal(name, r.opts.Config.Servers[name], r.opts, func(string, bool) {})
			ctx, stop := context.WithCancel(ctx)
			defer stop()
			up := make(chan struct{})
			l.notify = func(_ string, offer bool) {
				if offer && l.up() {
					select {
					case up <- struct{}{}:
					default:
					}
				}
			}
			done := make(chan error, 1)
			go func() { done <- l.serve(ctx) }()
			out[i] = Checked{Server: name}
			select {
			case <-up:
				for _, raw := range l.listing() {
					var tool struct {
						Name string `json:"name"`
					}
					_ = json.Unmarshal(raw, &tool)
					out[i].Tools = append(out[i].Tools, tool.Name)
				}
				stop()
				// It was asked to stop; how it ended says nothing.
				_ = <-done //nolint:staticcheck // the value is dropped on purpose
			case err := <-done:
				if err == nil {
					err = errors.New("the server stopped at once")
				}
				out[i].Err = err
			}
		})
	}
	wg.Wait()
	return out
}

// Run starts the local servers, connects to the toolrack server, and
// serves it until ctx ends. A lost connection is opened again. It returns
// nil when ctx ended, ErrStopped when the relay was disconnected by its
// owner, and a *Refused when the server will not have it.
func (r *Relay) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	var (
		once sync.Once
		wait = func() {}
	)
	r.begin = func() { once.Do(func() { wait = r.start(ctx) }) }
	if !r.opts.StartOnConnect {
		r.begin()
	}
	defer func() {
		cancel()
		// Nothing starts them after this.
		once.Do(func() {})
		wait()
	}()

	delay := r.times.RedialMin
	quiet := false
	for {
		served, err := r.connect(ctx)
		var refused *Refused
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, ErrStopped), errors.As(err, &refused):
			return err
		}
		if served {
			delay, quiet = r.times.RedialMin, false
		}
		// One line for an outage, however many tries it takes.
		if !quiet {
			r.log.Warn("not connected to the toolrack server; trying again", "error", err)
			quiet = true
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		delay = min(2*delay, r.times.RedialMax)
	}
}

// address returns where the relay connects: the server's address with the
// WebSocket scheme that matches it.
func (r *Relay) address() (string, error) {
	u, err := url.Parse(r.opts.Server)
	if err != nil || u.Host == "" {
		return "", &Refused{fmt.Sprintf("%q is not a server's address", r.opts.Server)}
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	default:
		return "", &Refused{fmt.Sprintf("%q is not an http or https address", r.opts.Server)}
	}
	u.Path, u.RawQuery, u.Fragment = relay.Path, "", ""
	return u.String(), nil
}

// connect opens one connection and serves it until it ends. served says
// the relay got as far as being registered.
func (r *Relay) connect(ctx context.Context) (served bool, err error) {
	address, err := r.address()
	if err != nil {
		return false, err
	}
	header := http.Header{"Authorization": {"Bearer " + r.opts.Credential}}
	if r.opts.UserAgent != "" {
		header.Set("User-Agent", r.opts.UserAgent)
	}
	dialCtx, cancelDial := context.WithTimeout(ctx, relay.RegisterWithin)
	conn, res, err := websocket.Dial(dialCtx, address, &websocket.DialOptions{HTTPHeader: header})
	cancelDial()
	if res != nil && res.Body != nil {
		_ = res.Body.Close()
	}
	if err != nil {
		if res != nil {
			switch res.StatusCode {
			case http.StatusUnauthorized:
				return false, &Refused{"the server does not accept this sign-in or token. Run `toolrack login`, or use a token that works"}
			case http.StatusForbidden:
				return false, &Refused{"the server runs a relay only on the sign-in `toolrack login` makes or on an access token made to manage, and this credential is neither"}
			case http.StatusNotFound:
				return false, &Refused{"the server does not accept relays"}
			}
		}
		return false, err
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(relay.MaxFrame)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := &session{relay: r, conn: conn, ctx: ctx, running: map[uint64]context.CancelFunc{}}

	if err := s.send(relay.TypeRegister, 0, relay.Register{Name: r.opts.Name, Versions: relay.Versions, Project: r.opts.Project}); err != nil {
		return false, err
	}
	env, err := s.receive(relay.RegisterWithin)
	if err != nil {
		return false, err
	}
	if env.Type != relay.TypeRegistered {
		return false, s.ended(env)
	}
	if _, err := relay.Decode[relay.Registered](env); err != nil {
		return false, &Refused{"the server speaks a version of the relay protocol this toolrack does not. Run `toolrack update`"}
	}
	r.log.Info("connected to the toolrack server", "server", r.opts.Server, "relay", r.opts.Name)
	if r.begin != nil {
		r.begin()
	}

	// Whatever the servers reported while nothing was connected is stale:
	// the offer sent now is what is true.
	for len(r.changed) > 0 {
		<-r.changed
	}
	if err := s.tell(); err != nil {
		return true, err
	}
	go s.forward()
	return true, s.read()
}

// session is one connection to the toolrack server.
type session struct {
	relay *Relay
	conn  *websocket.Conn
	ctx   context.Context

	mu sync.Mutex
	// running is the requests being answered, by id, each with what stops
	// it.
	running map[uint64]context.CancelFunc
}

func (s *session) send(typ string, id uint64, body interface{ Validate() error }) error {
	frame, err := relay.Encode(typ, id, body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(s.ctx, relay.WriteWithin)
	defer cancel()
	return s.conn.Write(ctx, websocket.MessageText, frame)
}

// receive reads one message, giving up after within.
func (s *session) receive(within time.Duration) (relay.Envelope, error) {
	ctx, cancel := context.WithTimeout(s.ctx, within)
	defer cancel()
	typ, data, err := s.conn.Read(ctx)
	if err != nil {
		return relay.Envelope{}, err
	}
	if typ != websocket.MessageText {
		return relay.Envelope{}, relay.ErrInvalid
	}
	return relay.Open(data)
}

// ended turns the server's parting message into why the connection ended.
func (s *session) ended(env relay.Envelope) error {
	said, err := relay.Decode[relay.Error](env)
	if env.Type != relay.TypeError || err != nil {
		return relay.ErrInvalid
	}
	switch said.Code {
	case relay.CodeDisconnect:
		return ErrStopped
	case relay.CodeRevoked:
		return &Refused{"the sign-in or token this relay used has ended. Run `toolrack login`, or use a new token"}
	case relay.CodeUnsupported:
		return &Refused{"the server speaks a version of the relay protocol this toolrack does not. Run `toolrack update`"}
	case relay.CodeNameTaken:
		// It may be this relay's own last connection, which the server has
		// not yet noticed is gone. So this is tried again.
		if s.relay.opts.Project != nil {
			return errors.New("another toolrack is forwarding this project's servers; this one takes over when that one stops")
		}
		return fmt.Errorf("a relay named %q is already connected for you, or the name is a project's; give this one another name with --name if that is a different machine", s.relay.opts.Name)
	case relay.CodeTooMany:
		return errors.New("you have as many relays connected, or remembered, as one person can have; forget one on the Relays page")
	}
	return fmt.Errorf("the server closed the connection (%s)", said.Code)
}

// forward tells the server what the local servers report.
func (s *session) forward() {
	for {
		select {
		case <-s.ctx.Done():
			return
		case c := <-s.relay.changed:
			var err error
			if c.offer {
				err = s.tell()
			} else {
				err = s.send(relay.TypeChanged, 0, relay.Changed{Server: c.server})
			}
			if err != nil {
				return
			}
		}
	}
}

// read answers the server until the connection ends.
func (s *session) read() error {
	for {
		env, err := s.receive(relay.SilentAfter)
		if err != nil {
			return err
		}
		switch env.Type {
		case relay.TypePing:
			if err := s.send(relay.TypePong, 0, nil); err != nil {
				return err
			}
		case relay.TypePong:
		case relay.TypeCancel:
			s.mu.Lock()
			stop := s.running[env.ID]
			s.mu.Unlock()
			if stop != nil {
				stop()
			}
		case relay.TypeList:
			req, err := relay.Decode[relay.List](env)
			if err != nil || env.ID == 0 {
				return relay.ErrInvalid
			}
			s.answer(env.ID, func(context.Context) (string, interface{ Validate() error }, error) {
				l := s.relay.locals[req.Server]
				switch {
				case l == nil:
					return "", nil, relay.Fail(relay.CodeUnknownServer, "")
				case !l.up():
					return "", nil, relay.Fail(relay.CodeUnavailable, "")
				}
				if told := s.relay.opts.OnListed; told != nil {
					defer told(req.Server)
				}
				return relay.TypeListed, relay.Listed{Tools: l.listing()}, nil
			})
		case relay.TypeCall:
			req, err := relay.Decode[relay.Call](env)
			if err != nil || env.ID == 0 {
				return relay.ErrInvalid
			}
			s.answer(env.ID, func(ctx context.Context) (string, interface{ Validate() error }, error) {
				l := s.relay.locals[req.Server]
				if l == nil {
					return "", nil, relay.Fail(relay.CodeUnknownServer, "")
				}
				result, err := l.call(ctx, req.Tool, req.Arguments)
				if err != nil {
					return "", nil, err
				}
				return relay.TypeCalled, relay.Called{Result: result}, nil
			})
		case relay.TypeError:
			return s.ended(env)
		default:
			// A type this build does not know. A server that agreed on
			// this protocol version does not send one.
			return relay.ErrInvalid
		}
	}
}

// answer runs work for one request apart from the reader, and sends what
// it returns under the request's id.
func (s *session) answer(id uint64, work func(context.Context) (string, interface{ Validate() error }, error)) {
	ctx, stop := context.WithCancel(s.ctx)
	s.mu.Lock()
	s.running[id] = stop
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.running, id)
			s.mu.Unlock()
			stop()
		}()
		typ, body, err := work(ctx)
		var said *relay.Error
		switch {
		case err == nil:
			err = s.send(typ, id, body)
			if errors.As(err, &said) {
				// The answer did not fit a message.
				_ = s.send(relay.TypeError, id, *said)
			}
		case errors.As(err, &said):
			_ = s.send(relay.TypeError, id, *said)
		default:
			_ = s.send(relay.TypeError, id, *relay.Fail(relay.CodeUnavailable, err.Error()))
		}
	}()
}
