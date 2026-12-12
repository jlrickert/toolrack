package ui

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
)

// Signing in with a password and signing out. oidc.go holds sign-in through
// a provider.

// mountSignIn registers the routes that answer someone who is not signed in.
func (h *handler) mountSignIn(r chi.Router) {
	r.Get(core.LoginPath, h.serveLogin)
	r.Post(core.LoginPath, h.postLogin)
	r.Post("/logout", h.postLogout)
	if h.hasProvider() {
		r.Get(core.ProviderLoginPath, h.serveOIDCLogin)
		r.Get(core.ProviderCallbackPath, h.serveOIDCCallback)
		r.Get(core.ProviderUsernamePath, h.serveUsername)
		r.Post(core.ProviderUsernamePath, h.postUsername)
	}
}

type loginData struct {
	Next, Username string
	// OIDCURL and OIDCLabel are the link to the provider, when there is one.
	OIDCURL, OIDCLabel string
}

// renderLogin shows the sign-in page, with the provider's button when
// sign-in through a provider is on. problem is why a sign-in was refused,
// and code the status that goes with it.
func (h *handler) renderLogin(w http.ResponseWriter, r *http.Request, data loginData, problem string, code int) {
	v := h.view(r, "Sign in")
	v.Error = problem
	if h.hasProvider() {
		data.OIDCURL, data.OIDCLabel = oidcLoginURL(data.Next), h.opts.OIDCLabel
	}
	showCode(h, w, h.t.login, v, data, code)
}

func (h *handler) serveLogin(w http.ResponseWriter, r *http.Request) {
	next := core.SafeNext(r.URL.Query().Get("next"))
	if signedIn(r) {
		seeOther(w, r, next)
		return
	}
	h.renderLogin(w, r, loginData{Next: next}, "", http.StatusOK)
}

func (h *handler) postLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	username := r.PostFormValue("username")
	next := core.SafeNext(r.PostFormValue("next"))

	// A browser that was already signed in gets a new session, not a second one.
	value, err := h.core.SignIn(r.Context(), actor(r), username, r.PostFormValue("password"), h.opts.Guard.ClientAddr(r))
	if text := core.UserText(err); text != "" {
		code := http.StatusUnauthorized
		if errors.Is(err, core.ErrThrottled) {
			code = http.StatusTooManyRequests
		}
		h.renderLogin(w, r, loginData{Next: next, Username: username}, text, code)
		return
	}
	if err != nil {
		h.fail(w, "sign-in failed", err)
		return
	}
	h.opts.Guard.SetSessionCookie(w, value)
	seeOther(w, r, next)
}

type signedOutData struct {
	// ProviderLogout is where the person can end their session at the
	// provider, when they signed in through it.
	ProviderLogout string
}

func (h *handler) postLogout(w http.ResponseWriter, r *http.Request) {
	out, err := h.core.SignOut(r.Context(), actor(r))
	if err != nil {
		h.fail(w, "sign-out failed", err)
		return
	}
	h.opts.Guard.ClearSessionCookie(w)
	if out.ProviderSignOut == "" {
		seeOther(w, r, core.LoginPath)
		return
	}
	// The provider's own session is offered as a link on a page of ours,
	// not as a redirect: this response answers a form post, and the
	// Content-Security-Policy keeps a form from ending up on another site.
	v := h.view(r, "Signed out")
	v.User, v.CSRF = nil, ""
	show(h, w, h.t.signedOut, v, signedOutData{ProviderLogout: out.ProviderSignOut})
}
