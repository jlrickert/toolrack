package gateway_test

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// switches is who may use the connector "test", as a test sets it.
type switches struct {
	mu  sync.Mutex
	per map[int64]gateway.Access
}

func (s *switches) set(userID int64, a gateway.Access) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.per == nil {
		s.per = map[int64]gateway.Access{}
	}
	s.per[userID] = a
}

func (s *switches) access(_ context.Context, userID int64, _ string) (gateway.Access, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.per[userID], nil
}

// Rule: a hosted connection is an account on a connector service, named by
// a key that says nothing of its person. Its tools are offered once the
// account is set up, and are cataloged, hidden and called as any server's.
func TestAHostedConnectionServesItsAccountsTools(t *testing.T) {
	env := authtest.New(t)
	service := mcptest.NewConnector(t)
	svc := gatewaytest.New(t, env, gateway.Options{Connectors: gatewaytest.Connectors(service)})
	pat := env.User(t, "pat", false)
	ctx := t.Context()

	offers, err := svc.ConnectorOffers(ctx, pat.ID)
	require.NoError(t, err)
	require.Len(t, offers, 1)
	require.Equal(t, "test", offers[0].Name)
	require.Equal(t, "Test connector", offers[0].Title)
	require.NotEmpty(t, offers[0].Warning)
	require.Zero(t, offers[0].ConnectionID)

	c, err := svc.AddHostedConnection(ctx, pat.ID, "phone", "test")
	require.NoError(t, err)
	require.Equal(t, gateway.KindHosted, c.Kind)
	require.Equal(t, "test", c.Connector)
	keys := service.Accounts()
	require.Len(t, keys, 1)
	require.Len(t, keys[0], 32)
	require.NotContains(t, keys[0], "pat")

	// Before the account is signed in there is a setup to do and no tools.
	setup, err := svc.ConnectionSetup(ctx, pat.NamespaceID, c.ID, pat.ID)
	require.NoError(t, err)
	require.Equal(t, gateway.SetupNeeded, setup.State)
	require.NotNil(t, setup.Form)
	require.Equal(t, "sign-in", setup.Form.Action)
	_, err = svc.Refresh(ctx, pat.NamespaceID, c.ID)
	require.Error(t, err)

	setup, err = svc.SetUpConnection(ctx, pat.NamespaceID, c.ID, pat.ID, "sign-in", map[string]string{"phone": "555 0100"})
	require.NoError(t, err)
	require.Equal(t, gateway.SetupWaiting, setup.State)
	require.Len(t, setup.Show, 2)
	require.Equal(t, gateway.ShowCode, setup.Show[0].Kind)
	require.Equal(t, mcptest.SetupCode, setup.Show[0].Text)
	require.Equal(t, gateway.ShowImage, setup.Show[1].Kind)
	require.NotEmpty(t, setup.Show[1].Image)
	require.Equal(t, 2, setup.RefreshSeconds)

	service.Finish()
	setup, err = svc.ConnectionSetup(ctx, pat.NamespaceID, c.ID, pat.ID)
	require.NoError(t, err)
	require.Equal(t, gateway.SetupReady, setup.State)
	_, err = svc.Refresh(ctx, pat.NamespaceID, c.ID)
	require.NoError(t, err)

	// The tools start hidden, as every tool does.
	offered, err := svc.OfferedTools(ctx, pat.NamespaceID, 0, pat.ID)
	require.NoError(t, err)
	require.Empty(t, offered)
	require.Equal(t, "send", gatewaytest.Tool(t, svc, c, "send").Feature)
	require.Empty(t, gatewaytest.Tool(t, svc, c, "echo").Feature)

	gatewaytest.SetMode(t, svc, c, gateway.ModeDirect, "echo", "send")
	offered, err = svc.OfferedTools(ctx, pat.NamespaceID, 0, pat.ID)
	require.NoError(t, err)
	require.Equal(t, []string{"phone__echo", "phone__send"}, names(offered))
	res, err := svc.Call(ctx, pat.NamespaceID, 0, gateway.Caller{UserID: pat.ID}, "phone__echo", []byte(`{"text":"hi"}`))
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.Len(t, service.Server(t).Calls(), 1)

	offers, err = svc.ConnectorOffers(ctx, pat.ID)
	require.NoError(t, err)
	require.Equal(t, c.ID, offers[0].ConnectionID)
	require.Equal(t, "phone", offers[0].ConnectionName)
}

