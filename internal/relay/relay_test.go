package relay_test

import (
	"encoding/json"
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
