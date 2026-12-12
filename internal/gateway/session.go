package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/jlrickert/toolrack/internal/netguard"
	"github.com/jlrickert/toolrack/internal/relay"
)

// serverSession is an open MCP session to one connection's server.
type serverSession interface {
	// ListTools returns the tools the server offers, at most maxToolsListed.
	ListTools(ctx context.Context) ([]*mcp.Tool, error)
	// CallTool runs one tool with the JSON object args.
	CallTool(ctx context.Context, name string, args json.RawMessage) (*mcp.CallToolResult, error)
	Close() error
}

// upstreamError marks a failure as the server's: it could not be reached,
// refused the session, or did not answer. Anything else that goes wrong on
// the way to a server (the database, toolrackd closing) is toolrackd's own
// and is reported as such.
type upstreamError struct{ err error }

func (e *upstreamError) Error() string { return e.err.Error() }
func (e *upstreamError) Unwrap() error { return e.err }

// fromUpstream marks err as the server's.
func fromUpstream(err error) error {
	if err == nil {
		return nil
	}
	return &upstreamError{err}
}

// unusable reports whether err means the connection cannot be used as it
// is, which its owner can mend, rather than that toolrackd itself failed.
func unusable(err error) bool {
	var up *upstreamError
	return errors.As(err, &up) || errors.Is(err, errCredential)
}

// timedOut reports whether err is a server not answering in time.
func timedOut(err error) bool {
	var netErr net.Error
	var answer *relay.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) ||
		(errors.As(err, &answer) && answer.Code == relay.CodeTimeout)
}

// unclear are the JSON-RPC codes that say nothing about whether a call
// ran: the ones the client itself makes up for a connection that closed or
// a request its transport could not deliver, and a server's "internal
// error" and "unknown error". Every other code is the server turning the
// request away.
var unclear = map[int64]bool{-32001: true, -32003: true, -32004: true, -32005: true, -32603: true}

// refused reports whether err is the server's answer that it will not run
// the request, as it gives for arguments it does not accept.
func refused(err error) bool {
	var answer *jsonrpc.Error
	var relayed *relay.Error
	return (errors.As(err, &answer) && !unclear[answer.Code]) ||
		(errors.As(err, &relayed) && (relayed.Code == relay.CodeRefused || relayed.Code == relay.CodeUnknownTool))
}

// overloaded reports whether err is a relay saying it had too much to do
// to start the call, which therefore did not run.
func overloaded(err error) bool {
	var answer *relay.Error
	return errors.As(err, &answer) && answer.Code == relay.CodeOverloaded
}

// offline reports whether err is a relay connection's relay not being
// there: not connected, or connected and without the server just now.
func offline(err error) bool {
	var answer *relay.Error
	return errors.Is(err, ErrRelayOffline) ||
		(errors.As(err, &answer) && (answer.Code == relay.CodeUnavailable || answer.Code == relay.CodeUnknownServer))
}

// The session cache.
//
// There is at most one session to a connection's server. The first caller
// to need one starts opening it; everyone who needs it meanwhile waits for
// that one attempt and shares its result. A failed attempt is not kept, so
// the next caller tries again.

// upstream is the session to one connection's server, open or being
// opened. ready is closed once opening has finished, with conn or err set.
type upstream struct {
	ready    chan struct{}
	conn     serverSession
	err      error
	lastUsed atomic.Int64
}

// close waits for the session to finish opening, and closes it.
func (u *upstream) close() {
	<-u.ready
	if u.conn != nil {
		_ = u.conn.Close()
	}
}

// closeAll closes sessions side by side: each close waits for its server.
func closeAll(sessions map[int64]*upstream) {
	var wg sync.WaitGroup
	for _, up := range sessions {
		wg.Go(up.close)
	}
	wg.Wait()
}

// connect returns the session to a connection's server, opening it when
// there is none. Callers have already checked that the namespace owns the
// connection.
func (s *Service) connect(ctx context.Context, connectionID int64) (serverSession, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errClosed
	}
	up, ok := s.upstreams[connectionID]
	if !ok {
		up = &upstream{ready: make(chan struct{})}
		s.upstreams[connectionID] = up
	}
	up.lastUsed.Store(s.clock.Now().UnixNano())
	s.mu.Unlock()

	if !ok {
		s.open(connectionID, up)
	}
	select {
	case <-up.ready:
		return up.conn, up.err
	case <-ctx.Done():
		// What was being waited for is the server.
		return nil, fromUpstream(ctx.Err())
	}
}

