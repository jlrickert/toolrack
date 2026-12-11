package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
)

func serve(t *testing.T, info api.ServerInfo) *httptest.Server {
	t.Helper()
	r := chi.NewRouter()
	api.Mount(info)(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv
}

func TestServerInfoEncoding(t *testing.T) {
	srv := serve(t, api.ServerInfo{Name: "toolrack", Version: "1.2.3", Capabilities: []string{"zeta", "alpha"}})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+api.ServerInfoPath, nil)
	require.NoError(t, err)
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, "application/json", resp.Header.Get("Content-Type"))

	var raw map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&raw))
	require.Equal(t, []any{"alpha", "zeta"}, raw["capabilities"], "sorted")
	// Empty lists are lists, so a client never has to handle null.
	require.Equal(t, []any{}, raw["extensions"])
	require.Equal(t, []any{}, raw["retired"])
}

func TestClientInfo(t *testing.T) {
	srv := serve(t, api.ServerInfo{Name: "toolrack", Version: "1.2.3", Extensions: []string{"billing"}})
	// A trailing slash on the address is fine.
	info, err := (&api.Client{Server: srv.URL + "/"}).Info(t.Context())
	require.NoError(t, err)
	require.Equal(t, "1.2.3", info.Version)
	require.Equal(t, []string{"billing"}, info.Extensions)
}

func TestClientInfoErrors(t *testing.T) {
	_, err := (&api.Client{Server: "mcp.example.com"}).Info(t.Context())
	require.ErrorContains(t, err, "not an http or https URL")

	notToolrack := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(notToolrack.Close)
	_, err = (&api.Client{Server: notToolrack.URL}).Info(t.Context())
	require.ErrorContains(t, err, "does not describe itself")

	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"name":"something-else"}`))
	}))
	t.Cleanup(other.Close)
	_, err = (&api.Client{Server: other.URL}).Info(t.Context())
	require.ErrorContains(t, err, "not a toolrack server")
}

func TestRequire(t *testing.T) {
	srv := serve(t, api.ServerInfo{
		Name:         "toolrack",
		Version:      "1.2.3",
		Capabilities: []string{"drafts", "billing.invoices", "from-a-newer-server"},
		Retired:      []string{"drafts-preview"},
	})
	c := &api.Client{Server: srv.URL}

	require.NoError(t, c.Require(t.Context(), "drafts"))
	require.NoError(t, c.Require(t.Context(), "billing.invoices"))

	// A retired name means this CLI is the side that is out of date.
	err := c.Require(t.Context(), "drafts-preview")
	var missing *api.MissingCapabilityError
	require.ErrorAs(t, err, &missing)
	require.True(t, missing.Retired)
	require.ErrorContains(t, err, "toolrack update")

	// An absent name means the server does not have the feature.
	err = c.Require(t.Context(), "webhooks")
	require.ErrorAs(t, err, &missing)
	require.False(t, missing.Retired)
	require.ErrorContains(t, err, "version 1.2.3")
	require.ErrorContains(t, err, `"webhooks"`)
}

func TestValidCapability(t *testing.T) {
	for _, ok := range []string{"drafts", "draft-review", "v2", "billing.invoices", "my_ext.usage-report"} {
		require.True(t, api.ValidCapability(ok), ok)
	}
	for _, bad := range []string{"", "Drafts", "drafts.", ".drafts", "a.b.c", "draft_review", "-x", "x-", "a--b", "a b"} {
		require.False(t, api.ValidCapability(bad), bad)
	}
	require.True(t, api.ValidCapabilityName("usage-report"))
	require.False(t, api.ValidCapabilityName("billing.invoices"), "the prefix is not the feature's to choose")
}
