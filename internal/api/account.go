package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/auth"
)

// Paths of the API a signed-in CLI uses.
const (
	// WhoamiPath says who a request's credential belongs to.
	WhoamiPath = "/api/v1/whoami"
	// TokenPath is the access token a request presents. DELETE revokes it.
	TokenPath = "/api/v1/token" //nolint:gosec // an address, not a credential
	// DeviceAuthorizationPath starts a CLI sign-in, and DeviceTokenPath is
	// where the CLI polls for its outcome. Both follow RFC 8628.
	DeviceAuthorizationPath = "/oauth/device_authorization"
	DeviceTokenPath         = "/oauth/token" //nolint:gosec // an address, not a credential
	// DevicePath is the page where a person approves a CLI sign-in.
	DevicePath = "/device"

	// DeviceGrantType is the grant_type the CLI polls with.
	DeviceGrantType = "urn:ietf:params:oauth:grant-type:device_code"
)

// Capabilities a server with accounts offers.
const (
	// CapDeviceLogin: `toolrack login` can sign in through the browser.
	CapDeviceLogin = "device-login"
	// CapTokens: requests can carry an access token, and WhoamiPath and
	// TokenPath exist.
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
	// Token describes the access token the request presented. It is absent
	// for a browser session.
	Token *WhoamiToken `json:"token,omitempty"`
}

// WhoamiToken describes an access token without revealing it.
type WhoamiToken struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Prefix string `json:"prefix"`
}

// DeviceAuthorization is the answer to starting a CLI sign-in (RFC 8628,
// section 3.2).
type DeviceAuthorization struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// DeviceToken is the answer to a poll: a token, or an error code.
type DeviceToken struct {
	AccessToken string `json:"access_token,omitempty"`
	TokenType   string `json:"token_type,omitempty"`
	Error       string `json:"error,omitempty"`
	Description string `json:"error_description,omitempty"`
}

// AccountOptions configures the account API.
type AccountOptions struct {
	Auth *auth.Service
	// BaseURL is the address people reach the server at. Empty means the
	// address each request came to.
	BaseURL string
	Logger  *slog.Logger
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
		r.With(auth.RequireUser).Get(WhoamiPath, func(w http.ResponseWriter, req *http.Request) {
			user, _ := auth.UserFrom(req.Context())
			who := Whoami{Username: user.Username, Name: user.Name(), Admin: user.Admin()}
			if tok, ok := auth.TokenFrom(req.Context()); ok {
				who.Token = &WhoamiToken{Name: tok.Name, Kind: tok.Kind, Prefix: tok.Prefix}
			}
			writeJSON(w, http.StatusOK, who)
		})

		// Revokes the token the request presents: what `toolrack logout`
		// calls. A token can end itself and nothing else.
		r.With(auth.RequireUser).Delete(TokenPath, func(w http.ResponseWriter, req *http.Request) {
			tok, ok := auth.TokenFrom(req.Context())
			if !ok {
				http.Error(w, "This revokes the access token a request presents, and this request has none.", http.StatusBadRequest)
				return
			}
			if err := opts.Auth.RevokeToken(req.Context(), tok.UserID, tok.ID); err != nil && !errors.Is(err, auth.ErrNotFound) {
				log.Error("revoke token", "error", err)
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})

		r.Post(DeviceAuthorizationPath, func(w http.ResponseWriter, req *http.Request) {
			req.Body = http.MaxBytesReader(w, req.Body, maxFormBytes)
			start, err := opts.Auth.StartDevice(req.Context(), req.PostFormValue("client_name"), opts.Auth.ClientAddr(req))
			if errors.Is(err, auth.ErrDeviceBusy) || errors.Is(err, auth.ErrThrottled) {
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
			page := strings.TrimRight(base, "/") + DevicePath
			writeJSON(w, http.StatusOK, DeviceAuthorization{
				DeviceCode:              start.DeviceCode,
				UserCode:                start.UserCode,
				VerificationURI:         page,
				VerificationURIComplete: page + "?user_code=" + start.UserCode,
				ExpiresIn:               int(start.ExpiresIn.Seconds()),
				Interval:                int(start.Interval.Seconds()),
			})
		})

		r.Post(DeviceTokenPath, func(w http.ResponseWriter, req *http.Request) {
			req.Body = http.MaxBytesReader(w, req.Body, maxFormBytes)
			if req.PostFormValue("grant_type") != DeviceGrantType {
				oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "")
				return
			}
			plain, _, err := opts.Auth.PollDevice(req.Context(), req.PostFormValue("device_code"))
			var de auth.DeviceError
			if errors.As(err, &de) {
				oauthError(w, http.StatusBadRequest, string(de), "")
				return
			}
			if err != nil {
				log.Error("poll CLI sign-in", "error", err)
				oauthError(w, http.StatusInternalServerError, "server_error", "")
				return
			}
			writeJSON(w, http.StatusOK, DeviceToken{AccessToken: plain, TokenType: "Bearer"})
		})
	}
}
