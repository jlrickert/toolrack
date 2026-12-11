package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/httpauth"
)

// Paths of the API a signed-in CLI uses.
const (
	// WhoamiPath says who a request's credential belongs to.
	WhoamiPath = "/api/v1/whoami"
	// CredentialPath is the credential a request presents: an access token
	// or the CLI's sign-in. DELETE ends it.
	CredentialPath = "/api/v1/credential" //nolint:gosec // an address, not a credential
	// DeviceAuthorizationPath starts a CLI sign-in, and DeviceTokenPath is
	// where the CLI polls for its outcome. Both follow RFC 8628.
	DeviceAuthorizationPath = "/oauth/device_authorization"
	DeviceTokenPath         = "/oauth/token" //nolint:gosec // an address, not a credential
	// DevicePath is the page where a person approves a CLI sign-in.
	DevicePath = "/device"
	// DeviceCheckPath is where that page posts the code a person typed.
	// The code is never part of an address.
	DeviceCheckPath = DevicePath + "/check"

	// DeviceGrantType is the grant_type the CLI polls with.
	DeviceGrantType = "urn:ietf:params:oauth:grant-type:device_code"
)

// Capabilities a server with accounts offers.
const (
	// CapDeviceLogin: `toolrack login` can sign in through the browser.
	CapDeviceLogin = "device-login"
	// CapTokens: requests can carry an access token, and WhoamiPath and
	// CredentialPath exist.
	CapTokens = "tokens"
	// CapOIDCLogin: people can sign in through an OpenID Connect provider.
	// A server lists it only when that is configured.
	CapOIDCLogin = "oidc-login"
)

// maxFormBytes bounds a posted form.
const maxFormBytes = 1 << 16

// Whoami is who a credential belongs to.
type Whoami struct {
	Username string `json:"username"`
	Name     string `json:"name"`
	// Admin reports whether the user is an administrator. An access token
	// cannot administer even when its owner can.
	Admin bool `json:"admin"`
	// Manage reports whether the credential may change what a namespace
	// holds: true for the CLI's sign-in and a browser session, and for an
	// access token made to.
	Manage bool `json:"manage"`
	// Credential describes the credential the request presented: an access
	// token or the CLI's sign-in. It is absent for a browser session.
	Credential *WhoamiCredential `json:"credential,omitempty"`
}

// What a WhoamiCredential's Kind says the credential is.
const (
	// KindCLI is the sign-in `toolrack login` makes.
	KindCLI = "cli"
	// KindPersonal is an access token a person made on their account page.
	KindPersonal = "personal"
)

// WhoamiCredential describes a credential without revealing it.
type WhoamiCredential struct {
	Name string `json:"name"`
	// Kind is KindCLI or KindPersonal.
	Kind   string `json:"kind"`
	Prefix string `json:"prefix"`
	// Rack is the rack an access token was made for, as @namespace/rack:
	// the one an agent holding it is served. A CLI sign-in has none of its
	// own.
	Rack string `json:"rack,omitempty"`
}

