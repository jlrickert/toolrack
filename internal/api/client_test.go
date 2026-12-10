package api_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
)

func TestClientMCP(t *testing.T) {
	var got *http.Request
	answer := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(r.Context())
		answer(w)
	}))
	t.Cleanup(srv.Close)
	c := &api.Client{Server: srv.URL + "/", Credential: "trk_test", UserAgent: "toolrack/test"}
	ctx := t.Context()

	status, body, err := c.MCP(ctx, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`), "")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status)
	require.JSONEq(t, `{"jsonrpc":"2.0","id":1,"result":{}}`, string(body))
	require.Equal(t, api.MCPPath, got.URL.Path)
	require.Equal(t, "Bearer trk_test", got.Header.Get("Authorization"))
	require.Equal(t, "application/json", got.Header.Get("Content-Type"))
	require.Equal(t, "toolrack/test", got.Header.Get("User-Agent"))
	require.Empty(t, got.Header.Get(api.ProtocolVersionHeader), "none is agreed on yet")

	_, _, err = c.MCP(ctx, []byte(`{}`), "2025-06-18")
	require.NoError(t, err)
	require.Equal(t, "2025-06-18", got.Header.Get(api.ProtocolVersionHeader))

	// A notice is taken with no answer.
	answer = func(w http.ResponseWriter) { w.WriteHeader(http.StatusAccepted) }
	status, body, err = c.MCP(ctx, []byte(`{}`), "")
	require.NoError(t, err)
	require.Equal(t, http.StatusAccepted, status)
	require.Nil(t, body)

	// An answer that is not JSON is the server's own page, not MCP: the
	// status is all the caller gets.
	answer = func(w http.ResponseWriter) { http.Error(w, "<html>bad gateway</html>", http.StatusBadGateway) }
	status, body, err = c.MCP(ctx, []byte(`{}`), "")
	require.NoError(t, err)
	require.Equal(t, http.StatusBadGateway, status)
	require.Nil(t, body)

	answer = func(w http.ResponseWriter) { w.WriteHeader(http.StatusUnauthorized) }
	status, _, err = c.MCP(ctx, []byte(`{}`), "")
	require.ErrorIs(t, err, api.ErrNotSignedIn)
	require.Equal(t, http.StatusUnauthorized, status)

	// Without a token nothing is sent.
	got = nil
	_, _, err = (&api.Client{Server: srv.URL}).MCP(ctx, []byte(`{}`), "")
	require.ErrorIs(t, err, api.ErrNotSignedIn)
	require.Nil(t, got)

	_, _, err = (&api.Client{Server: "mcp.example.com", Credential: "trk_test"}).MCP(ctx, []byte(`{}`), "")
	require.ErrorContains(t, err, "not an http or https URL")
}
