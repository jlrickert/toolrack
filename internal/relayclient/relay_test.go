package relayclient_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/relay"
	"github.com/jlrickert/toolrack/internal/relayclient"
)

// asServer makes the test binary an MCP server on its standard input and
// output, which is what a relay starts. Tests start it by this variable.
const asServer = "RELAYCLIENT_TEST_SERVER"

func TestMain(m *testing.M) {
	if os.Getenv(asServer) == "" {
		os.Exit(m.Run())
	}
	object := json.RawMessage(`{"type":"object"}`)
	text := func(s string) *mcp.CallToolResult {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	server.AddTool(&mcp.Tool{Name: "echo", Description: "Returns what it is given.", InputSchema: object},
		func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return text(string(req.Params.Arguments)), nil
		})
	server.AddTool(&mcp.Tool{Name: "env", Description: "Returns its environment.", InputSchema: object},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			env := os.Environ()
			sort.Strings(env)
			dir, _ := os.Getwd()
			return text(strings.Join(env, "\n") + "\ncwd=" + dir), nil
		})
	server.AddTool(&mcp.Tool{Name: "hang", Description: "Does not answer.", InputSchema: object},
		func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			<-ctx.Done()
			// Where a test can see that the call was stopped.
			_ = os.WriteFile(os.Getenv("STOPPED_FILE"), []byte("stopped"), 0o600) //nolint:gosec // a path the test chose
			return nil, ctx.Err()
		})
	server.AddTool(&mcp.Tool{Name: "big", Description: "Returns too much.", InputSchema: object},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return text(strings.Repeat("a", relay.MaxResult+1)), nil
		})
	server.AddTool(&mcp.Tool{Name: "secret_delete", Description: "Not to be offered.", InputSchema: object},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) { return text("ran"), nil })
	server.AddTool(&mcp.Tool{Name: "crash", Description: "Stops the server.", InputSchema: object},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			os.Exit(3)
			return nil, nil
		})
	if gate := os.Getenv("LIST_GATE"); gate != "" {
		// Listing the tools waits until the test lets it go, and leaves a
		// file to say it was asked.
		server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
				if method == "tools/list" {
					_ = os.WriteFile(filepath.Join(gate, "asked"), nil, 0o600) //nolint:gosec // a path the test chose
					for {
						if _, err := os.Stat(filepath.Join(gate, "go")); err == nil { //nolint:gosec // a path the test chose
							break
						}
						select {
						case <-ctx.Done():
							return nil, ctx.Err()
						case <-time.After(10 * time.Millisecond):
						}
					}
				}
				return next(ctx, method, req)
			}
		})
	}
	_ = server.Run(context.Background(), &mcp.StdioTransport{})
	os.Exit(0)
}

// hub stands in for a toolrack server: it accepts one relay at a time and
// lets a test speak the contract to it.
type hub struct {
	t   *testing.T
	url string
	// refuse, when not zero, is the status every connection is answered
	// with.
	refuse int

	mu   sync.Mutex
	conn *websocket.Conn
	// raw is the socket under conn.
	raw net.Conn
	// accepted counts the connections taken, and registered those that
	// got as far as registering; a connection is known by its number.
	accepted, registered int
	next                 uint64
	offers               chan offer
	// inbox holds the answers to requests, by id.
	inbox   map[uint64]chan relay.Envelope
	changed chan string
	header  http.Header
}

func newHub(t *testing.T) *hub {
	t.Helper()
	h := &hub{t: t, offers: make(chan offer, 64), inbox: map[uint64]chan relay.Envelope{}, changed: make(chan string, 64)}
	ts := httptest.NewUnstartedServer(http.HandlerFunc(h.serve))
	ts.Config.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		return context.WithValue(ctx, socketKey{}, c)
	}
	ts.Start()
	t.Cleanup(ts.Close)
	h.url = ts.URL
	return h
}