// Rule: the step that starts a sign-in is what lists the account's tools
// when the sign-in ends somewhere else. Reading where a setup stands lists
// nothing.
func TestTheToolsAreListedWhenASignInEnds(t *testing.T) {
	env := authtest.New(t)
	service := mcptest.NewConnector(t)
	svc := gatewaytest.New(t, env, gateway.Options{Connectors: gatewaytest.Connectors(service), SetupPoll: 5 * time.Millisecond})
	pat := env.User(t, "pat", false)
	ctx := t.Context()

	c, err := svc.AddHostedConnection(ctx, pat.ID, "phone", "test")
	require.NoError(t, err)
	_, err = svc.SetUpConnection(ctx, pat.NamespaceID, c.ID, pat.ID, "sign-in", map[string]string{"phone": "555 0100"})
	require.NoError(t, err)
	listed := func() int {
		_, total, err := svc.Tools(ctx, pat.NamespaceID, c.ID, 0, gateway.ToolFilter{})
		require.NoError(t, err)
		return total
	}
	require.Never(t, func() bool { return listed() > 0 }, 50*time.Millisecond, 10*time.Millisecond)

	service.Finish()
	require.Eventually(t, func() bool { return listed() > 0 }, 5*time.Second, 10*time.Millisecond)
}

// Rule: a sign-in that ended while toolrackd was not running is found when
// it starts: the tools of a hosted connection never listed are listed once
// its account is ready, without anybody asking.
func TestAHostedConnectionNeverListedIsListedAfterAStart(t *testing.T) {
	env := authtest.New(t)
	service := mcptest.NewConnector(t)
	before := gatewaytest.New(t, env, gateway.Options{Connectors: gatewaytest.Connectors(service)})
	pat := env.User(t, "pat", false)
	ctx := t.Context()

	c, err := before.AddHostedConnection(ctx, pat.ID, "phone", "test")
	require.NoError(t, err)
	_, err = before.SetUpConnection(ctx, pat.NamespaceID, c.ID, pat.ID, "sign-in", map[string]string{"phone": "555 0100"})
	require.NoError(t, err)
	before.Close()
	service.Finish()

	after := gatewaytest.New(t, env, gateway.Options{Connectors: gatewaytest.Connectors(service), SetupPoll: 5 * time.Millisecond})
	require.Eventually(t, func() bool {
		_, total, err := after.Tools(ctx, pat.NamespaceID, c.ID, 0, gateway.ToolFilter{})
		require.NoError(t, err)
		return total > 0
	}, 5*time.Second, 10*time.Millisecond)
}

// Rule: when a sign-in ends and the account's tools cannot be listed, the
// connection is marked as failed, so its owner is shown that and not a
// listing still to come. A listing that works takes the mark away.
func TestAListingThatFailsWhenASignInEndsMarksTheConnection(t *testing.T) {
	env := authtest.New(t)
	service := mcptest.NewConnector(t)
	service.RefuseTools(true)
	svc := gatewaytest.New(t, env, gateway.Options{Connectors: gatewaytest.Connectors(service), SetupPoll: 5 * time.Millisecond})
	pat := env.User(t, "pat", false)
	ctx := t.Context()

	c, err := svc.AddHostedConnection(ctx, pat.ID, "phone", "test")
	require.NoError(t, err)
	_, err = svc.SetUpConnection(ctx, pat.NamespaceID, c.ID, pat.ID, "sign-in", map[string]string{"phone": "555 0100"})
	require.NoError(t, err)
	read := func() gateway.Connection {
		got, err := svc.Connection(ctx, pat.NamespaceID, c.ID)
		require.NoError(t, err)
		return got
	}
	require.Nil(t, read().ListedAt)

	service.Finish()
	require.Eventually(t, func() bool { return read().ListFailed }, 5*time.Second, 10*time.Millisecond)
	require.NotNil(t, read().ListedAt)

	service.RefuseTools(false)
	_, err = svc.Refresh(ctx, pat.NamespaceID, c.ID)
	require.NoError(t, err)
	require.False(t, read().ListFailed)
	require.Positive(t, read().Tools)
}

