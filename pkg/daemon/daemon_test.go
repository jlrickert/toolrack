package daemon_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/pkg/daemon"
)

type fakeExt struct{}

func (fakeExt) Name() string { return "fake" }

func (fakeExt) Routes(r chi.Router) {
	r.Get("/fake", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("fake route")) })
}

func (fakeExt) Commands(*toolkit.Runtime) []*cobra.Command {
	return []*cobra.Command{{
		Use: "fake",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), "fake command")
			return err
		},
	}}
}

func newRoot(t *testing.T, exts ...daemon.Extension) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	rt, err := toolkit.NewTestRuntime(t.TempDir(), "/home/tester", "tester")
	require.NoError(t, err)
	root := daemon.NewRootCmd(rt, "test", exts...)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	return root, &out
}

func TestVersion(t *testing.T) {
	root, out := newRoot(t)
	root.SetArgs([]string{"version"})
	require.NoError(t, root.Execute())
	require.Equal(t, "toolrackd test\n", out.String())
}

func TestExtensionCommandIsRegistered(t *testing.T) {
	root, out := newRoot(t, fakeExt{})
	root.SetArgs([]string{"fake"})
	require.NoError(t, root.Execute())
	require.Equal(t, "fake command\n", out.String())
}

func TestServeMountsExtensionRoutesAndDrains(t *testing.T) {
	// Reserve a free loopback port, then release it for serve to bind.
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	root, _ := newRoot(t, fakeExt{})
	root.SetArgs([]string{"serve", "--addr", addr})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()

	get := func(path string) (int, string) {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+addr+path, nil)
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, ""
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	require.Eventually(t, func() bool {
		code, _ := get("/healthz")
		return code == http.StatusOK
	}, 5*time.Second, 20*time.Millisecond)

	code, body := get("/fake")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "fake route", body)

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not shut down after its context was cancelled")
	}
}