func (h *hub) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != relay.Path {
		http.NotFound(w, r)
		return
	}
	h.mu.Lock()
	refuse := h.refuse
	h.header = r.Header.Clone()
	h.accepted++
	h.mu.Unlock()
	if refuse != 0 {
		http.Error(w, "no", refuse)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(relay.MaxFrame)
	defer func() { _ = conn.CloseNow() }()
	ctx := context.Background()

	_, data, err := conn.Read(ctx)
	if err != nil {
		return
	}
	env, err := relay.Open(data)
	if err != nil || env.Type != relay.TypeRegister {
		return
	}
	if _, err := relay.Decode[relay.Register](env); err != nil {
		return
	}
	frame, _ := relay.Encode(relay.TypeRegistered, 0, relay.Registered{Version: 1})
	if conn.Write(ctx, websocket.MessageText, frame) != nil {
		return
	}
	h.mu.Lock()
	h.conn = conn
	h.raw, _ = r.Context().Value(socketKey{}).(net.Conn)
	h.registered++
	n := h.registered
	h.mu.Unlock()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		env, err := relay.Open(data)
		if err != nil {
			return
		}
		switch env.Type {
		case relay.TypeOffer:
			if o, err := relay.Decode[relay.Offer](env); err == nil {
				h.offers <- offer{conn: n, servers: o.Servers}
			}
		case relay.TypeChanged:
			if c, err := relay.Decode[relay.Changed](env); err == nil {
				h.changed <- c.Server
			}
		default:
			h.mu.Lock()
			ch := h.inbox[env.ID]
			h.mu.Unlock()
			if ch != nil {
				ch <- env
			}
		}
	}
}

// send writes a message to the relay and returns its id.
func (h *hub) send(typ string, body interface{ Validate() error }, id uint64) uint64 {
	h.t.Helper()
	h.mu.Lock()
	conn := h.conn
	if id == 0 && (typ == relay.TypeList || typ == relay.TypeCall) {
		h.next++
		id = h.next
		h.inbox[id] = make(chan relay.Envelope, 1)
	}
	h.mu.Unlock()
	require.NotNil(h.t, conn, "no relay is connected")
	frame, err := relay.Encode(typ, id, body)
	require.NoError(h.t, err)
	require.NoError(h.t, conn.Write(context.Background(), websocket.MessageText, frame))
	return id
}

// answer waits for the relay's answer to a request.
func (h *hub) answer(id uint64) relay.Envelope {
	h.t.Helper()
	h.mu.Lock()
	ch := h.inbox[id]
	h.mu.Unlock()
	select {
	case env := <-ch:
		return env
	case <-time.After(10 * time.Second):
		h.t.Fatal("the relay did not answer")
		return relay.Envelope{}
	}
}

// call asks the relay to run a tool and returns the text of its result, or
// the code it refused with.
func (h *hub) call(server, tool, args string) (text string, isError bool, code string) {
	h.t.Helper()
	env := h.answer(h.send(relay.TypeCall, relay.Call{Server: server, Tool: tool, Arguments: json.RawMessage(args)}, 0))
	if env.Type == relay.TypeError {
		e, err := relay.Decode[relay.Error](env)
		require.NoError(h.t, err)
		return "", false, e.Code
	}
	require.Equal(h.t, relay.TypeCalled, env.Type)
	called, err := relay.Decode[relay.Called](env)
	require.NoError(h.t, err)
	var res mcp.CallToolResult
	require.NoError(h.t, json.Unmarshal(called.Result, &res))
	require.Len(h.t, res.Content, 1)
	return res.Content[0].(*mcp.TextContent).Text, res.IsError, ""
}

// offer is an offer as the hub saw it: on which connection, and what.
type offer struct {
	conn    int
	servers []string
}

// socketKey is where a request's context holds its socket.
type socketKey struct{}

