// Package httpauth is how a request over HTTP becomes an actor: the session
// cookie, the bearer credential, the check against cross-site forgery, and
// the guards a route is put behind. It is adapter code, shared by the web
// pages and the API. Who an actor is and what they may do is the core's to
// say; this package only carries the question there and the answer back.
package httpauth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"

	"github.com/jlrickert/toolrack/internal/core"
)

const (
	cookieName = "toolrack_session"
	// CSRFHeader and CSRFField carry a session's CSRF token on a request
	// that changes state: the header from scripts, the field from forms.
	CSRFHeader = "X-CSRF-Token"
	CSRFField  = "csrf"

	// PasswordPath is where a user who must change their password is sent.
	PasswordPath = "/account/password"
	// LoginPath is the sign-in page.
	LoginPath = core.LoginPath

	// TokenPathPrefix is the one part of the server an access token or a
	// CLI sign-in works in. Everywhere else a request that presents one is
	// refused: the rest of the server is pages, made for a browser.
	TokenPathPrefix = "/api/"

	// maxFormBytes bounds a form body read to find the CSRF token.
	maxFormBytes = 1 << 20
)

// Options configures a Guard.
type Options struct {
	// BaseURL is the address people reach toolrack at. An https address
	// makes cookies Secure and host-bound.
	BaseURL string
	// TrustedProxies are the reverse proxies whose X-Forwarded-For header
	// ClientAddr believes. Empty means none: the client is whoever opened
	// the connection.
	TrustedProxies []netip.Prefix
	// Logger receives refused requests. Nil discards them.
	Logger *slog.Logger
}

// Guard authenticates requests against a core.
type Guard struct {
	core    *core.Service
	log     *slog.Logger
	secure  bool
	trusted []netip.Prefix
}

// New returns a Guard for a core.
func New(c *core.Service, opts Options) (*Guard, error) {
	g := &Guard{core: c, log: opts.Logger, trusted: opts.TrustedProxies}
	if g.log == nil {
		g.log = slog.New(slog.DiscardHandler)
	}
	if opts.BaseURL != "" {
		u, err := url.Parse(opts.BaseURL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, fmt.Errorf("httpauth: base URL %q is not an http or https URL", opts.BaseURL)
		}
		g.secure = u.Scheme == "https"
	}
	return g, nil
}

type ctxKey struct{}

// WithActor returns a context that carries an actor, as the middleware
// leaves it for a signed-in request.
func WithActor(ctx context.Context, a core.Actor) context.Context {
	return context.WithValue(ctx, ctxKey{}, a)
}

// WithPerson returns a context that carries a person signed in with a
// browser, with no session behind it. Tests use it.
func WithPerson(ctx context.Context, p core.Person) context.Context {
	return WithActor(ctx, core.Actor{Person: p, Via: core.ViaSession})
}

// ActorFrom returns who a request is from. It is false, and the actor
// empty, for a request nobody is signed in on.
func ActorFrom(ctx context.Context) (core.Actor, bool) {
	a, ok := ctx.Value(ctxKey{}).(core.Actor)
	return a, ok && a.SignedIn()
}

// CSRFToken returns the token a page must send back with a request that
// changes state, or "" when the request has no session.
func CSRFToken(ctx context.Context) string {
	if a, ok := ActorFrom(ctx); ok && a.Session != nil {
		return a.Session.CSRFToken
	}
	return ""
}

// name returns the cookie's name. Over https the __Host- prefix makes the
// browser refuse a cookie set by another host on the same domain.
func (g *Guard) name() string {
	if g.secure {
		return "__Host-" + cookieName
	}
	return cookieName
}

// Secure reports whether cookies are marked Secure: true when the base URL
// is https.
func (g *Guard) Secure() bool { return g.secure }

