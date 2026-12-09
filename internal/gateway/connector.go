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
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/jlrickert/toolrack/internal/netguard"
)

// Connector reaches one connection's server. The remote kind is the only
// one today; a relay and ready-made integrations will be others.
type Connector interface {
	// ListTools returns the tools the server offers, at most maxToolsListed.
	ListTools(ctx context.Context) ([]*mcp.Tool, error)
	// CallTool runs one tool with the JSON object args.
	CallTool(ctx context.Context, name string, args json.RawMessage) (*mcp.CallToolResult, error)
	Close() error
}

// MaxResponse bounds one answer from an upstream server.
const MaxResponse = 32 << 20

// idleClose is how long an unused session to an upstream stays open.
const idleClose = 10 * time.Minute

// headerGrace is how much longer than a call the HTTP client waits for an
// answer to begin, so that the call's own limit is the one that ends it.
const headerGrace = 5 * time.Second

// upstream is the open session to one connection's server. ready is closed
// once opening has finished, with conn or err set.
type upstream struct {
	ready    chan struct{}
	conn     Connector
	err      error
	lastUsed atomic.Int64
}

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

// upstreamError marks a failure as the server's: it could not be reached,
// refused the session, or did not answer. Anything else that goes wrong on
// the way to a server (the database, a credential that will not open) is
// toolrackd's own and is reported as such.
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

// errCredential means a connection's stored credential did not open: the
// key that sealed it is gone, or the row was changed by hand. The
// connection cannot be used until its owner enters the credential again.
var errCredential = errors.New("gateway: the stored credential cannot be read")

// unusable reports whether err means the connection cannot be used as it
// is, which its owner can mend, rather than that toolrackd itself failed.
func unusable(err error) bool {
	var up *upstreamError
	return errors.As(err, &up) || errors.Is(err, errCredential)
}

// timedOut reports whether err is a server not answering in time.
func timedOut(err error) bool {
	var netErr net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout())
}

// dialTarget is what opening a session needs.
type dialTarget struct {
	id, userID           int64
	address              string
	authKind, authHeader string
	sealed               []byte
	keyID                string
}

func (s *Service) target(ctx context.Context, connectionID int64) (dialTarget, error) {
	t := dialTarget{id: connectionID}
	err := s.pool.QueryRow(ctx, `SELECT user_id, address, auth_kind, auth_header, credential, key_id
		FROM toolrack.connections WHERE id = $1`, connectionID).
		Scan(&t.userID, &t.address, &t.authKind, &t.authHeader, &t.sealed, &t.keyID)
	return t, err
}

// connect returns the session to a connection's server, opening it when
// there is none. Callers have already checked that the user may use the
// connection.
func (s *Service) connect(ctx context.Context, connectionID int64) (Connector, error) {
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
		up.conn, up.err = s.dial(ctx, connectionID)
		close(up.ready)
		if up.err != nil {
			s.forget(connectionID, up)
		}
	}
	select {
	case <-up.ready:
	case <-ctx.Done():
		// What was being waited for is the server.
		return nil, fromUpstream(ctx.Err())
	}
	return up.conn, up.err
}

// errClosed is the answer to anything asked of a closed service.
var errClosed = errors.New("gateway: closed")

func (s *Service) dial(ctx context.Context, connectionID int64) (Connector, error) {
	t, err := s.target(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	credential := ""
	if t.sealed != nil {
		if credential, err = s.box.Open(t.sealed, t.keyID, binding(t.id, t.userID)); err != nil {
			return nil, fmt.Errorf("%w: %w", errCredential, err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, s.listTimeout)
	defer cancel()
	conn, err := s.dialRemote(ctx, t, credential)
	return conn, fromUpstream(err)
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

// drop closes the session to a connection's server, if one is open. The
// next use opens a new one.
func (s *Service) drop(connectionID int64) {
	s.mu.Lock()
	up := s.upstreams[connectionID]
	delete(s.upstreams, connectionID)
	s.mu.Unlock()
	if up != nil {
		// After Close there is nothing in the table to drop.
		s.spawn(up.close)
	}
}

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

// remote is a Connector to an MCP server over streamable HTTP.
type remote struct {
	session *mcp.ClientSession
}

func (s *Service) dialRemote(ctx context.Context, t dialTarget, credential string) (Connector, error) {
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
	client.Transport = &upstreamTransport{
		base: client.Transport, endpoint: endpoint,
		authKind: t.authKind, authHeader: t.authHeader, credential: credential,
	}
	id := t.id
	mc := mcp.NewClient(&mcp.Implementation{Name: "toolrackd", Version: s.version}, &mcp.ClientOptions{
		// The server says its tools changed: list them again. What it sent
		// with the notice is not read.
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) {
			s.noticed(id)
		},
	})
	session, err := mc.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: endpoint.String(), HTTPClient: client, MaxRetries: 2,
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
	for page := 0; page < 50; page++ {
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
	base                 http.RoundTripper
	endpoint             *url.URL
	authKind, authHeader string
	credential           string
}

func (t *upstreamTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != t.endpoint.Scheme || req.URL.Host != t.endpoint.Host {
		return nil, fmt.Errorf("gateway: request to %s is not for this connection's server", req.URL.Host)
	}
	req = req.Clone(req.Context())
	switch t.authKind {
	case AuthBearer:
		req.Header.Set("Authorization", "Bearer "+t.credential)
	case AuthHeader:
		req.Header.Set(t.authHeader, t.credential)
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
		return 0, errors.New("gateway: the server's answer is too large")
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.ReadCloser.Read(p)
	b.left -= int64(n)
	return n, err
}