// lose drops the connection registered last, as a network that fails does,
// and returns it with its number. Closing it is not enough: on macOS an
// accepted socket is marked close-on-exec only after it is accepted, so a
// server the relay starts at that moment keeps a copy, and the relay never
// hears the close. Shutting the socket down reaches the relay whoever holds
// a copy.
func (h *hub) lose() (*websocket.Conn, int) {
	h.t.Helper()
	h.mu.Lock()
	conn, raw, n := h.conn, h.raw, h.registered
	h.mu.Unlock()
	tcp, ok := raw.(*net.TCPConn)
	require.True(h.t, ok, "the hub has no socket for the connection")
	require.NoError(h.t, tcp.CloseWrite())
	// The relay has been told by now. It may hang up before the rest: on
	// Linux the socket is then no longer connected, and the hub's own
	// reader may close it first, once its read ends.
	_ = tcp.CloseRead()
	_ = conn.CloseNow()
	return conn, n
}

// current returns the connection registered last, and its number.
func (h *hub) current() (*websocket.Conn, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.conn, h.registered
}

// offered waits for an offer that is exactly servers.
func (h *hub) offered(servers ...string) {
	h.t.Helper()
	h.offeredAfter(0, servers...)
}

// offeredAfter waits for an offer that is exactly servers, made on a
// connection registered after connection n. An offer still on its way from
// an older connection says nothing of the newer one.
func (h *hub) offeredAfter(n int, servers ...string) {
	h.t.Helper()
	var seen []string
	deadline := time.After(20 * time.Second)
	for {
		select {
		case o := <-h.offers:
			seen = append(seen, fmt.Sprintf("%v on connection %d", o.servers, o.conn))
			if o.conn > n && (slices.Equal(o.servers, servers) || (len(o.servers) == 0 && len(servers) == 0)) {
				return
			}
		case <-deadline:
			h.mu.Lock()
			accepted, registered := h.accepted, h.registered
			h.mu.Unlock()
			h.t.Fatalf("the relay never offered exactly %v after connection %d; %d connections accepted, %d registered; offers seen: %v",
				servers, n, accepted, registered, seen)
		}
	}
}

// firstOfferAfter returns the first offer made on a connection registered
// after connection n.
func (h *hub) firstOfferAfter(n int) []string {
	h.t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		select {
		case o := <-h.offers:
			if o.conn > n {
				return o.servers
			}
		case <-deadline:
			h.t.Fatalf("the relay made no offer after connection %d", n)
		}
	}
}

// start runs a relay against the hub, and returns what Run returned once it
// has.
func (h *hub) start(t *testing.T, cfg relayclient.Config, environ ...string) (stop func(), done chan error) {
	t.Helper()
	// What the relay logs is shown when a test fails. Cleanups run last
	// first, so this one stops it only after the relay has stopped.
	logs := &testLog{t: t}
	t.Cleanup(logs.stop)
	ctx, cancel := context.WithCancel(t.Context())
	r := relayclient.New(relayclient.Options{
		Server: h.url, Credential: "trc_test", UserAgent: "toolrack/test", Version: "test", Name: "laptop", Config: cfg,
		Environ: append([]string{"PATH=" + os.Getenv("PATH"), asServer + "=1"}, environ...), Home: t.TempDir(),
		Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Times: relayclient.Times{
			RestartMin: 20 * time.Millisecond, RestartMax: 100 * time.Millisecond,
			RedialMin: 20 * time.Millisecond, RedialMax: 100 * time.Millisecond, Call: 5 * time.Second,
		},
	})
	done = make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		done <- r.Run(ctx)
		close(finished)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(10 * time.Second):
			t.Error("the relay did not stop")
		}
	})
	return cancel, done
}

// testLog writes a relay's log to its test, until the test is over.
type testLog struct {
	t       *testing.T
	mu      sync.Mutex
	stopped bool
}

func (l *testLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.stopped {
		l.t.Log(strings.TrimSuffix(string(p), "\n"))
	}
	return len(p), nil
}

