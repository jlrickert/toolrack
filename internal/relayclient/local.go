package relayclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os/exec"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/jlrickert/toolrack/internal/relay"
)

const (
	// maxTools is how many of a server's tools are offered.
	maxTools = 500
	// maxLogLine bounds one line of a server's error output in the log.
	maxLogLine = 4 << 10
	// connectWithin bounds starting a server and listing its tools.
	connectWithin = 30 * time.Second
)

// local is one local MCP server, kept running.
type local struct {
	name    string
	cfg     Server
	environ []string
	home    string
	version string
	times   Times
	log     *slog.Logger
	// sem holds a place for each call that may run at once.
	sem chan struct{}
	// notify is told when the server comes up or goes (offer true), and
	// when its tools change while it is up.
	notify func(name string, offer bool)

	mu      sync.Mutex
	session *mcp.ClientSession
	// tools is the listing as it is offered, and offered the names in it.
	tools   []json.RawMessage
	offered map[string]bool
}

func newLocal(name string, cfg Server, o Options, notify func(string, bool)) *local {
	return &local{
		name: name, cfg: cfg, environ: o.Environ, home: o.Home, version: o.Version, times: o.Times.orDefault(),
		log: o.Logger.With("server", name), sem: make(chan struct{}, cfg.concurrent()), notify: notify,
	}
}

// up reports whether the server is running and its tools are known. A
// server is started before its tools are listed; offered in between, it
// would be listed with no tools.
func (l *local) up() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.session != nil && l.offered != nil
}

// run keeps the server running until ctx ends: it starts it, waits for it
// to stop, and starts it again after a wait that grows while it keeps
// stopping.
func (l *local) run(ctx context.Context) {
	wait := l.times.RestartMin
	for ctx.Err() == nil {
		started := time.Now()
		err := l.serve(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) >= l.times.RestartMax {
			wait = l.times.RestartMin
		}
		l.log.Warn("a server stopped; starting it again", "in", wait.String(), "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, l.times.RestartMax)
	}
}

// serve starts the server once and returns when it has stopped.
func (l *local) serve(ctx context.Context) error {
	client := mcp.NewClient(&mcp.Implementation{Name: "toolrack-relay", Version: l.version}, &mcp.ClientOptions{
		ToolListChangedHandler: func(ctx context.Context, _ *mcp.ToolListChangedRequest) {
			if err := l.list(ctx); err != nil {
				l.log.Warn("listing tools after a change failed", "error", err)
				return
			}
			l.notify(l.name, false)
		},
	})
	transport, stop := l.transport()
	defer stop()

	connectCtx, cancel := context.WithTimeout(ctx, connectWithin)
	session, err := client.Connect(connectCtx, transport, nil)
	cancel()
	if err != nil {
		return err
	}
	defer func() { _ = session.Close() }()

	l.mu.Lock()
	l.session = session
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.session, l.tools, l.offered = nil, nil, nil
		l.mu.Unlock()
		l.notify(l.name, true)
	}()

	listCtx, cancel := context.WithTimeout(ctx, connectWithin)
	err = l.list(listCtx)
	cancel()
	if err != nil {
		return err
	}
	l.log.Info("a server is running", "tools", len(l.listing()))
	l.notify(l.name, true)

	done := make(chan error, 1)
	go func() { done <- session.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// transport returns how the server is reached, and what to call when it is
// no longer wanted.
func (l *local) transport() (mcp.Transport, func()) {
	if l.cfg.URL != "" {
		headers := http.Header{}
		have := map[string]string{}
		for _, kv := range l.environ {
			for header, name := range l.cfg.HeadersFromEnv {
				if len(kv) > len(name) && kv[:len(name)+1] == name+"=" {
					have[header] = kv[len(name)+1:]
				}
			}
		}
		for header, value := range have {
			headers.Set(header, value)
		}
		return &mcp.StreamableClientTransport{
			Endpoint:   l.cfg.URL,
			HTTPClient: &http.Client{Transport: withHeaders{headers}},
			MaxRetries: 2,
		}, func() {}
	}

	// Not CommandContext: the transport stops the command in its own
	// order, and the group is cleared afterwards.
	cmd := exec.Command(l.cfg.Command, l.cfg.Args...) //nolint:gosec,noctx // the person's own file says what to run
	cmd.Env = l.cfg.environment(l.environ)
	cmd.Dir = l.cfg.directory(l.home)
	ownGroup(cmd)
	if stderr, err := cmd.StderrPipe(); err == nil {
		go l.logLines(stderr)
	}
	return &mcp.CommandTransport{Command: cmd, TerminateDuration: 2 * time.Second}, func() { killGroup(cmd) }
}

// logLines copies a server's error output to the relay's own log. It goes
// nowhere else: it may hold anything.
func (l *local) logLines(r io.Reader) {
	lines := bufio.NewReaderSize(r, maxLogLine)
	for {
		line, isPrefix, err := lines.ReadLine()
		if len(line) > 0 {
			l.log.Debug("server output", "line", string(line))
		}
		// The rest of a line that was too long is dropped.
		for isPrefix && err == nil {
			_, isPrefix, err = lines.ReadLine()
		}
		if err != nil {
			return
		}
	}
}

// withHeaders adds headers to every request.
type withHeaders struct{ headers http.Header }

func (w withHeaders) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	for name, values := range w.headers {
		req.Header[name] = values
	}
	return http.DefaultTransport.RoundTrip(req)
}

// list asks the server for its tools and keeps those the filter offers.
func (l *local) list(ctx context.Context) error {
	l.mu.Lock()
	session := l.session
	l.mu.Unlock()
	if session == nil {
		return relay.Fail(relay.CodeUnavailable, "")
	}
	var tools []json.RawMessage
	offered := map[string]bool{}
	size := 0
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			return err
		}
		if tool == nil || !l.cfg.Tools.Offers(tool.Name) || offered[tool.Name] {
			continue
		}
		raw, err := json.Marshal(tool)
		// A listing has to fit one message, with room for the rest of it.
		if err != nil || size+len(raw) > relay.MaxFrame/2 {
			l.log.Warn("a tool was left out: its definition is too large", "tool", tool.Name)
			continue
		}
		size += len(raw)
		tools = append(tools, raw)
		offered[tool.Name] = true
		if len(tools) == maxTools {
			l.log.Warn("the server has more tools than a relay offers; the rest were left out", "offered", maxTools)
			break
		}
	}
	l.mu.Lock()
	l.tools, l.offered = tools, offered
	l.mu.Unlock()
	return nil
}

