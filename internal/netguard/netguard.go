// Package netguard makes the HTTP client toolrackd uses for addresses its
// users supply, such as a connection's MCP server.
//
// A user must not be able to point toolrackd at the operator's own network.
// The client refuses loopback, private, link-local, and other non-public
// addresses unless the operator has allowed them. The check is made on the
// address actually dialed, after the name is resolved, so a name that
// resolves to a private address is refused as well. It follows no redirects
// and uses no proxy.
package netguard

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"
)

// ErrRefused means an address is one toolrackd does not connect to.
var ErrRefused = errors.New("the address is not a public one, and this server does not connect to it")

// shared is the carrier-grade NAT range, which is not public either.
var shared = netip.MustParsePrefix("100.64.0.0/10")

// Guard decides which addresses may be dialed.
type Guard struct {
	// Allow lists addresses and ranges that are permitted although they are
	// not public.
	Allow []netip.Prefix
	// HeaderTimeout is how long the client waits for an answer to begin.
	// Zero means DefaultHeaderTimeout. A caller whose requests may take
	// longer sets it, so a slow answer is not mistaken for no answer.
	HeaderTimeout time.Duration
}

// DefaultHeaderTimeout is how long a client waits for an answer to begin
// when its Guard does not say.
const DefaultHeaderTimeout = 30 * time.Second

// Listed reports whether addr is one the operator allowed by name: it is in
// Allow. An address like that is the operator's own, such as a server on
// the same machine.
func (g Guard) Listed(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, p := range g.Allow {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// Allowed reports whether addr may be dialed: it is listed, or public.
func (g Guard) Allowed(addr netip.Addr) bool {
	addr = addr.Unmap()
	return g.Listed(addr) || addr.IsValid() &&
		!addr.IsUnspecified() &&
		!addr.IsLoopback() &&
		!addr.IsPrivate() &&
		!addr.IsLinkLocalUnicast() &&
		!addr.IsLinkLocalMulticast() &&
		!addr.IsInterfaceLocalMulticast() &&
		!addr.IsMulticast() &&
		!shared.Contains(addr)
}

// URLProblem is what is wrong with an address a person entered. A caller
// that shows it to them chooses the words.
type URLProblem string

// The problems CheckURL finds.
const (
	// NotHTTP: not an http or https URL with a host.
	NotHTTP URLProblem = "is not an http or https URL"
	// HasUserinfo: a username or password is in the address.
	HasUserinfo URLProblem = "contains a username or password"
	// HasFragment: the address has a part after #.
	HasFragment URLProblem = "contains a fragment"
)

func (p URLProblem) Error() string { return "netguard: the address " + string(p) }

// CheckURL reports whether address is one a person may enter: an http or
// https URL with a host and no credentials in it. What is wrong with one
// that is not is a URLProblem. It does not resolve the name; the client
// checks what it dials.
func CheckURL(address string) (*url.URL, error) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, NotHTTP
	}
	if u.User != nil {
		return nil, HasUserinfo
	}
	if u.Fragment != "" {
		return nil, HasFragment
	}
	return u, nil
}

// control runs on each connection just before it is made, with the address
// the name resolved to.
func (g Guard) control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("netguard: %w", err)
	}
	if !g.Allowed(ap.Addr()) {
		return ErrRefused
	}
	return nil
}

// Transport returns an HTTP transport that dials only allowed addresses.
func (g Guard) Transport() *http.Transport {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: g.control}
	header := g.HeaderTimeout
	if header <= 0 {
		header = DefaultHeaderTimeout
	}
	return &http.Transport{
		// No proxy: the check is on the address dialed, and with a proxy
		// that would be the proxy's.
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: header,
	}
}

// Client returns an HTTP client that dials only allowed addresses and does
// not follow redirects: a redirect is returned to the caller as the answer.
func (g Guard) Client() *http.Client {
	return &http.Client{
		Transport: g.Transport(),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
