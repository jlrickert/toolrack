package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/relay"
	"github.com/jlrickert/toolrack/internal/server"
)

// fakeRelay speaks the contract as a relay would, over a real connection.
type fakeRelay struct {
	t    *testing.T
	conn *websocket.Conn

	mu sync.Mutex
	// got is every message the server sent, in order.
	got []relay.Envelope
	// answer says how to answer a call: "" with the arguments, "hold" not
	// at all, anything else with that error code.
	answer string
}

// dialRelay opens a relay's connection with a token. It returns the status
// the server answered with, which says why when it refuses.
func dialRelay(t *testing.T, url, token string, header http.Header) (*websocket.Conn, int, error) {
	t.Helper()
	if header == nil {
		header = http.Header{}
	}
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}
	conn, res, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(url, "http")+api.RelayPath, &websocket.DialOptions{HTTPHeader: header})
	status := 0
	if res != nil {
		status = res.StatusCode
		if res.Body != nil {
			_ = res.Body.Close()
		}
	}
	return conn, status, err
}

// connectRelay registers a fake relay and starts answering for it.
func connectRelay(t *testing.T, url, token, name string, servers ...string) *fakeRelay {
	t.Helper()
	conn, _, err := dialRelay(t, url, token, nil)
	require.NoError(t, err)
	conn.SetReadLimit(relay.MaxFrame)
	f := &fakeRelay{t: t, conn: conn}
	t.Cleanup(func() { _ = conn.CloseNow() })
	f.send(relay.TypeRegister, 0, relay.Register{Name: name, Versions: relay.Versions})
	env := f.read()
	require.Equal(t, relay.TypeRegistered, env.Type, string(env.Payload))
	f.send(relay.TypeOffer, 0, relay.Offer{Servers: servers})
	go f.serve()
	return f
}

func (f *fakeRelay) send(typ string, id uint64, body interface{ Validate() error }) {
	frame, err := relay.Encode(typ, id, body)
	require.NoError(f.t, err)
	_ = f.conn.Write(context.Background(), websocket.MessageText, frame)
}

func (f *fakeRelay) read() relay.Envelope {
	_, data, err := f.conn.Read(f.t.Context())
	require.NoError(f.t, err)
	env, err := relay.Open(data)
	require.NoError(f.t, err)
	return env
}

func (f *fakeRelay) serve() {
	for {
		_, data, err := f.conn.Read(context.Background())
		if err != nil {
			return
		}
		env, err := relay.Open(data)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.got = append(f.got, env)
		answer := f.answer
		f.mu.Unlock()
		switch env.Type {
		case relay.TypePing:
			f.send(relay.TypePong, 0, nil)
		case relay.TypeList:
			f.send(relay.TypeListed, env.ID, relay.Listed{Tools: []json.RawMessage{
				json.RawMessage(`{"name":"echo","description":"Answers.","inputSchema":{"type":"object"},"someday":true}`),
				json.RawMessage(`"not a tool"`),
			}})
		case relay.TypeCall:
			call, _ := relay.Decode[relay.Call](env)
			switch answer {
			case "":
				text, _ := json.Marshal(call.Server + "/" + call.Tool + " " + string(call.Arguments))
				f.send(relay.TypeCalled, env.ID, relay.Called{Result: json.RawMessage(`{"content":[{"type":"text","text":` + string(text) + `}]}`)})
			case "hold":
			default:
				f.send(relay.TypeError, env.ID, relay.Error{Code: answer, Message: "the server's own words"})
			}
		}
	}
}

// saw reports whether the server sent a message of a type.
func (f *fakeRelay) saw(typ string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, env := range f.got {
		if env.Type == typ {
			return true
		}
	}
	return false
}

func (f *fakeRelay) answerWith(how string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = how
}

