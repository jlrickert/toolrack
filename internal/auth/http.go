package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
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
	LoginPath = "/login"

	// TokenPathPrefix is the one part of the server an access token works
	// in. Everywhere else a request that presents one is refused, so a route
	// has to be put here on purpose before a script or an agent can reach it.
	TokenPathPrefix = "/api/"

	// maxFormBytes bounds a form body read to find the CSRF token.
	maxFormBytes = 1 << 20
)

type ctxKey struct{}

// identity is what a request carries once it has been authenticated.
type identity struct {
	user    User
	session *Session
	token   *Token
	cli     *CLISession
}

// WithUser returns a context that carries user as the signed-in user, with
// no session behind it. Tests and code that acts for a user without a
// browser use it.
func WithUser(ctx context.Context, user User) context.Context {
	return context.WithValue(ctx, ctxKey{}, identity{user: user})
}

// UserFrom returns the signed-in user for a request's context.
func UserFrom(ctx context.Context) (User, bool) {
	id, ok := ctx.Value(ctxKey{}).(identity)
	return id.user, ok
}

// SessionFrom returns the browser session behind a request, when there is
// one.
func SessionFrom(ctx context.Context) (Session, bool) {
	id, ok := ctx.Value(ctxKey{}).(identity)
	if !ok || id.session == nil {
		return Session{}, false
	}
	return *id.session, true
}

// TokenFrom returns the access token behind a request, when it was
// authenticated by one and not by a browser session.
func TokenFrom(ctx context.Context) (Token, bool) {
	id, ok := ctx.Value(ctxKey{}).(identity)
	if !ok || id.token == nil {
		return Token{}, false
	}
	return *id.token, true
}

// CLISessionFrom returns the CLI sign-in behind a request, when it was
// authenticated by one.
func CLISessionFrom(ctx context.Context) (CLISession, bool) {
	id, ok := ctx.Value(ctxKey{}).(identity)
	if !ok || id.cli == nil {
		return CLISession{}, false
	}
	return *id.cli, true
}

// ByCredential reports whether a request was authenticated by something a
// program holds, an access token or a CLI sign-in, and not by a browser
// session.
func ByCredential(ctx context.Context) bool {
	id, ok := ctx.Value(ctxKey{}).(identity)
	return ok && (id.token != nil || id.cli != nil)
}

// CSRFToken returns the token a page must send back with a request that
// changes state, or "" when the request has no session.
func CSRFToken(ctx context.Context) string {
	sess, _ := SessionFrom(ctx)
	return sess.CSRFToken
}

// name returns the cookie's name. Over https the __Host- prefix makes the
// browser refuse a cookie set by another host on the same domain.
func (s *Service) name() string {
	if s.secure {
		return "__Host-" + cookieName
	}
	return cookieName
}

// Secure reports whether cookies are marked Secure: true when the base URL
// is https.
func (s *Service) Secure() bool { return s.secure }

// SetSessionCookie gives the browser a session opened by Login or
// OpenSession.
func (s *Service) SetSessionCookie(w http.ResponseWriter, value string) {
	// Secure follows the base URL: plain http on loopback is a supported setup.
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // see above
		Name:     s.name(),
		Value:    value,
		Path:     "/",
		MaxAge:   int(sessionLifetime.Seconds()),
		HttpOnly: true,
		Secure:   s.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearSessionCookie removes the session cookie from the browser.
func (s *Service) ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // matches SetSessionCookie
		Name:     s.name(),
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.secure,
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
func (s *Service) ClientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if peer, err := netip.ParseAddr(host); err != nil || !s.trustedProxy(peer) {
		return host
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		if !s.trustedProxy(hop) {
			return hop.Unmap().String()
		}
	}
	return host
}

