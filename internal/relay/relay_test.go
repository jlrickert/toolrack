package relay_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/relay"
)

func TestChoose(t *testing.T) {
	v, ok := relay.Choose([]int{0, 1, 99})
	require.True(t, ok)
	require.Equal(t, 1, v)
	_, ok = relay.Choose([]int{99})
	require.False(t, ok)
	_, ok = relay.Choose(nil)
	require.False(t, ok)
}

func TestValidName(t *testing.T) {
	for _, ok := range []string{"a", "laptop", "work-laptop-2", strings.Repeat("a", relay.MaxNameLen)} {
		require.True(t, relay.ValidName(ok), ok)
	}
	for _, bad := range []string{"", "Laptop", "my laptop", "-a", "a-", "a--b", "a_b", "a.b", "a/b", strings.Repeat("a", relay.MaxNameLen+1)} {
		require.False(t, relay.ValidName(bad), bad)
	}
}

func TestMessagesRoundTrip(t *testing.T) {
	frame, err := relay.Encode(relay.TypeCall, 7, relay.Call{Server: "files", Tool: "read", Arguments: json.RawMessage(`{"path":"a"}`)})
	require.NoError(t, err)
	env, err := relay.Open(frame)
	require.NoError(t, err)
	require.Equal(t, relay.TypeCall, env.Type)
	require.Equal(t, uint64(7), env.ID)
	call, err := relay.Decode[relay.Call](env)
	require.NoError(t, err)
	require.Equal(t, "read", call.Tool)
	require.JSONEq(t, `{"path":"a"}`, string(call.Arguments))

	// A message without a body.
	frame, err = relay.Encode(relay.TypePing, 0, nil)
	require.NoError(t, err)
	require.JSONEq(t, `{"v":1,"type":"ping"}`, string(frame))
}

func TestMessagesAreReadStrictly(t *testing.T) {
	for name, frame := range map[string]string{
		"not JSON":          `hello`,
		"two values":        `{"v":1,"type":"ping"} {"v":1,"type":"ping"}`,
		"another envelope":  `{"v":2,"type":"ping"}`,
		"no type":           `{"v":1}`,
		"an unknown member": `{"v":1,"type":"ping","run":"rm -rf"}`,
	} {
		_, err := relay.Open([]byte(frame))
		require.ErrorIs(t, err, relay.ErrInvalid, name)
	}
	_, err := relay.Open([]byte(`{"v":1,"type":"x","payload":"` + strings.Repeat("a", relay.MaxFrame) + `"}`))
	require.ErrorIs(t, err, relay.ErrInvalid)

	open := func(frame string) relay.Envelope {
		env, err := relay.Open([]byte(frame))
		require.NoError(t, err)
		return env
	}
	// A body is held to its own shape: nothing a relay was not asked for,
	// such as a command, gets through as an extra field.
	_, err = relay.Decode[relay.Call](open(`{"v":1,"type":"call","payload":{"server":"a","tool":"b","arguments":{},"command":"sh"}}`))
	require.ErrorIs(t, err, relay.ErrInvalid)
	_, err = relay.Decode[relay.Call](open(`{"v":1,"type":"call","payload":{"server":"A B","tool":"b","arguments":{}}}`))
	require.ErrorIs(t, err, relay.ErrInvalid)
	_, err = relay.Decode[relay.Call](open(`{"v":1,"type":"call","payload":{"server":"a","tool":"b","arguments":[1]}}`))
	require.ErrorIs(t, err, relay.ErrInvalid)
	_, err = relay.Decode[relay.Register](open(`{"v":1,"type":"register"}`))
	require.ErrorIs(t, err, relay.ErrInvalid)
	_, err = relay.Decode[relay.Offer](open(`{"v":1,"type":"offer","payload":{"servers":["a","a"]}}`))
	require.ErrorIs(t, err, relay.ErrInvalid)
	many := make([]string, relay.MaxServers+1)
	for i := range many {
		many[i] = "s" + strings.Repeat("a", i)
	}
	raw, err := json.Marshal(relay.Offer{Servers: many})
	require.NoError(t, err)
	_, err = relay.Decode[relay.Offer](relay.Envelope{V: 1, Type: relay.TypeOffer, Payload: raw})
	require.ErrorIs(t, err, relay.ErrInvalid)

	// A result that is too large is said to be, in a way the other end can
	// pass on as a failed call rather than a broken connection.
	raw, err = json.Marshal(relay.Called{Result: json.RawMessage(`"` + strings.Repeat("a", relay.MaxResult) + `"`)})
	require.NoError(t, err)
	_, err = relay.Decode[relay.Called](relay.Envelope{V: 1, Type: relay.TypeCalled, Payload: raw})
	var said *relay.Error
	require.ErrorAs(t, err, &said)
	require.Equal(t, relay.CodeTooLarge, said.Code)

	// An error's text is for a log, and is cut to fit one.
	require.Len(t, relay.Fail(relay.CodeRefused, strings.Repeat("a", 5000)).Message, relay.MaxMessageLen)
}

