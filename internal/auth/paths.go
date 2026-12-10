package auth

import (
	"net/url"
	"strings"
)

// LoginPath is the sign-in page. A sign-in through a provider comes back
// to it when it fails, and nothing is sent to it after signing in.
const LoginPath = "/login"

// SafeNext returns next when it is a path on this server, and "/"
// otherwise. It keeps the address a person is sent to after signing in from
// pointing at another site.
func SafeNext(next string) string {
	if next == "" || next[0] != '/' || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n") {
		return "/"
	}
	if u, err := url.Parse(next); err != nil || u.Host != "" || u.Scheme != "" {
		return "/"
	}
	if strings.HasPrefix(next, LoginPath) {
		return "/"
	}
	return next
}