// listing returns the tools as they are offered now.
func (l *local) listing() []json.RawMessage {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.tools
}

// call runs one tool. An error it returns is a *relay.Error.
func (l *local) call(ctx context.Context, tool string, args json.RawMessage) (json.RawMessage, error) {
	l.mu.Lock()
	session, known := l.session, l.offered[tool]
	l.mu.Unlock()
	switch {
	case session == nil:
		return nil, relay.Fail(relay.CodeUnavailable, "")
	case !known:
		// Not on the list that was offered: not run, whatever it is.
		return nil, relay.Fail(relay.CodeUnknownTool, "")
	}
	select {
	case l.sem <- struct{}{}:
		defer func() { <-l.sem }()
	default:
		return nil, relay.Fail(relay.CodeOverloaded, "")
	}

	ctx, cancel := context.WithTimeout(ctx, l.times.Call)
	defer cancel()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	var refused *jsonrpc.Error
	switch {
	case err == nil:
	case errors.Is(err, context.Canceled):
		return nil, relay.Fail(relay.CodeCancelled, "")
	case errors.Is(err, context.DeadlineExceeded):
		return nil, relay.Fail(relay.CodeTimeout, "")
	case errors.As(err, &refused):
		return nil, relay.Fail(relay.CodeRefused, refused.Message)
	default:
		return nil, relay.Fail(relay.CodeUnavailable, err.Error())
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return nil, relay.Fail(relay.CodeRefused, "the result could not be encoded")
	}
	if len(raw) > relay.MaxResult {
		// Said as a result, so the agent learns why rather than that the
		// tool is broken.
		return json.Marshal(&mcp.CallToolResult{IsError: true, Content: []mcp.Content{
			&mcp.TextContent{Text: "The tool's result was too large to pass on."},
		}})
	}
	return raw, nil
}
