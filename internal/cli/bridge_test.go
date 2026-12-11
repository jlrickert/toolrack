package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
)

func TestReadLine(t *testing.T) {
	long := strings.Repeat("x", 100)
	// The reader's buffer is smaller than a line, as an agent's message may be.
	r := bufio.NewReaderSize(strings.NewReader("  one \r\n\n"+long+"\ntwo\n"+strings.Repeat("y", 8)+"\nlast"), 16)

	type read struct {
		line    string
		tooLong bool
	}
	var got []read
	for {
		line, tooLong, err := readLine(r, 8)
		if err != nil {
			require.ErrorIs(t, err, io.EOF)
			break
		}
		got = append(got, read{string(line), tooLong})
	}
	require.Equal(t, []read{
		{"one", false},
		{"", false},
		{"", true}, // read to its end, and the next line is whole
		{"two", false},
		{"yyyyyyyy", false}, // exactly the limit
		{"last", false},     // no line end before the input's
	}, got)
}

// stub is a toolrack server that answers MCP as the test says.
type stub struct {
	*httptest.Server
	mu       sync.Mutex
	versions []string // the protocol version header of each request
	answer   func(w http.ResponseWriter, method string, id json.RawMessage)
}

func newStub(t *testing.T) *stub {
	t.Helper()
	s := &stub{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&message)
		s.mu.Lock()
		s.versions = append(s.versions, r.Header.Get(api.ProtocolVersionHeader))
		s.mu.Unlock()
		s.answer(w, message.Method, message.ID)
	}))
	t.Cleanup(s.Close)
	return s
}

func rpcResult(w http.ResponseWriter, id json.RawMessage, result string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(id) + `,"result":` + result + `}`))
}

// answers runs the bridge over input and returns what the agent was sent,
// by request id. An answer whose id is null is under "null".
func answers(t *testing.T, s *stub, input string) map[string]map[string]any {
	t.Helper()
	var out bytes.Buffer
	c := &api.Client{Server: s.URL, Credential: "trk_test"}
	serve := func(context.Context) (served, error) { return served{c: c}, nil }
	require.NoError(t, bridge(t.Context(), serve, strings.NewReader(input), &out, 0))
	got := map[string]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var message map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &message), line)
		id, _ := json.Marshal(message["id"])
		got[string(id)] = message
	}
	return got
}

func errorText(t *testing.T, message map[string]any) string {
	t.Helper()
	e, ok := message["error"].(map[string]any)
	require.True(t, ok, "an error answer: %v", message)
	text, _ := e["message"].(string)
	return text
}

func TestBridgeCarriesMessagesBothWays(t *testing.T) {
	s := newStub(t)
	s.answer = func(w http.ResponseWriter, method string, id json.RawMessage) {
		switch method {
		case "initialize":
			rpcResult(w, id, `{"protocolVersion":"2025-06-18"}`)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		default:
			rpcResult(w, id, `{"method":"`+method+`"}`)
		}
	}
	got := answers(t, s, `{"jsonrpc":"2.0","id":1,"method":"initialize"}
{"jsonrpc":"2.0","method":"notifications/initialized"}

{"jsonrpc":"2.0","id":2,"method":"tools/list"}
{"jsonrpc":"2.0","id":"three","method":"ping"}`)

	require.Len(t, got, 3, "a notice gets no answer, and a blank line is nothing")
	require.Equal(t, map[string]any{"method": "tools/list"}, got["2"]["result"])
	require.Equal(t, map[string]any{"method": "ping"}, got[`"three"`]["result"])
	// The version the first exchange settled is sent with all that follow.
	require.Len(t, s.versions, 4)
	require.Empty(t, s.versions[0])
	require.Equal(t, []string{"2025-06-18", "2025-06-18", "2025-06-18"}, s.versions[1:])
}