func (l *testLog) stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stopped = true
}

// self is a server entry that starts this test binary as an MCP server.
func self(t *testing.T) relayclient.Server {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	return relayclient.Server{Command: exe, EnvFrom: []string{asServer}}
}

func TestRelayOffersAndAnswers(t *testing.T) {
	h := newHub(t)
	stopped := t.TempDir() + "/stopped"
	server := self(t)
	server.Env = map[string]string{"MODE": "plain", "STOPPED_FILE": stopped}
	server.EnvFrom = append(server.EnvFrom, "PASSED_ON")
	server.Cwd = t.TempDir()
	server.Tools = relayclient.Filter{Deny: []string{"secret_*"}}
	h.start(t, relayclient.Config{Servers: map[string]relayclient.Server{"files": server}},
		"PASSED_ON=yes", "TOOLRACK_TOKEN=kept-back")

	h.offered("files")
	require.Equal(t, "Bearer trc_test", h.header.Get("Authorization"))

	// The listing is the server's tools, less the ones the file keeps back.
	env := h.answer(h.send(relay.TypeList, relay.List{Server: "files"}, 0))
	require.Equal(t, relay.TypeListed, env.Type)
	listed, err := relay.Decode[relay.Listed](env)
	require.NoError(t, err)
	var names []string
	for _, raw := range listed.Tools {
		var tool mcp.Tool
		require.NoError(t, json.Unmarshal(raw, &tool))
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	require.Equal(t, []string{"big", "crash", "echo", "env", "hang"}, names)

	text, failed, code := h.call("files", "echo", `{"a":1}`)
	require.Empty(t, code)
	require.False(t, failed)
	require.JSONEq(t, `{"a":1}`, text)

	// A tool that was not offered is not run, even though the server has
	// it, and neither is anything on a server the file does not list.
	_, _, code = h.call("files", "secret_delete", `{}`)
	require.Equal(t, relay.CodeUnknownTool, code)
	_, _, code = h.call("other", "echo", `{}`)
	require.Equal(t, relay.CodeUnknownServer, code)
	env = h.answer(h.send(relay.TypeList, relay.List{Server: "other"}, 0))
	require.Equal(t, relay.TypeError, env.Type)

	// The program has what the file gives it, and not the relay's own
	// environment.
	text, _, code = h.call("files", "env", `{}`)
	require.Empty(t, code)
	require.Contains(t, text, "MODE=plain")
	require.Contains(t, text, "PASSED_ON=yes")
	require.NotContains(t, text, "kept-back")
	// The directory may be reached through a link, so its end is compared.
	require.Contains(t, text, server.Cwd)

	// A result that is too large is said, as a result.
	text, failed, code = h.call("files", "big", `{}`)
	require.Empty(t, code)
	require.True(t, failed)
	require.Contains(t, text, "too large")

	// A call nobody waits for is stopped at the server.
	id := h.send(relay.TypeCall, relay.Call{Server: "files", Tool: "hang", Arguments: json.RawMessage(`{}`)}, 0)
	time.Sleep(200 * time.Millisecond)
	h.send(relay.TypeCancel, nil, id)
	env = h.answer(id)
	require.Equal(t, relay.TypeError, env.Type)
	said, err := relay.Decode[relay.Error](env)
	require.NoError(t, err)
	require.Equal(t, relay.CodeCancelled, said.Code)
	require.Eventually(t, func() bool {
		_, err := os.Stat(stopped)
		return err == nil
	}, 5*time.Second, 20*time.Millisecond)

	// The server stops: it is no longer offered, then it is started again
	// and offered again.
	_, _, code = h.call("files", "crash", `{}`)
	require.Equal(t, relay.CodeUnavailable, code)
	h.offered()
	h.offered("files")
	text, _, code = h.call("files", "echo", `{"b":2}`)
	require.Empty(t, code)
	require.JSONEq(t, `{"b":2}`, text)
}

func TestRelayReconnectsAndStops(t *testing.T) {
	h := newHub(t)
	_, done := h.start(t, relayclient.Config{Servers: map[string]relayclient.Server{"files": self(t)}})
	h.offered("files")

	// The connection is lost: the relay comes back and offers again.
	first, n := h.lose()
	h.offeredAfter(n, "files")
	again, n := h.current()
	require.NotSame(t, first, again)

	// The server is going away: the same.
	h.send(relay.TypeError, relay.Error{Code: relay.CodeGoingAway}, 0)
	h.offeredAfter(n, "files")

	// Its owner disconnected it: it stays away.
	h.send(relay.TypeError, relay.Error{Code: relay.CodeDisconnect}, 0)
	select {
	case err := <-done:
		require.ErrorIs(t, err, relayclient.ErrStopped)
	case <-time.After(10 * time.Second):
		t.Fatal("the relay kept running")
	}
}

// A server is offered only once its tools are listed. Offered sooner, it
// would be listed with no tools, and a toolrack server lists a server
// again only when an offer adds it.
func TestRelayOffersAServerOnceItsToolsAreListed(t *testing.T) {
	h := newHub(t)
	gate := t.TempDir()
	server := self(t)
	server.Env = map[string]string{"LIST_GATE": gate}
	h.start(t, relayclient.Config{Servers: map[string]relayclient.Server{"files": server}})

	// The server is running and has been asked for its tools, and the
	// relay is connected.
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(gate, "asked"))
		_, n := h.current()
		return err == nil && n > 0
	}, 20*time.Second, 10*time.Millisecond)

	// A connection made now offers nothing, and the server is not listed.
	_, n := h.lose()
	require.Empty(t, h.firstOfferAfter(n))
	env := h.answer(h.send(relay.TypeList, relay.List{Server: "files"}, 0))
	require.Equal(t, relay.TypeError, env.Type)
	refused, err := relay.Decode[relay.Error](env)
	require.NoError(t, err)
	require.Equal(t, relay.CodeUnavailable, refused.Code)

	// Once its tools are known, it is offered with them.
	require.NoError(t, os.WriteFile(filepath.Join(gate, "go"), nil, 0o600))
	h.offeredAfter(n, "files")
	env = h.answer(h.send(relay.TypeList, relay.List{Server: "files"}, 0))
	require.Equal(t, relay.TypeListed, env.Type)
	listed, err := relay.Decode[relay.Listed](env)
	require.NoError(t, err)
	require.NotEmpty(t, listed.Tools)
}

