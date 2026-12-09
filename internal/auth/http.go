package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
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

	// maxFormBytes bounds a form body read to find the CSRF token.
	maxFormBytes = 1 << 20
)

type ctxKey struct{}

// identity is what a request carries once it has been authenticated.
type identity struct {
	user    User
	session *Session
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

// Middleware authenticates each request. It runs for every route:
//
//   - A valid session cookie puts the user in the request's context.
//   - A request that changes state and has a session must carry the
//     session's CSRF token, or it is refused.
//   - A user who must change their password can reach nothing but the
//     password page, sign-out, and static files.
//
// It does not require a user; RequireUser and RequireAdmin do.
func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

func allowedBeforePasswordChange(path string) bool {
	return path == PasswordPath || path == "/logout" || strings.HasPrefix(path, "/static/") ||
		path == "/healthz" || path == "/readyz"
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

// RequireUser lets a request through only when someone is signed in. Anyone
// else is sent to the sign-in page.
func RequireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := UserFrom(r.Context()); !ok {
			redirect(w, r, LoginURL(r))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireAdmin lets a request through only for a signed-in administrator.
// Someone who is not signed in is sent to the sign-in page; a signed-in user
// who is not an administrator is refused.
func RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := UserFrom(r.Context())
		if !ok {
			redirect(w, r, LoginURL(r))
			return
		}
		if !user.Admin() {
			http.Error(w, "This page is for administrators.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