func TestBridgeAnswersWhenTheServerDoesNot(t *testing.T) {
	s := newStub(t)
	s.answer = func(w http.ResponseWriter, method string, _ json.RawMessage) {
		switch method {
		case "tools/list":
			w.WriteHeader(http.StatusUnauthorized)
		case "tools/call":
			http.Error(w, "upstream text an agent must not be shown", http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}
	long := `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":"` + strings.Repeat("x", api.MaxMCPRequest) + `"}`
	got := answers(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}
{"jsonrpc":"2.0","id":2,"method":"tools/call"}
{"jsonrpc":"2.0","method":"notifications/cancelled"}
`+long+`
{"jsonrpc":"2.0","id":3,"method":"ping"}`)

	require.Len(t, got, 4)
	require.Contains(t, errorText(t, got["1"]), "Run `toolrack login`")
	require.Contains(t, errorText(t, got["2"]), "answered 502")
	require.NotContains(t, errorText(t, got["2"]), "upstream text")
	require.Contains(t, errorText(t, got["3"]), "answered 500", "the bridge goes on after a message that was too long")
	// The long message was never sent, and its id was never read.
	require.Contains(t, errorText(t, got["null"]), "more than 2 MiB")
	require.Len(t, s.versions, 4)
}

// Rule: when what the agent is served changes while it runs, the bridge
// tells it that its tools changed, and sends what follows with the new
// credential and rack. It says in the answer to initialize that it will,
// and says nothing before that answer.
func TestBridgeTellsTheAgentWhenItsRackChanges(t *testing.T) {
	s := newStub(t)
	s.answer = func(w http.ResponseWriter, method string, id json.RawMessage) {
		if method == "initialize" {
			rpcResult(w, id, `{"protocolVersion":"2025-06-18","capabilities":{"tools":{},"logging":{}}}`)
			return
		}
		rpcResult(w, id, `{}`)
	}
	var (
		mu   sync.Mutex
		rack = "one"
		fail error
	)
	set := func(to string, err error) {
		mu.Lock()
		defer mu.Unlock()
		rack, fail = to, err
	}
	serve := func(context.Context) (served, error) {
		mu.Lock()
		defer mu.Unlock()
		if fail != nil {
			return served{}, fail
		}
		return served{c: &api.Client{Server: s.URL, Credential: "trk_" + rack, ServeRack: rack}}, nil
	}
	toBridge, agent := io.Pipe()
	fromBridge, out := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- bridge(t.Context(), serve, toBridge, out, 0) }()
	lines := bufio.NewReader(fromBridge)
	say := func(line string) map[string]any {
		t.Helper()
		_, err := io.WriteString(agent, line+"\n")
		require.NoError(t, err)
		got, err := lines.ReadString('\n')
		require.NoError(t, err)
		var message map[string]any
		require.NoError(t, json.Unmarshal([]byte(got), &message), got)
		return message
	}

	// Before initialize is answered nothing is said, whatever changes.
	set("two", nil)
	first := say(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	result := first["result"].(map[string]any)
	require.Equal(t, "2025-06-18", result["protocolVersion"])
	capabilities := result["capabilities"].(map[string]any)
	require.Equal(t, map[string]any{"listChanged": true}, capabilities["tools"])
	require.Contains(t, capabilities, "logging", "what else the server said is kept")

	// Nothing changed: an answer and no notice.
	require.EqualValues(t, 2, say(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)["id"])

	// The rack changes: the notice comes first, then the answer.
	set("three", nil)
	require.Equal(t, "notifications/tools/list_changed", say(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)["method"])
	got, err := lines.ReadString('\n')
	require.NoError(t, err)
	require.Contains(t, got, `"id":3`)

	// Nothing can be served: the agent is told so, and that its tools
	// changed. When it can be again, it is told again.
	set("", errors.New("the project file has changed"))
	require.Equal(t, "notifications/tools/list_changed", say(`{"jsonrpc":"2.0","id":4,"method":"tools/list"}`)["method"])
	got, err = lines.ReadString('\n')
	require.NoError(t, err)
	require.Contains(t, got, "toolrack: the project file has changed")
	set("three", nil)
	require.Equal(t, "notifications/tools/list_changed", say(`{"jsonrpc":"2.0","id":5,"method":"tools/list"}`)["method"])
	_, err = lines.ReadString('\n')
	require.NoError(t, err)

	require.NoError(t, agent.Close())
	require.NoError(t, <-done)
}