// SetSessionCookie gives the browser a session opened by Login or
// OpenSession.
func (g *Guard) SetSessionCookie(w http.ResponseWriter, value string) {
	// Secure follows the base URL: plain http on loopback is a supported setup.
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // see above
		Name:     g.name(),
		Value:    value,
		Path:     "/",
		MaxAge:   int(core.SessionLifetime.Seconds()),
		HttpOnly: true,
		Secure:   g.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearSessionCookie removes the session cookie from the browser.
func (g *Guard) ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // matches SetSessionCookie
		Name:     g.name(),
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   g.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// ClientAddr returns the client's address without the port, for throttling.
//
// It is the address of the connection, unless that is a trusted proxy. A
// trusted proxy's X-Forwarded-For header is then read from the right, past
// any further trusted proxies, to the first address that is not one: the
// client as the outermost trusted proxy saw it. Anything left of that came
// from the client and is not believed. A header from a connection that is
// not a trusted proxy is ignored, since any client can send one.
func (g *Guard) ClientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if peer, err := netip.ParseAddr(host); err != nil || !g.trustedProxy(peer) {
		return host
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		if !g.trustedProxy(hop) {
			return hop.Unmap().String()
		}
	}
	return host
}

// trustedProxy reports whether addr is one of the configured proxies.
func (g *Guard) trustedProxy(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, p := range g.trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// safeMethod reports whether a request method must not change state.
func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// bearer returns the token from an Authorization header, or "".
func bearer(r *http.Request) string {
	const scheme = "bearer "
	h := r.Header.Get("Authorization")
	if len(h) <= len(scheme) || !strings.EqualFold(h[:len(scheme)], scheme) {
		return ""
	}
	return strings.TrimSpace(h[len(scheme):])
}

// Middleware authenticates each request. It runs for every route:
//
//   - An access token or a CLI sign-in's secret (told apart by prefix) in
//     the Authorization header is refused outside
//     TokenPathPrefix, valid or not. Inside, it puts its owner in the
//     request's context. A token that is not valid is refused outright; the
//     request does not fall back to a cookie or to being anonymous.
//   - A valid session cookie puts the user in the request's context.
//   - A request that changes state and has a session must carry the
//     session's CSRF token, or it is refused.
//   - A user who must change their password can reach nothing but the
//     password page, sign-out, and static files.
//
// It does not require a user; RequireUser and RequireAdmin do.
func (g *Guard) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if plain := bearer(r); plain != "" {
			if !acceptsToken(r.URL.Path) {
				http.Error(w, tokenRefused, http.StatusForbidden)
				return
			}
			who, err := g.core.Authenticate(r.Context(), plain)
			if errors.Is(err, core.ErrInvalidCredential) {
				// In the words the REST API fails in, so a program reads
				// one kind of answer.
				w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "not_signed_in", "message": invalidCredential})
				return
			}
			if err != nil {
				g.log.Error("load token", "error", err)
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
			// No CSRF check: a browser never attaches this header by itself.
			next.ServeHTTP(w, r.WithContext(WithActor(r.Context(), who)))
			return
		}

		cookie, err := r.Cookie(g.name())
		if err != nil {
			next.ServeHTTP(w, r)
			return
		}
		who, err := g.core.Browser(r.Context(), cookie.Value)
		if errors.Is(err, core.ErrNotFound) {
			// Expired, ended elsewhere, or never ours: drop it.
			g.ClearSessionCookie(w)
			next.ServeHTTP(w, r)
			return
		}
		if err != nil {
			g.log.Error("load session", "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}

		if !safeMethod(r.Method) {
			token := r.Header.Get(CSRFHeader)
			if token == "" {
				r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
				token = r.PostFormValue(CSRFField)
			}
			if subtle.ConstantTimeCompare([]byte(token), []byte(who.Session.CSRFToken)) != 1 {
				g.log.Warn("request refused: missing or wrong CSRF token", "path", r.URL.Path, "user", who.Person.Username)
				http.Error(w, "This request did not come from a toolrack page. Reload the page and try again.", http.StatusForbidden)
				return
			}
		}

		if who.Person.MustChangePassword && !allowedBeforePasswordChange(r.URL.Path) {
			if safeMethod(r.Method) {
				redirect(w, r, PasswordPath)
			} else {
				http.Error(w, "Choose a new password first.", http.StatusForbidden)
			}
			return
		}

		next.ServeHTTP(w, r.WithContext(WithActor(r.Context(), who)))
	})
}

// invalidCredential is what a request with a credential that is not valid
// is told.
const invalidCredential = "The access token or sign-in is not valid."