// Rule: a connector's tool is offered, and can be called, only by a person
// allowed the connector and the feature the tool belongs to. Whoever
// decides is asked every time, so a switch turned off takes the tool away
// at once.
func TestAConnectorsToolNeedsItsFeatureAllowed(t *testing.T) {
	env := authtest.New(t)
	service := mcptest.NewConnector(t)
	allowed := &switches{}
	svc := gatewaytest.New(t, env, gateway.Options{Connectors: gatewaytest.Connectors(service), Access: allowed.access})
	pat := env.User(t, "pat", false)
	ctx := t.Context()
	by := gateway.Caller{UserID: pat.ID}

	allowed.set(pat.ID, gateway.Access{Use: true})
	c := gatewaytest.Host(t, svc, pat, service)
	gatewaytest.SetMode(t, svc, c, gateway.ModeDirect, "echo", "send")

	offered, err := svc.OfferedTools(ctx, pat.NamespaceID, 0, pat.ID)
	require.NoError(t, err)
	require.Equal(t, []string{"hosted__echo"}, names(offered))
	_, err = svc.Call(ctx, pat.NamespaceID, 0, by, "hosted__send", nil)
	require.ErrorIs(t, err, gateway.ErrNoSuchTool)
	require.Empty(t, service.Server(t).Calls())

	allowed.set(pat.ID, gateway.Access{Use: true, Features: []string{"send"}})
	offered, err = svc.OfferedTools(ctx, pat.NamespaceID, 0, pat.ID)
	require.NoError(t, err)
	require.Equal(t, []string{"hosted__echo", "hosted__send"}, names(offered))
	_, err = svc.Call(ctx, pat.NamespaceID, 0, by, "hosted__send", nil)
	require.NoError(t, err)

	// With the connector itself turned off, nothing of it is left, and its
	// service is not asked about the account.
	allowed.set(pat.ID, gateway.Access{})
	offered, err = svc.OfferedTools(ctx, pat.NamespaceID, 0, pat.ID)
	require.NoError(t, err)
	require.Empty(t, offered)
	_, err = svc.Call(ctx, pat.NamespaceID, 0, by, "hosted__echo", nil)
	require.ErrorIs(t, err, gateway.ErrNoSuchTool)
	setup, err := svc.ConnectionSetup(ctx, pat.NamespaceID, c.ID, pat.ID)
	require.NoError(t, err)
	require.Equal(t, gateway.SetupOff, setup.State)
}

// Rule: a person not allowed a connector is not shown it and cannot add
// it, and is answered as if it were not there.
func TestAConnectorNotAllowedIsNotThere(t *testing.T) {
	env := authtest.New(t)
	service := mcptest.NewConnector(t)
	allowed := &switches{}
	svc := gatewaytest.New(t, env, gateway.Options{Connectors: gatewaytest.Connectors(service), Access: allowed.access})
	pat, sam := env.User(t, "pat", false), env.User(t, "sam", false)
	ctx := t.Context()
	allowed.set(sam.ID, gateway.Access{Use: true, All: true})

	offers, err := svc.ConnectorOffers(ctx, pat.ID)
	require.NoError(t, err)
	require.Empty(t, offers)
	_, off := svc.AddHostedConnection(ctx, pat.ID, "phone", "test")
	_, absent := svc.AddHostedConnection(ctx, pat.ID, "phone", "nothing")
	require.Error(t, off)
	require.Equal(t, absent, off)
	require.Empty(t, service.Accounts())

	offers, err = svc.ConnectorOffers(ctx, sam.ID)
	require.NoError(t, err)
	require.Len(t, offers, 1)
}

// Rule: removing a hosted connection erases its account on the service
// first. When the service does not answer, the connection stays, so nobody
// is told that what the service holds is gone when it is not.
func TestRemovingAHostedConnectionErasesItsAccount(t *testing.T) {
	env := authtest.New(t)
	service := mcptest.NewConnector(t)
	svc := gatewaytest.New(t, env, gateway.Options{Connectors: gatewaytest.Connectors(service)})
	pat, sam := env.User(t, "pat", false), env.User(t, "sam", false)
	ctx := t.Context()

	c := gatewaytest.Host(t, svc, pat, service)
	key := service.Accounts()[0]

	// Not another person's to remove, or to set up.
	require.ErrorIs(t, svc.RemoveConnection(ctx, sam.NamespaceID, c.ID), gateway.ErrNotFound)
	_, err := svc.ConnectionSetup(ctx, sam.NamespaceID, c.ID, sam.ID)
	require.ErrorIs(t, err, gateway.ErrNotFound)
	_, err = svc.SetUpConnection(ctx, sam.NamespaceID, c.ID, sam.ID, "sign-out", nil)
	require.ErrorIs(t, err, gateway.ErrNotFound)
	require.Empty(t, service.Erased())

	service.Down(true)
	err = svc.RemoveConnection(ctx, pat.NamespaceID, c.ID)
	var words gateway.UserError
	require.ErrorAs(t, err, &words)
	_, err = svc.Connection(ctx, pat.NamespaceID, c.ID)
	require.NoError(t, err)
	setup, err := svc.ConnectionSetup(ctx, pat.NamespaceID, c.ID, pat.ID)
	require.NoError(t, err)
	require.Equal(t, gateway.SetupUnreachable, setup.State)

	service.Down(false)
	require.NoError(t, svc.RemoveConnection(ctx, pat.NamespaceID, c.ID))
	require.Equal(t, []string{key}, service.Erased())
	require.Empty(t, service.Accounts())
	_, err = svc.Connection(ctx, pat.NamespaceID, c.ID)
	require.ErrorIs(t, err, gateway.ErrNotFound)
}

