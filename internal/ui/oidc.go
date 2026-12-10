package ui

import (
	"net/http"
	"net/url"

	"github.com/jlrickert/toolrack/internal/core"
)

// oidcCookie holds the value that ties a sign-in through the provider to
// the browser that started it. It lives only for the round trip, and is
// sent only to the two addresses that need it.
const (
	oidcCookie     = "toolrack_oidc"
	oidcCookiePath = "/auth/oidc"
	oidcCookieAge  = 600
)

func (h *handler) setOIDCCookie(w http.ResponseWriter, value string, maxAge int) {
	// Secure follows the base URL, like the session cookie. Lax, because
	// the provider sends the browser back with a cross-site navigation.
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // see above
		Name:     oidcCookie,
		Value:    value,
		Path:     oidcCookiePath,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.opts.Guard.Secure(),
		SameSite: http.SameSiteLaxMode,
	})
}

// loginProblem shows the sign-in page with why the provider sign-in failed.
func (h *handler) loginProblem(w http.ResponseWriter, r *http.Request, err error, code int) {
	text := core.UserText(err)
	if text == "" {
		h.fail(w, "sign-in through the provider failed", err)
		return
	}
	h.renderLogin(w, r, loginData{Next: "/"}, text, code)
}

// serveOIDCLogin sends the browser to the provider.
func (h *handler) serveOIDCLogin(w http.ResponseWriter, r *http.Request) {
	next := core.SafeNext(r.URL.Query().Get("next"))
	if signedIn(r) {
		seeOther(w, r, next)
		return
	}
	to, browser, err := h.core.BeginProviderSignIn(r.Context(), next)
	if err != nil {
		h.loginProblem(w, r, err, http.StatusServiceUnavailable)
		return
	}
	h.setOIDCCookie(w, browser, oidcCookieAge)
	// To the provider's own address, from its discovery document.
	http.Redirect(w, r, to, http.StatusSeeOther) //nolint:gosec // see above
}

// serveOIDCCallback finishes a sign-in the provider sent back.
func (h *handler) serveOIDCCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var browser string
	if c, err := r.Cookie(oidcCookie); err == nil {
		browser = c.Value
	}
	h.setOIDCCookie(w, "", -1)
	if q.Get("error") != "" {
		// The provider refused, or the person cancelled there. What it says
		// about why is its text, not ours, and stays in the log.
		h.log.Warn("the provider returned an error", "error", q.Get("error"), "description", q.Get("error_description"))
		h.loginProblem(w, r, core.ErrProviderFailed, http.StatusUnauthorized)
		return
	}
	session, next, err := h.core.FinishProviderSignIn(r.Context(), actor(r), q.Get("state"), q.Get("code"), browser)
	if err != nil {
		h.loginProblem(w, r, err, http.StatusUnauthorized)
		return
	}
	h.opts.Guard.SetSessionCookie(w, session)
	seeOther(w, r, next)
}

// oidcLoginURL is the sign-in page's link to the provider.
func oidcLoginURL(next string) string {
	if next == "" || next == "/" {
		return core.ProviderLoginPath
	}
	return core.ProviderLoginPath + "?next=" + url.QueryEscape(next)
}