// open opens the session up stands for. It runs apart from the caller that
// asked first: others are waiting on the same attempt, and a session lives
// longer than the request that needed it, so it takes neither that
// request's values nor its cancellation.
func (s *Service) open(connectionID int64, up *upstream) {
	started := s.spawn(func() {
		ctx, cancel := context.WithTimeout(s.ctx, s.listTimeout)
		defer cancel()
		up.conn, up.err = s.dial(ctx, connectionID)
		if up.err != nil {
			s.forget(connectionID, up)
		}
		close(up.ready)
	})
	if !started {
		up.err = errClosed
		s.forget(connectionID, up)
		close(up.ready)
	}
}

// forget removes up from the table if it is still the session for the
// connection, without closing it.
func (s *Service) forget(connectionID int64, up *upstream) {
	s.mu.Lock()
	if s.upstreams[connectionID] == up {
		delete(s.upstreams, connectionID)
	}
	s.mu.Unlock()
}

// drop closes the session to a connection's server, if there is one. The
// next use opens a new one.
func (s *Service) drop(connectionID int64) {
	s.mu.Lock()
	up := s.upstreams[connectionID]
	delete(s.upstreams, connectionID)
	s.mu.Unlock()
	if up != nil {
		// After Close the table is empty, so there is nothing to start.
		s.spawn(up.close)
	}
}

// dropFailed closes conn, a session to a connection's server that failed its
// caller, if it is still the session in use. By then another caller may have
// replaced it with a new one, which is left alone.
func (s *Service) dropFailed(connectionID int64, conn serverSession) {
	s.mu.Lock()
	up := s.upstreams[connectionID]
	if up == nil || !up.holds(conn) {
		s.mu.Unlock()
		return
	}
	delete(s.upstreams, connectionID)
	s.mu.Unlock()
	s.spawn(up.close)
}

// holds reports whether up has finished opening as conn.
func (u *upstream) holds(conn serverSession) bool {
	select {
	case <-u.ready:
		return u.conn == conn
	default:
		return false
	}
}

// Drop closes the sessions to the servers of connections that are gone.
func (s *Service) Drop(connectionIDs ...int64) {
	for _, id := range connectionIDs {
		s.drop(id)
	}
}

// closeIdle closes every session not used for idleClose.
func (s *Service) closeIdle() {
	cutoff := s.clock.Now().Add(-idleClose).UnixNano()
	idle := map[int64]*upstream{}
	s.mu.Lock()
	for id, up := range s.upstreams {
		if up.lastUsed.Load() < cutoff {
			delete(s.upstreams, id)
			idle[id] = up
		}
	}
	s.mu.Unlock()
	closeAll(idle)
}

// dialTarget is what opening a session needs.
type dialTarget struct {
	id, nsID int64
	// owner is the person a personal namespace belongs to, or zero.
	owner      int64
	kind       string
	address    string
	credential Credential
	// relay and server are a relay connection's: the relay's id, and the
	// name of its server.
	relay  int64
	server string
	// connector and account are a hosted connection's.
	connector, account string
}

// target reads what a session to a connection needs, and opens its
// credential. It trusts connectionID: callers have checked the namespace.
func (s *Service) target(ctx context.Context, connectionID int64) (dialTarget, error) {
	t := dialTarget{id: connectionID}
	var sealed []byte
	var keyID string
	err := s.pool.QueryRow(ctx, `SELECT c.namespace_id, COALESCE(ns.user_id, 0), c.kind, c.address, COALESCE(c.relay_id, 0), c.relay_server, c.auth_kind, c.auth_header, c.credential, c.key_id, c.connector, c.account_key
		FROM toolrack.connections c JOIN toolrack.namespaces ns ON ns.id = c.namespace_id WHERE c.id = $1`, connectionID).
		Scan(&t.nsID, &t.owner, &t.kind, &t.address, &t.relay, &t.server, &t.credential.Kind, &t.credential.Header, &sealed, &keyID, &t.connector, &t.account)
	if err != nil {
		return t, fmt.Errorf("gateway: read connection %d: %w", connectionID, err)
	}
	if sealed != nil {
		if t.credential.Value, err = s.box.Open(sealed, keyID, binding(t.nsID, t.id)); err != nil {
			return t, fmt.Errorf("%w: %w", errCredential, err)
		}
	}
	return t, nil
}

