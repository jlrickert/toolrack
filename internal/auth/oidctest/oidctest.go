// Package oidctest is an OpenID Connect provider for tests: discovery, keys,
// the authorization endpoint, the token endpoint with its PKCE check, and an
// end-session endpoint. It runs in the test's own process, signs with a key
// made for the test, and signs in whoever the test says is at the keyboard.
package oidctest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/stretchr/testify/require"
)

// Person is who signs in at the provider.
type Person struct {
	Subject  string
	Username string
	Name     string
	Email    string
	Roles    []string
}

// Issuer is a running provider.
type Issuer struct {
	// URL is the issuer URL.
	URL string
	// ClientID is the only client the provider knows.
	ClientID string

	srv    *httptest.Server
	signer jose.Signer
	keys   jose.JSONWebKeySet

	mu     sync.Mutex
	person Person
	codes  map[string]grant
	// Tamper, when set, changes an ID token's claims before it is signed.
	tamper func(claims map[string]any)
	// redirects counts authorization requests, to show discovery is lazy.
	authorizations int
}

type grant struct {
	nonce, challenge, redirect string
	person                     Person
}

// New starts a provider that stops when the test ends.
func New(t *testing.T) *Issuer {
	t.Helper()
	i, err := Start()
	require.NoError(t, err)
	t.Cleanup(i.Close)
	return i
}

// Start starts a provider on a loopback port. Close stops it; New is its use
// in a test.
func Start() (*Issuer, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "test-key"))
	if err != nil {
		return nil, err
	}

	i := &Issuer{
		ClientID: "toolrack-test",
		signer:   signer,
		keys:     jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "test-key", Algorithm: "RS256", Use: "sig"}}},
		codes:    map[string]grant{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", i.discovery)
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, i.keys) })
	mux.HandleFunc("GET /authorize", i.authorize)
	mux.HandleFunc("POST /token", i.token)
	mux.HandleFunc("GET /logout", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("signed out at the provider")) })
	i.srv = httptest.NewServer(mux)
	i.URL = i.srv.URL
	return i, nil
}

// Close stops the provider.
func (i *Issuer) Close() { i.srv.Close() }

// Stop takes the provider down, as an outage would.
func (i *Issuer) Stop() { i.srv.Close() }

// SignInAs sets who is at the keyboard for the sign-ins that follow.
func (i *Issuer) SignInAs(p Person) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.person = p
}

// Tamper makes the provider change each ID token's claims before signing
// it. Nil stops that.
func (i *Issuer) Tamper(fn func(claims map[string]any)) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.tamper = fn
}

// Authorizations returns how many sign-ins reached the provider.
func (i *Issuer) Authorizations() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.authorizations
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (i *Issuer) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{
		"issuer":                                i.URL,
		"authorization_endpoint":                i.URL + "/authorize",
		"token_endpoint":                        i.URL + "/token",
		"jwks_uri":                              i.URL + "/keys",
		"end_session_endpoint":                  i.URL + "/logout",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
	})
}

// authorize signs the current person in without asking, and sends the
// browser back with a code.
func (i *Issuer) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != i.ClientID || q.Get("response_type") != "code" ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" {
		http.Error(w, "bad authorization request", http.StatusBadRequest)
		return
	}
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	code := hex.EncodeToString(raw)

	i.mu.Lock()
	i.authorizations++
	i.codes[code] = grant{nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri"), person: i.person}
	i.mu.Unlock()

	back, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		http.Error(w, "bad redirect address", http.StatusBadRequest)
		return
	}
	v := back.Query()
	v.Set("code", code)
	v.Set("state", q.Get("state"))
	back.RawQuery = v.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound) //nolint:gosec // a test provider
}

// token trades a code for an ID token, once, and only for the PKCE verifier
// the code was issued against.
func (i *Issuer) token(w http.ResponseWriter, r *http.Request) {
	code := r.PostFormValue("code")
	i.mu.Lock()
	g, ok := i.codes[code]
	delete(i.codes, code)
	tamper := i.tamper
	i.mu.Unlock()

	sum := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
	clientID := r.PostFormValue("client_id")
	if id, _, basic := r.BasicAuth(); basic {
		clientID, _ = url.QueryUnescape(id)
	}
	if !ok || r.PostFormValue("grant_type") != "authorization_code" || clientID != i.ClientID ||
		r.PostFormValue("redirect_uri") != g.redirect || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
		w.WriteHeader(http.StatusBadRequest)
		writeJSON(w, map[string]string{"error": "invalid_grant"})
		return
	}

	now := time.Now()
	claims := map[string]any{
		"iss":                i.URL,
		"aud":                i.ClientID,
		"sub":                g.person.Subject,
		"iat":                now.Unix(),
		"exp":                now.Add(5 * time.Minute).Unix(),
		"nonce":              g.nonce,
		"preferred_username": g.person.Username,
		"name":               g.person.Name,
		"email":              g.person.Email,
		"roles":              g.person.Roles,
		"realm_access":       map[string]any{"roles": g.person.Roles},
	}
	if tamper != nil {
		tamper(claims)
	}
	idToken, err := jwt.Signed(i.signer).Claims(claims).Serialize()
	if err != nil {
		http.Error(w, "signing failed", http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"access_token": "unused", "token_type": "Bearer", "expires_in": 300, "id_token": idToken})
}
