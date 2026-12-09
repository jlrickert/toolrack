package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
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

// maxResponse bounds one answer from an upstream server.
const maxResponse = 32 << 20

// idleClose is how long an unused session to an upstream stays open.
const idleClose = 10 * time.Minute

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
		return nil, errors.New("gateway: closed")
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
		return nil, ctx.Err()
	}
	return up.conn, up.err
}

func (s *Service) dial(ctx context.Context, connectionID int64) (Connector, error) {
	t, err := s.target(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	credential := ""
	if t.sealed != nil {
		if credential, err = s.box.Open(t.sealed, t.keyID, binding(t.id, t.userID)); err != nil {
			return nil, fmt.Errorf("gateway: connection %d: credential: %w", t.id, err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, s.listTimeout)
	defer cancel()
	return s.dialRemote(ctx, t, credential)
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
		go up.close()
	}
}

func (s *Service) closeIdle() {
	cutoff := s.clock.Now().Add(-idleClose).UnixNano()
	var idle []*upstream
	s.mu.Lock()
	for id, up := range s.upstreams {
		if up.lastUsed.Load() < cutoff {
			delete(s.upstreams, id)
			idle = append(idle, up)
		}
	}
	s.mu.Unlock()
	for _, up := range idle {
		up.close()
	}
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
	client := s.guard.Client()
	client.Transport = &upstreamTransport{
		base: client.Transport, endpoint: endpoint,
		authKind: t.authKind, authHeader: t.authHeader, credential: credential,
	}
	id := t.id
	mc := mcp.NewClient(&mcp.Implementation{Name: "toolrackd", Version: s.version}, &mcp.ClientOptions{
		// The server says its tools changed: list them again. What it sent
		// with the notice is not read.
		// The listing outlives the notice, so it does not take its context.
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) {
			go s.refreshQuietly(id) //nolint:gosec // see above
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
		res.Body = &limitedBody{ReadCloser: res.Body, left: maxResponse}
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
