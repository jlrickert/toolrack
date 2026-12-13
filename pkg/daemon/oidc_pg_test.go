package daemon_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/testutil"
)

// With a provider configured, serve starts without reaching it, offers it on
// the sign-in page, and tells the CLI.
func TestServeWithAProviderConfigured(t *testing.T) {
	url := testutil.NewDB(t)
	_, err := run(t, t.Context(), url, nil, "migrate", "up")
	require.NoError(t, err)

	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	root, _, rt := newRoot(t)
	require.NoError(t, rt.Set("TOOLRACK_DATABASE_URL", url))
	require.NoError(t, rt.Set("TOOLRACK_BASE_URL", "http://"+addr))
	// Nothing listens here: discovery waits for the first sign-in.
	require.NoError(t, rt.Set("TOOLRACK_OIDC_ISSUER", "http://127.0.0.1:1/realms/example"))
	require.NoError(t, rt.Set("TOOLRACK_OIDC_CLIENT_ID", "toolrack"))
	require.NoError(t, rt.Set("TOOLRACK_OIDC_LABEL", "Company sign-on"))
	root.SetArgs([]string{"serve", "--addr", addr})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()
	defer func() {
		cancel()
		require.NoError(t, <-done)
	}()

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
	}, 10*time.Second, 20*time.Millisecond)

	_, body := get("/api/v1/server")
	require.Contains(t, body, `"capabilities":["accounts","connectors","device-login","drafts","gateway","groups","members","namespaces","oidc-login","policies","projects","published-connections","racks","raises","relay","shared-namespaces","tokens"]`)
	_, body = get("/login")
	require.Contains(t, body, `href="/auth/oidc/login">Company sign-on</a>`)
	code, body := get("/auth/oidc/login")
	require.Equal(t, http.StatusServiceUnavailable, code)
	require.Contains(t, body, "cannot be reached")
}

func TestServeRefusesHalfAProviderConfiguration(t *testing.T) {
	url := testutil.NewDB(t)
	root, _, rt := newRoot(t)
	require.NoError(t, rt.Set("TOOLRACK_DATABASE_URL", url))
	require.NoError(t, rt.Set("TOOLRACK_OIDC_ISSUER", "https://id.example.com/realms/example"))
	root.SetArgs([]string{"serve", "--addr", "127.0.0.1:0"})
	require.ErrorContains(t, root.ExecuteContext(t.Context()), "TOOLRACK_OIDC_CLIENT_ID")

	// The schema can still be migrated and the accounts reached: neither
	// uses the provider.
	for _, args := range [][]string{{"migrate", "up"}, {"user", "list"}} {
		root, _, rt := newRoot(t)
		require.NoError(t, rt.Set("TOOLRACK_DATABASE_URL", url))
		require.NoError(t, rt.Set("TOOLRACK_OIDC_ISSUER", "https://id.example.com/realms/example"))
		root.SetArgs(args)
		require.NoError(t, root.ExecuteContext(t.Context()), args)
	}
}