// acceptsToken reports whether a request for p may present an access token.
// The path is cleaned first, so "/api/../admin" is judged as "/admin".
func acceptsToken(p string) bool {
	return strings.HasPrefix(path.Clean("/"+p)+"/", TokenPathPrefix)
}

func allowedBeforePasswordChange(path string) bool {
	// The provider's round trip is allowed so that signing in again, as
	// oneself or as someone else, still works from such a browser.
	return path == PasswordPath || path == "/logout" || strings.HasPrefix(path, "/static/") ||
		path == "/healthz" || path == "/readyz" || path == core.ProviderLoginPath || path == core.ProviderCallbackPath ||
		path == core.ProviderUsernamePath
}

// redirect sends the browser to path. An htmx request cannot follow an
// ordinary redirect into a full page, so it gets the htmx header instead.
func redirect(w http.ResponseWriter, r *http.Request, path string) {
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", path)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	http.Redirect(w, r, path, http.StatusSeeOther) //nolint:gosec // callers pass a constant path or LoginURL, which goes through SafeNext
}

// LoginURL returns the sign-in page's address, set to come back to the
// request's own address afterwards.
func LoginURL(r *http.Request) string {
	next := r.URL.RequestURI()
	if !safeMethod(r.Method) || r.Header.Get("HX-Request") != "" {
		// Coming back to a form post or a page fragment would not show a page.
		next = ""
	}
	if SafeNext(next) == "/" {
		return LoginPath
	}
	return LoginPath + "?next=" + url.QueryEscape(next)
}

// SafeNext returns next when it is a path on this server, and "/"
// otherwise.
func SafeNext(next string) string { return core.SafeNext(next) }

// wantsPage reports whether a request that is not signed in should be sent
// to the sign-in page. A client that asks for JSON is a program, and gets a
// status code it can act on.
func wantsPage(r *http.Request) bool {
	accept := r.Header.Get("Accept")
	return strings.Contains(accept, "text/html") || !strings.Contains(accept, "application/json")
}

// toLogin answers a request that needs someone to sign in first.
func toLogin(w http.ResponseWriter, r *http.Request) {
	if !wantsPage(r) {
		unauthorized(w)
		return
	}
	redirect(w, r, LoginURL(r))
}

// unauthorized answers a program that is not signed in.
func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "Sign in first: this needs an access token, the CLI's sign-in, or a browser session.", http.StatusUnauthorized)
}

// tokenRefused is what a request authenticated by an access token is told
// where only a browser session will do.
const tokenRefused = "An access token or the CLI's sign-in cannot be used here. Sign in with a browser."

// RequireUser lets a request through only when someone is signed in: by a
// browser session, or under TokenPathPrefix by an access token. A browser
// that is not is sent to the sign-in page; any other client gets 401.
func RequireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := ActorFrom(r.Context()); !ok {
			toLogin(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireUserNoRedirect is RequireUser for an endpoint only programs use,
// such as the one agents call. Whatever the request says it accepts, a
// caller that is not signed in gets 401 and is never sent to the sign-in
// page, which a program cannot use.
func RequireUserNoRedirect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := ActorFrom(r.Context()); !ok {
			unauthorized(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireSession lets a request through only for a person signed in with a
// browser, and sends anyone else to sign in. It is what a page sits behind:
// a page is made for a browser. It does not say what the person may do
// there; the core does, for a page as for the API.
func RequireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who, ok := ActorFrom(r.Context())
		if who.ByCredential() {
			http.Error(w, tokenRefused, http.StatusForbidden)
			return
		}
		if !ok {
			toLogin(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireAdmin lets a request through only for an administrator signed in
// with a browser: what a page under /admin sits behind. Someone who is not
// signed in is sent to the sign-in page; a signed-in user who is not an
// administrator is refused. The core checks again on every call a page
// makes.
func RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who, ok := ActorFrom(r.Context())
		if who.ByCredential() {
			http.Error(w, tokenRefused, http.StatusForbidden)
			return
		}
		if !ok {
			toLogin(w, r)
			return
		}
		if !who.Person.Admin() {
			http.Error(w, "This page is for administrators.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