// DeviceAuthorization is the answer to starting a CLI sign-in (RFC 8628,
// section 3.2).
type DeviceAuthorization struct {
	DeviceCode string `json:"device_code"`
	UserCode   string `json:"user_code"`
	// VerificationURI is the page where the person types the user code.
	// There is no address with the code in it (RFC 8628's optional
	// verification_uri_complete): an address is logged, kept in a
	// browser's history, and can be sent to someone else.
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

// DeviceToken is the answer to a poll: a token, or an error code.
type DeviceToken struct {
	AccessToken string `json:"access_token,omitempty"`
	TokenType   string `json:"token_type,omitempty"`
	Error       string `json:"error,omitempty"`
	Description string `json:"error_description,omitempty"`
	// Whoami is who the sign-in acts as, sent with the token so the CLI
	// asks nothing more to finish signing in.
	Whoami *Whoami `json:"whoami,omitempty"`
}

// AccountOptions configures the account API.
type AccountOptions struct {
	Core *core.Service
	// Guard tells a client's address, which sign-ins are counted under.
	Guard *httpauth.Guard
	// BaseURL is the address people reach the server at. Empty means the
	// address each request came to.
	BaseURL string
	Logger  *slog.Logger
}

// actor returns who a request is from, as every call on the core wants it.
func actor(r *http.Request) core.Actor {
	a, _ := httpauth.ActorFrom(r.Context())
	return a
}

// whoamiOf describes an actor to the program that presented its credential.
func whoamiOf(a core.Actor) Whoami {
	who := Whoami{Username: a.Person.Username, Name: a.Person.Name(), Admin: a.Person.Admin(), Manage: a.May(core.Manage)}
	if a.Token != nil {
		who.Credential = &WhoamiCredential{Name: a.Token.Name, Kind: KindPersonal, Prefix: a.Token.Prefix, Rack: rackAddress(*a.Token)}
	}
	if a.CLI != nil {
		who.Credential = &WhoamiCredential{Name: a.CLI.Name, Kind: KindCLI, Prefix: a.CLI.Prefix}
	}
	return who
}

// MountAccount returns a function that registers the API a signed-in CLI
// uses, and the endpoints it signs in through.
func MountAccount(opts AccountOptions) func(chi.Router) {
	log := opts.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	oauthError := func(w http.ResponseWriter, code int, name, description string) {
		writeJSON(w, code, DeviceToken{Error: name, Description: description})
	}

	return func(r chi.Router) {
		r.With(httpauth.RequireUser).Get(WhoamiPath, func(w http.ResponseWriter, req *http.Request) {
			writeJSON(w, http.StatusOK, whoamiOf(actor(req)))
		})

		// Ends the credential the request presents, an access token or
		// the CLI's sign-in: what `toolrack logout` calls. A credential
		// can end itself and nothing else.
		r.With(httpauth.RequireUser).Delete(CredentialPath, func(w http.ResponseWriter, req *http.Request) {
			err := opts.Core.EndCredential(req.Context(), actor(req))
			if text := core.UserText(err); text != "" {
				http.Error(w, text, http.StatusBadRequest)
				return
			}
			if err != nil {
				log.Error("revoke token", "error", err)
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})

		r.Post(DeviceAuthorizationPath, func(w http.ResponseWriter, req *http.Request) {
			req.Body = http.MaxBytesReader(w, req.Body, maxFormBytes)
			start, err := opts.Core.StartCLISignIn(req.Context(), req.PostFormValue("client_name"), opts.Guard.ClientAddr(req))
			if errors.Is(err, core.ErrSignInBusy) || errors.Is(err, core.ErrThrottled) {
				oauthError(w, http.StatusTooManyRequests, "temporarily_unavailable", err.Error())
				return
			}
			if err != nil {
				log.Error("start CLI sign-in", "error", err)
				oauthError(w, http.StatusInternalServerError, "server_error", "")
				return
			}
			base := opts.BaseURL
			if base == "" {
				// No public address configured: plain http at the address
				// the CLI itself used.
				base = "http://" + req.Host
			}
			writeJSON(w, http.StatusOK, DeviceAuthorization{
				DeviceCode:      start.DeviceCode,
				UserCode:        start.UserCode,
				VerificationURI: strings.TrimRight(base, "/") + DevicePath,
				ExpiresIn:       int(start.ExpiresIn.Seconds()),
				Interval:        int(start.Interval.Seconds()),
			})
		})

		r.Post(DeviceTokenPath, func(w http.ResponseWriter, req *http.Request) {
			req.Body = http.MaxBytesReader(w, req.Body, maxFormBytes)
			if req.PostFormValue("grant_type") != DeviceGrantType {
				oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "")
				return
			}
			signedIn, err := opts.Core.PollCLISignIn(req.Context(), req.PostFormValue("device_code"))
			var de core.SignInError
			if errors.As(err, &de) {
				oauthError(w, http.StatusBadRequest, string(de), "")
				return
			}
			if err != nil {
				log.Error("poll CLI sign-in", "error", err)
				oauthError(w, http.StatusInternalServerError, "server_error", "")
				return
			}
			who := whoamiOf(core.Actor{Person: signedIn.Person, Via: core.ViaCLI, CLI: &signedIn.SignIn})
			writeJSON(w, http.StatusOK, DeviceToken{AccessToken: signedIn.Secret, TokenType: "Bearer", Whoami: &who})
		})
	}
}
