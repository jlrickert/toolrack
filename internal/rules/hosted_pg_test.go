package rules_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// Rule: who may use a connector is asked in one place, and every door
// answers by it. An agent is offered a connector's tool, and can call it,
// only while its person is allowed the tool's feature; a person not
// allowed the connector is shown nothing of it through any door.
func TestEveryDoorAnswersByWhoMayUseAConnector(t *testing.T) {
	service := mcptest.NewConnector(t)
	var use, send atomic.Bool
	use.Store(true)
	w := newWorldWith(t, gateway.Options{
		Connectors: gatewaytest.Connectors(service),
		Access: func(context.Context, int64, string) (gateway.Access, error) {
			a := gateway.Access{Use: use.Load()}
			if send.Load() {
				a.Features = []string{"send"}
			}
			return a, nil
		},
	})
	ctx := t.Context()
	pat := w.env.User(t, "pat", false)
	secret, _ := w.env.CLISignIn(t, pat.ID, "laptop")
	person := w.program(t, "a person's CLI sign-in", secret)
	cli := w.client(secret)
	c := gatewaytest.Host(t, w.gw, pat, service)
	gatewaytest.SetMode(t, w.gw, c, gateway.ModeDirect, "echo", "send")
	token, _, err := w.core.CreateToken(ctx, person.actor, core.NewToken{Name: "agent"})
	require.NoError(t, err)
	agent := w.throughRack(t, w.program(t, "an agent", token))

	offered := func() []string {
		tools, err := w.core.OfferedTools(ctx, agent.actor)
		require.NoError(t, err)
		out := []string{}
		for _, tool := range tools {
			if !gateway.IsBuiltin(tool.FullName) {
				out = append(out, tool.FullName)
			}
		}
		return out
	}
	require.Equal(t, []string{"hosted__echo"}, offered())
	_, err = w.core.CallTool(ctx, agent.actor, "hosted__send", nil)
	require.ErrorIs(t, err, core.ErrNoSuchTool)
	// The person is told which of the tools is not theirs to offer.
	detail, err := cli.Connection(ctx, "", "hosted", api.ToolFilter{Query: "send"})
	require.NoError(t, err)
	require.False(t, detail.Tools[0].Allowed)
	require.False(t, detail.Tools[0].Offered)
	require.Equal(t, "direct", detail.Tools[0].Mode)

	send.Store(true)
	require.Equal(t, []string{"hosted__echo", "hosted__send"}, offered())
	_, err = w.core.CallTool(ctx, agent.actor, "hosted__send", nil)
	require.NoError(t, err)

	use.Store(false)
	require.Empty(t, offered())
	ns, err := cli.Namespace(ctx, "")
	require.NoError(t, err)
	require.Empty(t, ns.Connectors)
	// The connection is still the person's to see, and to remove.
	detail, err = cli.Connection(ctx, "", "hosted", api.ToolFilter{})
	require.NoError(t, err)
	require.Equal(t, "off", detail.Setup.State)
	_, err = cli.AddConnection(ctx, "", api.NewConnection{Name: "again", Connector: "test"})
	require.Error(t, err)
	require.NoError(t, cli.RemoveConnection(ctx, "", "hosted"))
	require.Len(t, service.Erased(), 1)
}

// Rule: a connector costs the database one statement where it is shown: a
// namespace's view finds which connectors its reader already added. What a
// connector service says is kept in memory, and asking who may use one is
// not the database's to answer here.
func TestAConnectorCostsOneStatementWhereItIsShown(t *testing.T) {
	service := mcptest.NewConnector(t)
	w := newWorldWith(t, gateway.Options{Connectors: gatewaytest.Connectors(service)})
	ctx := t.Context()
	pat := w.env.User(t, "pat", false)
	secret, _ := w.env.CLISignIn(t, pat.ID, "laptop")
	person := w.program(t, "a person's CLI sign-in", secret)
	c := gatewaytest.Host(t, w.gw, pat, service)
	gatewaytest.SetMode(t, w.gw, c, gateway.ModeDirect, "echo")
	token, _, err := w.core.CreateToken(ctx, person.actor, core.NewToken{Name: "agent"})
	require.NoError(t, err)
	agent := w.throughRack(t, w.program(t, "an agent", token))

	costs := []struct {
		name string
		want int
		do   func() error
	}{
		// Its connections, and which connectors it already uses.
		{"see a namespace", 2, func() error { _, err := w.core.Namespace(ctx, person.actor, core.Own); return err }},
		// As for any tools: the connector adds nothing.
		{"list the tools an agent is offered", 1, func() error { _, err := w.core.OfferedTools(ctx, agent.actor); return err }},
		// Find the connection, and find its account.
		{"see where an account stands", 2, func() error {
			_, err := w.core.ConnectionSetup(ctx, person.actor, core.Own, core.ByName("hosted"))
			return err
		}},
		{"take a step of a setup", 2, func() error {
			_, err := w.core.SetUpConnection(ctx, person.actor, core.Own, core.ByName("hosted"), "sign-out", nil)
			return err
		}},
	}
	for _, cost := range costs {
		var err error
		got := w.sent(func() { err = cost.do() })
		require.NoError(t, err, cost.name)
		require.Len(t, got, cost.want, "%s:\n%s", cost.name, listing(got))
	}
}