// trustedProxy reports whether addr is one of the configured proxies.
func (s *Service) trustedProxy(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, p := range s.trusted {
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
func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if plain := bearer(r); plain != "" {
			if !acceptsToken(r.URL.Path) {
				http.Error(w, tokenRefused, http.StatusForbidden)
				return
			}
			var who identity
			var err error
			if strings.HasPrefix(plain, CLISecretPrefix) {
				var c CLISession
				c, who.user, err = s.authenticateCLISession(r.Context(), plain)
				who.cli = &c
			} else {
				var tok Token
				tok, who.user, err = s.authenticateToken(r.Context(), plain)
				who.token = &tok
			}
			if errors.Is(err, ErrInvalidToken) {
				w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
				http.Error(w, string(ErrInvalidToken), http.StatusUnauthorized)
				return
			}
			if err != nil {
				s.log.Error("load token", "error", err)
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
			// No CSRF check: a browser never attaches this header by itself.
			ctx := context.WithValue(r.Context(), ctxKey{}, who)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		cookie, err := r.Cookie(s.name())
		if err != nil {
			next.ServeHTTP(w, r)
			return
		}
		sess, user, err := s.session(r.Context(), cookie.Value)
		if errors.Is(err, ErrNotFound) {
			// Expired, ended elsewhere, or never ours: drop it.
			s.ClearSessionCookie(w)
			next.ServeHTTP(w, r)
			return
		}
		if err != nil {
			s.log.Error("load session", "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}

		if !safeMethod(r.Method) {
			token := r.Header.Get(CSRFHeader)
			if token == "" {
				r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
				token = r.PostFormValue(CSRFField)
			}
			if subtle.ConstantTimeCompare([]byte(token), []byte(sess.CSRFToken)) != 1 {
				s.log.Warn("request refused: missing or wrong CSRF token", "path", r.URL.Path, "user", user.Username)
				http.Error(w, "This request did not come from a toolrack page. Reload the page and try again.", http.StatusForbidden)
				return
			}
		}

		if user.MustChangePassword && !allowedBeforePasswordChange(r.URL.Path) {
			if safeMethod(r.Method) {
				redirect(w, r, PasswordPath)
			} else {
				http.Error(w, "Choose a new password first.", http.StatusForbidden)
			}
			return
		}

		ctx := context.WithValue(r.Context(), ctxKey{}, identity{user: user, session: &sess})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// acceptsToken reports whether a request for p may present an access token.
// The path is cleaned first, so "/api/../admin" is judged as "/admin".
func acceptsToken(p string) bool {
	return strings.HasPrefix(path.Clean("/"+p)+"/", TokenPathPrefix)
}

func allowedBeforePasswordChange(path string) bool {
	// The provider's round trip is allowed so that signing in again, as
	// oneself or as someone else, still works from such a browser.
	return path == PasswordPath || path == "/logout" || strings.HasPrefix(path, "/static/") ||
		path == "/healthz" || path == "/readyz" || path == OIDCLoginPath || path == OIDCCallbackPath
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
		if _, ok := UserFrom(r.Context()); !ok {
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
		if _, ok := UserFrom(r.Context()); !ok {
			unauthorized(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireSession lets a request through only for a person signed in with a
// browser. An access token is refused, under TokenPathPrefix too: what sits
// behind this (a person's password, their tokens, approving a CLI sign-in)
// must not be reachable with a credential a script or an agent holds.
func RequireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ByCredential(r.Context()) {
			http.Error(w, tokenRefused, http.StatusForbidden)
			return
		}
		if _, ok := UserFrom(r.Context()); !ok {
			toLogin(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireAdmin lets a request through only for an administrator signed in
// with a browser. An access token never administers, whoever owns it.
// Someone who is not signed in is sent to the sign-in page; a signed-in user
// who is not an administrator is refused.
func RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ByCredential(r.Context()) {
			http.Error(w, tokenRefused, http.StatusForbidden)
			return
		}
		user, ok := UserFrom(r.Context())
		if !ok {
			toLogin(w, r)
			return
		}
		if !user.Admin() {
			http.Error(w, "This page is for administrators.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