// dialConnection opens a session to a connection's server.
func (s *Service) dialConnection(ctx context.Context, connectionID int64) (serverSession, error) {
	t, err := s.target(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	if t.kind == KindRelay {
		// Nothing is opened: the relay's connection is already there, or it
		// is not, which each use finds out.
		return &relayed{s: s, relayID: t.relay, server: t.server}, nil
	}
	if t.kind == KindHosted {
		return s.dialHosted(ctx, t)
	}
	conn, err := s.dialRemote(ctx, t)
	return conn, fromUpstream(err)
}

// remote is a session to an MCP server over streamable HTTP.
type remote struct {
	session *mcp.ClientSession
}

func (s *Service) dialRemote(ctx context.Context, t dialTarget) (serverSession, error) {
	// The address is checked again at the moment of use, and the guard
	// checks what the name resolves to when the connection is made.
	endpoint, err := netguard.CheckURL(t.address)
	if err != nil {
		return nil, err
	}
	// A call's answer may begin only when the tool has finished, so the
	// wait for it is the call's own limit, kept by the caller's context.
	guard := s.guard
	guard.HeaderTimeout = s.callTimeout + headerGrace
	client := guard.Client()
	client.Transport = &upstreamTransport{base: client.Transport, endpoint: endpoint, credential: t.credential}

	return s.dialMCP(ctx, t.id, endpoint, client)
}

// dialMCP opens an MCP session over streamable HTTP for a connection.
func (s *Service) dialMCP(ctx context.Context, id int64, endpoint *url.URL, client *http.Client) (serverSession, error) {
	mc := mcp.NewClient(&mcp.Implementation{Name: "toolrackd", Version: s.version}, &mcp.ClientOptions{
		// The server says its tools changed: list them again. What it sent
		// with the notice is not read.
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) {
			s.noticed(id)
		},
	})
	session, err := mc.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: endpoint.String(), HTTPClient: client, MaxRetries: connectRetries,
	}, nil)
	if err != nil {
		return nil, err
	}
	return &remote{session: session}, nil
}

func (r *remote) ListTools(ctx context.Context) ([]*mcp.Tool, error) {
	var tools []*mcp.Tool
	cursor := ""
	// A server that pages forever is cut off with the tools so far.
	for range maxListPages {
		res, err := r.session.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, err
		}
		tools = append(tools, res.Tools...)
		if len(tools) >= maxToolsListed {
			return tools[:maxToolsListed], nil
		}
		if cursor = res.NextCursor; cursor == "" {
			break
		}
	}
	return tools, nil
}

func (r *remote) CallTool(ctx context.Context, name string, args json.RawMessage) (*mcp.CallToolResult, error) {
	return r.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
}

func (r *remote) Close() error { return r.session.Close() }

// upstreamTransport adds the connection's credential to requests for its
// server, and to no other, and bounds what the server may answer.
type upstreamTransport struct {
	base       http.RoundTripper
	endpoint   *url.URL
	credential Credential
}

func (t *upstreamTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != t.endpoint.Scheme || req.URL.Host != t.endpoint.Host {
		return nil, fmt.Errorf("gateway: request to %s is not for this connection's server", req.URL.Host)
	}
	req = req.Clone(req.Context())
	switch t.credential.Kind {
	case AuthBearer:
		req.Header.Set("Authorization", "Bearer "+t.credential.Value)
	case AuthHeader:
		req.Header.Set(t.credential.Header, t.credential.Value)
	}
	res, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	// The stream a server keeps open to announce changes is long-lived and
	// small; every other answer is bounded.
	if req.Method != http.MethodGet {
		res.Body = &limitedBody{ReadCloser: res.Body, left: MaxResponse}
	}
	return res, nil
}

// limitedBody fails a read past its limit rather than ending quietly.
type limitedBody struct {
	io.ReadCloser
	left int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.left <= 0 {
		// An answer of exactly the limit ends here; a longer one has more.
		var one [1]byte
		if n, err := b.ReadCloser.Read(one[:]); n == 0 {
			return 0, err
		}
		return 0, errTooLarge
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.ReadCloser.Read(p)
	b.left -= int64(n)
	return n, err
}