// Rule: a person has one connection to a connector, it takes no credential
// of theirs, and a name that is taken leaves no account behind.
func TestOneHostedConnectionToAConnector(t *testing.T) {
	env := authtest.New(t)
	service := mcptest.NewConnector(t)
	svc := gatewaytest.New(t, env, gateway.Options{Connectors: gatewaytest.Connectors(service)})
	pat := env.User(t, "pat", false)
	ctx := t.Context()
	var words gateway.UserError

	c := gatewaytest.Host(t, svc, pat, service)
	_, err := svc.AddHostedConnection(ctx, pat.ID, "again", "test")
	require.ErrorAs(t, err, &words)
	require.Len(t, service.Accounts(), 1)
	require.Len(t, service.Erased(), 1)

	err = svc.SetCredential(ctx, pat.NamespaceID, c.ID, gateway.Credential{Kind: gateway.AuthBearer, Value: "a value made for this test"})
	require.ErrorAs(t, err, &words)
}

// Rule: a service that lost an account is asked to make it again, and the
// person starts its setup over.
func TestAForgottenAccountIsMadeAgain(t *testing.T) {
	env := authtest.New(t)
	service := mcptest.NewConnector(t)
	svc := gatewaytest.New(t, env, gateway.Options{Connectors: gatewaytest.Connectors(service)})
	pat := env.User(t, "pat", false)

	c := gatewaytest.Host(t, svc, pat, service)
	key := service.Accounts()[0]
	service.Forget()
	setup, err := svc.ConnectionSetup(t.Context(), pat.NamespaceID, c.ID, pat.ID)
	require.NoError(t, err)
	require.Equal(t, gateway.SetupNeeded, setup.State)
	require.Equal(t, []string{key}, service.Accounts())
}

// Rule: what a connector service says is an upstream's text. It is bounded,
// only the kinds the protocol has are kept, and an image is a PNG or is
// left out.
func TestWhatAConnectorServiceSaysIsBounded(t *testing.T) {
	env := authtest.New(t)
	service := mcptest.NewConnector(t)
	svc := gatewaytest.New(t, env, gateway.Options{Connectors: gatewaytest.Connectors(service)})
	pat := env.User(t, "pat", false)
	ctx := t.Context()
	c := gatewaytest.Host(t, svc, pat, service)

	long := strings.Repeat("é", 5000)
	service.Say(map[string]any{
		"state":   "anything",
		"message": long + "\x00",
		"show": []map[string]any{
			{"kind": "html", "text": "<script>"},
			{"kind": "image", "data": []byte("<svg onload=alert(1)>")},
			{"kind": "image", "data": append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 300<<10)...)},
			{"kind": "code", "label": long, "text": long},
		},
		"form": map[string]any{"action": "Sign In", "fields": []map[string]any{{"name": "phone"}}},
		"actions": []map[string]any{
			{"name": "../escape", "label": "no"},
			{"name": "ok", "confirm": long},
		},
		"refresh_seconds": 100000,
	})
	setup, err := svc.ConnectionSetup(ctx, pat.NamespaceID, c.ID, pat.ID)
	require.NoError(t, err)
	require.Equal(t, gateway.SetupFailed, setup.State)
	require.LessOrEqual(t, len(setup.Message), 2000)
	require.NotContains(t, setup.Message, "\x00")
	require.Len(t, setup.Show, 1)
	require.Equal(t, gateway.ShowCode, setup.Show[0].Kind)
	require.LessOrEqual(t, len(setup.Show[0].Text), 120)
	require.Nil(t, setup.Form)
	require.Len(t, setup.Actions, 1)
	require.Equal(t, "ok", setup.Actions[0].Label)
	require.Equal(t, 60, setup.RefreshSeconds)

	// An action that is not a plain name never reaches the service.
	_, err = svc.SetUpConnection(ctx, pat.NamespaceID, c.ID, pat.ID, "../escape", nil)
	var words gateway.UserError
	require.ErrorAs(t, err, &words)
}
