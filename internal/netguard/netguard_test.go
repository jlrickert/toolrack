package netguard_test

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/netguard"
)

// v4 builds an IPv4 address from its four numbers. The private ranges are
// written this way so they are not literal addresses in the source.
func v4(a, b, c, d byte) netip.Addr { return netip.AddrFrom4([4]byte{a, b, c, d}) }

func TestAllowed(t *testing.T) {
	var g netguard.Guard
	public := []netip.Addr{
		netip.MustParseAddr("203.0.113.7"),
		netip.MustParseAddr("2001:db8::1"),
		netip.MustParseAddr("::ffff:203.0.113.7"),
	}
	refused := []netip.Addr{
		v4(127, 0, 0, 1), netip.IPv6Loopback(),
		v4(10, 1, 2, 3), v4(172, 16, 0, 1), v4(192, 168, 1, 1), // private
		v4(169, 254, 169, 254), // link-local, where cloud metadata lives
		v4(100, 64, 0, 1),      // shared address space
		v4(0, 0, 0, 0), netip.IPv6Unspecified(),
		netip.MustParseAddr("fe80::1"), netip.MustParseAddr("fd00::1"),
		v4(224, 0, 0, 1),
		netip.AddrFrom16(v4(127, 0, 0, 1).As16()), // IPv4-mapped loopback
		netip.AddrFrom16(v4(169, 254, 169, 254).As16()),
		{},
	}
	for _, addr := range public {
		require.True(t, g.Allowed(addr), addr)
	}
	for _, addr := range refused {
		require.False(t, g.Allowed(addr), addr)
	}

	// The operator's list opens exactly what it names.
	g.Allow = []netip.Prefix{netip.PrefixFrom(v4(127, 0, 0, 0), 8)}
	require.True(t, g.Allowed(v4(127, 0, 0, 1)))
	require.True(t, g.Allowed(netip.AddrFrom16(v4(127, 0, 0, 1).As16())))
	require.False(t, g.Allowed(netip.IPv6Loopback()))
	require.False(t, g.Allowed(v4(192, 168, 1, 1)))
}

func TestCheckURL(t *testing.T) {
	for _, ok := range []string{"https://mcp.example.com/mcp", "http://mcp.example.com:8080", "https://mcp.example.com/a?b=c"} {
		_, err := netguard.CheckURL(ok)
		require.NoError(t, err, ok)
	}
	for _, bad := range []string{"", "mcp.example.com", "ftp://mcp.example.com", "file:///etc/passwd", "https://", "https://sam:secret@mcp.example.com", "https://mcp.example.com/#x", "://"} {
		_, err := netguard.CheckURL(bad)
		require.Error(t, err, bad)
	}
}

func TestClientDialsOnlyAllowedAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("reached"))
	}))
	t.Cleanup(srv.Close)

	get := func(g netguard.Guard, url string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
		require.NoError(t, err)
		return g.Client().Do(req)
	}

	// The test server is on loopback: refused, by address and by name.
	_, err := get(netguard.Guard{}, srv.URL) //nolint:bodyclose // refused: there is no response
	require.ErrorIs(t, err, netguard.ErrRefused)
	_, err = get(netguard.Guard{}, strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)) //nolint:bodyclose // refused too
	require.ErrorIs(t, err, netguard.ErrRefused)

	// Allowed by the operator: reached.
	open := netguard.Guard{Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}}
	resp, err := get(open, srv.URL)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestClientFollowsNoRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the redirect was followed")
	}))
	t.Cleanup(target.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	t.Cleanup(srv.Close)

	open := netguard.Guard{Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	resp, err := open.Client().Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusFound, resp.StatusCode)
}

func TestHeaderTimeout(t *testing.T) {
	require.Equal(t, netguard.DefaultHeaderTimeout, netguard.Guard{}.Transport().ResponseHeaderTimeout)
	// A caller whose requests may run longer says so, and is not cut short.
	slow := netguard.Guard{HeaderTimeout: 55 * time.Second}
	require.Equal(t, 55*time.Second, slow.Transport().ResponseHeaderTimeout)
}
