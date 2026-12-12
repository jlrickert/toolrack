package ui

import (
	"errors"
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
	h.setRoundTripCookie(w, oidcCookie, value, maxAge)
}

// signUpCookie holds the value that ties a person seen for the first time
// to the browser that signed in at the provider, until they have chosen a
// username.
const signUpCookie = "toolrack_signup"

// setRoundTripCookie sets a cookie that lives for one sign-in through the
// provider and is sent only to its addresses.
func (h *handler) setRoundTripCookie(w http.ResponseWriter, name, value string, maxAge int) {
	// Secure follows the base URL, like the session cookie. Lax, because
	// the provider sends the browser back with a cross-site navigation.
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // see above
		Name:     name,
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
	done, err := h.core.FinishProviderSignIn(r.Context(), actor(r), q.Get("state"), q.Get("code"), browser)
	if err != nil {
		h.loginProblem(w, r, err, http.StatusUnauthorized)
		return
	}
	if done.SignUp != "" {
		// Seen for the first time: nothing is made for them until they
		// have chosen a username.
		h.setRoundTripCookie(w, signUpCookie, done.SignUp, oidcCookieAge)
		seeOther(w, r, core.ProviderUsernamePath)
		return
	}
	h.opts.Guard.SetSessionCookie(w, done.Session)
	seeOther(w, r, done.Next)
}

// usernameData is the page a person chooses their username on.
type usernameData struct {
	Username string
}

// signUp is the value that names the person choosing, from their cookie.
func signUp(r *http.Request) string {
	if c, err := r.Cookie(signUpCookie); err == nil {
		return c.Value
	}
	return ""
}

// renderUsername shows the page a username is chosen on. problem is why
// the last one was refused.
func (h *handler) renderUsername(w http.ResponseWriter, r *http.Request, username, problem string, code int) {
	v := h.view(r, "Choose your username")
	v.Error = problem
	showCode(h, w, h.t.username, v, usernameData{Username: username}, code)
}

// serveUsername asks a person seen for the first time for a username,
// starting from the provider's.
func (h *handler) serveUsername(w http.ResponseWriter, r *http.Request) {
	suggested, err := h.core.SignUp(r.Context(), signUp(r))
	if err != nil {
		h.setRoundTripCookie(w, signUpCookie, "", -1)
		h.loginProblem(w, r, err, http.StatusUnauthorized)
		return
	}
	h.renderUsername(w, r, suggested, "", http.StatusOK)
}

// postUsername makes the person's account under the username they chose,
// and signs them in.
func (h *handler) postUsername(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	username := r.PostFormValue("username")
	session, next, err := h.core.ChooseUsername(r.Context(), actor(r), signUp(r), username)
	switch {
	case errors.Is(err, core.ErrUsernameTaken), errors.Is(err, core.ErrInvalidUsername):
		// Theirs to put right: what they typed stays, and so does their
		// turn to choose.
		h.renderUsername(w, r, username, core.UserText(err), http.StatusUnprocessableEntity)
		return
	case err != nil:
		h.setRoundTripCookie(w, signUpCookie, "", -1)
		h.loginProblem(w, r, err, http.StatusUnauthorized)
		return
	}
	h.setRoundTripCookie(w, signUpCookie, "", -1)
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
