package client_test

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/pkg/client"
)

type fakeExt struct{}

func (fakeExt) Name() string { return "fake" }

func (fakeExt) Commands(*toolkit.Runtime) []*cobra.Command {
	return []*cobra.Command{{
		Use: "fake",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), "fake command")
			return err
		},
	}}
}

func run(t *testing.T, exts []client.Extension, args ...string) string {
	t.Helper()
	rt, err := toolkit.NewTestRuntime(t.TempDir(), "/home/tester", "tester")
	require.NoError(t, err)
	root := client.NewRootCmd(rt, "test", exts...)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	require.NoError(t, root.Execute())
	return out.String()
}

func TestVersion(t *testing.T) {
	require.Equal(t, "toolrack test\n", run(t, nil, "version"))
}

func TestExtensionCommandIsRegistered(t *testing.T) {
	require.Equal(t, "fake command\n", run(t, []client.Extension{fakeExt{}}, "fake"))
}

func TestMCPServerInitializesWithNoTools(t *testing.T) {
	ctx := context.Background()
	serverT, clientT := mcp.NewInMemoryTransports()
	ss, err := client.NewMCPServer("test").Connect(ctx, serverT, nil)
	require.NoError(t, err)
	defer func() { _ = ss.Close() }()

	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil).Connect(ctx, clientT, nil)
	require.NoError(t, err)
	defer func() { _ = cs.Close() }()

	require.Equal(t, "toolrack", cs.InitializeResult().ServerInfo.Name)
	tools, err := cs.ListTools(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, tools.Tools)
}
