package auth_test

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
)

func TestClientAddr(t *testing.T) {
	trusting, err := auth.New(nil, auth.Options{Hash: authtest.FastHash, TrustedProxies: []netip.Prefix{
		netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("::1/128"),
	}})
	require.NoError(t, err)
	plain, err := auth.New(nil, auth.Options{Hash: authtest.FastHash})
	require.NoError(t, err)

	for _, tc := range []struct {
		name      string
		svc       *auth.Service
		peer      string
		forwarded []string
		want      string
	}{
		{"no proxy is trusted, so the header is ignored", plain, "198.51.100.1:4000", []string{"203.0.113.9"}, "198.51.100.1"},
		{"a stranger's header is ignored", trusting, "192.0.2.4:4000", []string{"203.0.113.9"}, "192.0.2.4"},
		{"a trusted proxy names the client", trusting, "198.51.100.1:4000", []string{"203.0.113.9"}, "203.0.113.9"},
		{"what the client put in front is not believed", trusting, "198.51.100.1:4000", []string{"192.0.2.66, 203.0.113.9"}, "203.0.113.9"},
		{"further trusted proxies are skipped", trusting, "[::1]:4000", []string{"203.0.113.9, 198.51.100.2", "198.51.100.3"}, "203.0.113.9"},
		{"an IPv4 address written as IPv6 is the same address", trusting, "[::ffff:198.51.100.1]:4000", []string{"::ffff:203.0.113.9"}, "203.0.113.9"},
		{"a proxy that sends no header is the client", trusting, "198.51.100.1:4000", nil, "198.51.100.1"},
		{"a header that is not an address is not believed", trusting, "198.51.100.1:4000", []string{"203.0.113.9, unknown"}, "198.51.100.1"},
		{"only trusted proxies in the header", trusting, "198.51.100.1:4000", []string{"198.51.100.2"}, "198.51.100.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/login", nil)
			r.RemoteAddr = tc.peer
			for _, v := range tc.forwarded {
				r.Header.Add("X-Forwarded-For", v)
			}
			require.Equal(t, tc.want, tc.svc.ClientAddr(r))
		})
	}
}