// Rule: what a project's relay declares is held to bounds before anything
// is stored of it: names a server can have, modes there are, and a rule
// only with custom.
func TestADeclarationIsChecked(t *testing.T) {
	good := relay.Declare{Servers: []relay.Declared{{Name: "db", Up: true, Mode: relay.ModeDraft, Tools: []relay.DeclaredTool{
		{Name: "query", Mode: relay.ModeDirect},
		{Name: "deploy", Mode: relay.ModeCustom, Rule: `args.env == "devel"`},
	}}}}
	require.NoError(t, good.Validate())
	require.NoError(t, relay.Declare{}.Validate())

	bad := map[string]relay.Declared{
		"a name":                {Name: "Not A Name", Mode: relay.ModeOff},
		"a server made custom":  {Name: "db", Mode: relay.ModeCustom},
		"no mode":               {Name: "db"},
		"a tool with no name":   {Name: "db", Mode: relay.ModeOff, Tools: []relay.DeclaredTool{{Mode: relay.ModeOff}}},
		"a tool named twice":    {Name: "db", Mode: relay.ModeOff, Tools: []relay.DeclaredTool{{Name: "a", Mode: relay.ModeOff}, {Name: "a", Mode: relay.ModeDirect}}},
		"a rule without custom": {Name: "db", Mode: relay.ModeOff, Tools: []relay.DeclaredTool{{Name: "a", Mode: relay.ModeDirect, Rule: "true"}}},
		"custom without a rule": {Name: "db", Mode: relay.ModeOff, Tools: []relay.DeclaredTool{{Name: "a", Mode: relay.ModeCustom}}},
		"a rule too long":       {Name: "db", Mode: relay.ModeOff, Tools: []relay.DeclaredTool{{Name: "a", Mode: relay.ModeCustom, Rule: strings.Repeat("x", relay.MaxRuleLen+1)}}},
		"a mode there is not":   {Name: "db", Mode: relay.ModeOff, Tools: []relay.DeclaredTool{{Name: "a", Mode: "inherit"}}},
	}
	for name, server := range bad {
		require.ErrorIs(t, relay.Declare{Servers: []relay.Declared{server}}.Validate(), relay.ErrInvalid, name)
	}
	twice := relay.Declare{Servers: []relay.Declared{{Name: "db", Mode: relay.ModeOff}, {Name: "db", Mode: relay.ModeOff}}}
	require.ErrorIs(t, twice.Validate(), relay.ErrInvalid)
	var many relay.Declare
	for i := range relay.MaxProjectServers + 1 {
		many.Servers = append(many.Servers, relay.Declared{Name: fmt.Sprintf("s%d", i), Mode: relay.ModeOff})
	}
	require.ErrorIs(t, many.Validate(), relay.ErrInvalid)
}