// closedWith waits for the server to end the connection and returns the
// code it gave.
func closedWith(t *testing.T, f *fakeRelay) string {
	t.Helper()
	var code string
	require.Eventually(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, env := range f.got {
			if env.Type == relay.TypeError && env.ID == 0 {
				e, _ := relay.Decode[relay.Error](env)
				code = e.Code
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
	return code
}

type relayFixture struct {
	env *authtest.Env
	svc *gateway.Service
	url string
}

// relayServer serves the relay endpoint as toolrackd does: behind the whole
// middleware stack, request timeout included.
func relayServer(t *testing.T, pingEvery time.Duration) relayFixture {
	t.Helper()
	env := authtest.New(t)
	svc := gatewaytest.New(t, env, gateway.Options{CallTimeout: 2 * time.Second})
	lib, guard := env.Doors(t, svc)
	ts := httptest.NewServer(server.New(server.Options{
		Middleware: []func(http.Handler) http.Handler{guard.Middleware},
		Mounts: []func(chi.Router){
			api.MountRelay(api.RelayOptions{Core: lib, PingEvery: pingEvery}),
		},
		LongLived: []string{api.RelayPath},
	}))
	t.Cleanup(ts.Close)
	return relayFixture{env: env, svc: svc, url: ts.URL}
}

// signIn signs a machine's CLI in as a user and returns its secret.
func (f relayFixture) signIn(t *testing.T, userID int64) (string, auth.CLISession) {
	t.Helper()
	return f.env.CLISignIn(t, userID, "machine")
}

func TestRelayEndpointServesARelay(t *testing.T) {
	fx := relayServer(t, 0)
	pat := fx.env.User(t, "pat", false)
	ctx := t.Context()
	token, _ := fx.signIn(t, pat.ID)

	laptop := connectRelay(t, fx.url, token, "laptop", "files")
	var relays []gateway.RelayInfo
	require.Eventually(t, func() bool {
		var err error
		relays, err = fx.svc.Relays(ctx, pat.ID)
		return err == nil && len(relays) == 1 && len(relays[0].Offers) == 1
	}, 5*time.Second, 10*time.Millisecond)

	c, err := fx.svc.AddRelayConnection(ctx, pat.ID, "files", "laptop", "files")
	require.NoError(t, err)
	// A definition that is not a tool is left out, and a field this build
	// does not know does no harm.
	listed, err := fx.svc.Refresh(ctx, pat.NamespaceID, c.ID)
	require.NoError(t, err)
	require.Equal(t, 1, listed.Tools)
	gatewaytest.SetMode(t, fx.svc, c, gateway.ModeDirect, "echo")

	call := func() (string, bool) {
		res, err := fx.svc.Call(ctx, pat.NamespaceID, 0, gateway.Caller{UserID: pat.ID}, "files__echo", json.RawMessage(`{"a":1}`))
		require.NoError(t, err)
		require.Len(t, res.Content, 1)
		return gatewaytest.Text(t, res), res.IsError
	}
	text, failed := call()
	require.False(t, failed)
	require.Equal(t, `files/echo {"a":1}`, text)

	// What the relay says went wrong is never passed on: the agent gets
	// toolrack's words.
	for code, want := range map[string]string{
		relay.CodeRefused:     "refused the call",
		relay.CodeUnknownTool: "refused the call",
		relay.CodeTimeout:     "did not answer in time",
		relay.CodeUnavailable: "the relay there is not connected",
		relay.CodeOverloaded:  "could not reach",
	} {
		laptop.answerWith(code)
		text, failed = call()
		require.True(t, failed, code)
		require.Contains(t, text, want, code)
		require.NotContains(t, text, "own words", code)
	}

	// A call nobody waits for any more is cancelled at the relay, and the
	// connection carries the next one.
	laptop.answerWith("hold")
	text, failed = call()
	require.True(t, failed)
	require.Contains(t, text, "did not answer in time")
	require.Eventually(t, func() bool { return laptop.saw(relay.TypeCancel) }, 5*time.Second, 10*time.Millisecond)
	laptop.answerWith("")
	text, failed = call()
	require.False(t, failed, text)

	// The relay goes: the call says so.
	require.NoError(t, laptop.conn.CloseNow())
	require.Eventually(t, func() bool {
		relays, err := fx.svc.Relays(ctx, pat.ID)
		return err == nil && len(relays) == 0
	}, 5*time.Second, 10*time.Millisecond)
	text, failed = call()
	require.True(t, failed)
	require.Contains(t, text, "the relay there is not connected")
}

func TestRelayEndpointRefuses(t *testing.T) {
	fx := relayServer(t, 0)
	pat := fx.env.User(t, "pat", false)
	cli, _ := fx.signIn(t, pat.ID)
	personal, _, err := fx.env.Auth.CreateToken(t.Context(), pat.ID, "agent", time.Hour)
	require.NoError(t, err)

	status := func(token string, header http.Header) int {
		conn, code, err := dialRelay(t, fx.url, token, header)
		if err == nil {
			_ = conn.CloseNow()
		}
		return code
	}
	// Nobody, a token made for an agent, and a page on another site.
	require.Equal(t, http.StatusUnauthorized, status("", nil))
	require.Equal(t, http.StatusForbidden, status(personal, nil))
	require.Equal(t, http.StatusForbidden, status(cli, http.Header{"Origin": {"https://elsewhere.example.com"}}))

	// A token its maker let manage runs one, as the CLI's sign-in does.
	managing, _, err := fx.env.Auth.MakeToken(t.Context(), pat.ID, auth.NewToken{Name: "server", Manage: true})
	require.NoError(t, err)
	require.Equal(t, http.StatusSwitchingProtocols, status(managing, nil))

	// A first message that is not a registration, a name that is not one,
	// and a version this server does not speak.
	for name, first := range map[string]string{
		"not a registration": `{"v":1,"type":"offer","payload":{"servers":[]}}`,
		"an unknown field":   `{"v":1,"type":"register","payload":{"name":"a","versions":[1],"command":"rm"}}`,
		"a bad name":         `{"v":1,"type":"register","payload":{"name":"My Laptop","versions":[1]}}`,
		"no common version":  `{"v":1,"type":"register","payload":{"name":"a","versions":[99]}}`,
		"not JSON":           `hello`,
	} {
		conn, _, err := dialRelay(t, fx.url, cli, nil)
		require.NoError(t, err, name)
		require.NoError(t, conn.Write(t.Context(), websocket.MessageText, []byte(first)), name)
		_, data, err := conn.Read(t.Context())
		require.NoError(t, err, name)
		env, err := relay.Open(data)
		require.NoError(t, err, name)
		require.Equal(t, relay.TypeError, env.Type, name)
		_, _, err = conn.Read(t.Context())
		require.Error(t, err, name)
		_ = conn.CloseNow()
	}

	// A second relay of the same name is turned away, and the first stays.
	first := connectRelay(t, fx.url, cli, "laptop", "files")
	conn, _, err := dialRelay(t, fx.url, cli, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.CloseNow() })
	frame, err := relay.Encode(relay.TypeRegister, 0, relay.Register{Name: "laptop", Versions: relay.Versions})
	require.NoError(t, err)
	require.NoError(t, conn.Write(t.Context(), websocket.MessageText, frame))
	_, data, err := conn.Read(t.Context())
	require.NoError(t, err)
	env, err := relay.Open(data)
	require.NoError(t, err)
	refusal, err := relay.Decode[relay.Error](env)
	require.NoError(t, err)
	require.Equal(t, relay.CodeNameTaken, refusal.Code)
	relays, err := fx.svc.Relays(t.Context(), pat.ID)
	require.NoError(t, err)
	require.Len(t, relays, 1)

	// A message that breaks the contract ends the relay that sent it.
	require.NoError(t, first.conn.Write(t.Context(), websocket.MessageText, []byte(`{"v":1,"type":"exec","payload":{}}`)))
	require.Equal(t, relay.CodeBadMessage, closedWith(t, first))
}

// Rule: a relay run on an access token ends when the token does.
func TestRelayIsDroppedWhenItsTokenEnds(t *testing.T) {
	fx := relayServer(t, 50*time.Millisecond)
	pat := fx.env.User(t, "pat", false)
	ctx := t.Context()
	secret, token, err := fx.env.Auth.MakeToken(ctx, pat.ID, auth.NewToken{Name: "server", Manage: true})
	require.NoError(t, err)

	server := connectRelay(t, fx.url, secret, "server", "files")
	require.Eventually(t, func() bool { return server.saw(relay.TypePing) }, 5*time.Second, 10*time.Millisecond)
	relays, err := fx.svc.Relays(ctx, pat.ID)
	require.NoError(t, err)
	require.Len(t, relays, 1)

	require.NoError(t, fx.env.Auth.RevokeToken(ctx, pat.ID, token.ID))
	require.Equal(t, relay.CodeRevoked, closedWith(t, server))

	// One that expires goes the same way.
	secret, _, err = fx.env.Auth.MakeToken(ctx, pat.ID, auth.NewToken{Name: "short", Manage: true, Lifetime: time.Hour})
	require.NoError(t, err)
	short := connectRelay(t, fx.url, secret, "short")
	require.Eventually(t, func() bool { return short.saw(relay.TypePing) }, 5*time.Second, 10*time.Millisecond)
	fx.env.Clock.Advance(2 * time.Hour)
	require.Equal(t, relay.CodeRevoked, closedWith(t, short))
}

func TestRelayIsDroppedWhenItsSignInEnds(t *testing.T) {
	fx := relayServer(t, 50*time.Millisecond)
	pat := fx.env.User(t, "pat", false)
	token, signIn := fx.signIn(t, pat.ID)

	laptop := connectRelay(t, fx.url, token, "laptop")
	// It is pinged, and stays while it answers.
	require.Eventually(t, func() bool { return laptop.saw(relay.TypePing) }, 5*time.Second, 10*time.Millisecond)
	relays, err := fx.svc.Relays(t.Context(), pat.ID)
	require.NoError(t, err)
	require.Len(t, relays, 1)

	// A connected relay is its sign-in in use: weeks pass, and the sign-in
	// that would have ended unused is still there.
	for range 3 {
		fx.env.Clock.Advance(10 * 24 * time.Hour)
		at := fx.env.Clock.Now()
		require.Eventually(t, func() bool {
			signIns, err := fx.env.Auth.CLISessions(t.Context(), pat.ID)
			return err == nil && len(signIns) == 1 && !signIns[0].LastUsed.Before(at)
		}, 5*time.Second, 10*time.Millisecond)
	}
	relays, err = fx.svc.Relays(t.Context(), pat.ID)
	require.NoError(t, err)
	require.Len(t, relays, 1)

	require.NoError(t, fx.env.Auth.CloseCLISession(t.Context(), pat.ID, signIn.ID))
	require.Equal(t, relay.CodeRevoked, closedWith(t, laptop))

	// A person ends another one from the page, and it hears that too.
	token, _ = fx.signIn(t, pat.ID)
	desk := connectRelay(t, fx.url, token, "desk")
	require.Eventually(t, func() bool {
		return fx.svc.DisconnectRelay(pat.ID, "desk") == nil
	}, 5*time.Second, 10*time.Millisecond)
	require.Equal(t, relay.CodeDisconnect, closedWith(t, desk))
}
