package relayclient_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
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

	mu     sync.Mutex
	conn   *websocket.Conn
	next   uint64
	offers chan relay.Offer
	// inbox holds the answers to requests, by id.
	inbox   map[uint64]chan relay.Envelope
	changed chan string
	header  http.Header
}

func newHub(t *testing.T) *hub {
	t.Helper()
	h := &hub{t: t, offers: make(chan relay.Offer, 64), inbox: map[uint64]chan relay.Envelope{}, changed: make(chan string, 64)}
	ts := httptest.NewServer(http.HandlerFunc(h.serve))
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
				h.offers <- o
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

// offered waits for an offer that is exactly servers.
func (h *hub) offered(servers ...string) {
	h.t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		select {
		case o := <-h.offers:
			if slices.Equal(o.Servers, servers) || (len(o.Servers) == 0 && len(servers) == 0) {
				return
			}
		case <-deadline:
			h.t.Fatalf("the relay never offered exactly %v", servers)
		}
	}
}

// start runs a relay against the hub, and returns what Run returned once it
// has.
func (h *hub) start(t *testing.T, cfg relayclient.Config, environ ...string) (stop func(), done chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	r := relayclient.New(relayclient.Options{
		Server: h.url, Credential: "trc_test", UserAgent: "toolrack/test", Version: "test", Name: "laptop", Config: cfg,
		Environ: append([]string{"PATH=" + os.Getenv("PATH"), asServer + "=1"}, environ...), Home: t.TempDir(),
		Logger: slog.New(slog.DiscardHandler),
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
	h.mu.Lock()
	first := h.conn
	h.mu.Unlock()
	require.NoError(t, first.CloseNow())
	h.offered("files")
	h.mu.Lock()
	require.NotSame(t, first, h.conn)
	h.mu.Unlock()

	// The server is going away: the same.
	h.send(relay.TypeError, relay.Error{Code: relay.CodeGoingAway}, 0)
	h.offered("files")

	// Its owner disconnected it: it stays away.
	h.send(relay.TypeError, relay.Error{Code: relay.CodeDisconnect}, 0)
	select {
	case err := <-done:
		require.ErrorIs(t, err, relayclient.ErrStopped)
	case <-time.After(10 * time.Second):
		t.Fatal("the relay kept running")
	}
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