func TestRelayGivesUpWhenItIsNotWanted(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusUnauthorized: "toolrack login",
		http.StatusForbidden:    "an access token made to manage",
		http.StatusNotFound:     "does not accept relays",
	} {
		h := newHub(t)
		h.refuse = status
		_, done := h.start(t, relayclient.Config{Servers: map[string]relayclient.Server{"files": self(t)}})
		select {
		case err := <-done:
			var refused *relayclient.Refused
			require.ErrorAs(t, err, &refused, status)
			require.Contains(t, err.Error(), want, status)
		case <-time.After(10 * time.Second):
			t.Fatalf("the relay kept trying after a %d", status)
		}
	}
}

func TestCheck(t *testing.T) {
	missing := relayclient.Server{Command: t.TempDir() + "/no-such-program"}
	r := relayclient.New(relayclient.Options{
		Config:  relayclient.Config{Servers: map[string]relayclient.Server{"files": self(t), "gone": missing}},
		Environ: []string{asServer + "=1"},
	})
	got := r.Check(t.Context())
	require.Len(t, got, 2)
	require.Equal(t, "files", got[0].Server)
	require.NoError(t, got[0].Err)
	require.Contains(t, got[0].Tools, "echo")
	require.Equal(t, "gone", got[1].Server)
	require.Error(t, got[1].Err)
}
