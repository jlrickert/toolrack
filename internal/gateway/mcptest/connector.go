package mcptest

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
)

// Connector is a connector service for tests and for trying toolrack by
// hand: the service behind a hosted connection. It keeps accounts, walks
// each through a sign-in that nothing real stands behind, and serves every
// account the tools of a Server of its own, with one more named send that
// belongs to the feature "send".
type Connector struct {
	// URL is the service's address, when started with NewConnector, and
	// Secret the bearer token it asks for.
	URL, Secret string

	mux *http.ServeMux

	mu       sync.Mutex
	accounts map[string]*account
	erased   []string
	down     bool
	refuse   bool
	describe map[string]any
	says     map[string]any
}

type account struct {
	state  string
	phone  string
	server *Server
}

// SetupCode is the code the sign-in shows.
const SetupCode = "ABCD-1234"

// NewConnectorService returns a connector service that is not listening;
// serve its Handler.
func NewConnectorService(secret string) *Connector {
	c := &Connector{Secret: secret, accounts: map[string]*account{}, mux: http.NewServeMux()}
	c.describe = map[string]any{
		"title":   "Test connector",
		"summary": "Signs in to nothing, and offers the test tools.",
		"warning": "This connector is for tests. It reaches no real account.",
		"features": []map[string]any{{
			"name": "send", "title": "Sending", "summary": "Lets an agent send.", "tools": []string{"send"},
		}},
	}
	c.mux.HandleFunc("GET /v1/connector", func(w http.ResponseWriter, _ *http.Request) {
		c.mu.Lock()
		d := c.describe
		c.mu.Unlock()
		writeJSON(w, d)
	})
	c.mux.HandleFunc("PUT /v1/accounts/{key}", func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		key := r.PathValue("key")
		if c.accounts[key] == nil {
			s := NewServer()
			s.SetTool("send", "Sends what it is given.")
			c.accounts[key] = &account{state: "needed", server: s}
		}
		w.WriteHeader(http.StatusNoContent)
	})
	c.mux.HandleFunc("DELETE /v1/accounts/{key}", func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		key := r.PathValue("key")
		if a := c.accounts[key]; a != nil {
			a.server.Release()
			delete(c.accounts, key)
			c.erased = append(c.erased, key)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	c.mux.HandleFunc("GET /v1/accounts/{key}/setup", func(w http.ResponseWriter, r *http.Request) {
		c.setup(w, r, "")
	})
	c.mux.HandleFunc("POST /v1/accounts/{key}/setup", func(w http.ResponseWriter, r *http.Request) {
		var step struct {
			Action string            `json:"action"`
			Fields map[string]string `json:"fields"`
		}
		if json.NewDecoder(r.Body).Decode(&step) != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		c.mu.Lock()
		if a := c.accounts[r.PathValue("key")]; a != nil {
			switch step.Action {
			case "sign-in":
				a.state, a.phone = "waiting", step.Fields["phone"]
			case "finish":
				if a.state == "waiting" {
					a.state = "ready"
				}
			case "sign-out":
				a.state, a.phone = "needed", ""
			}
		}
		c.mu.Unlock()
		c.setup(w, r, step.Action)
	})
	c.mux.HandleFunc("/v1/accounts/{key}/mcp", func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		a := c.accounts[r.PathValue("key")]
		refuse := c.refuse
		c.mu.Unlock()
		if a == nil || a.state != "ready" {
			http.Error(w, "the account is not signed in", http.StatusConflict)
			return
		}
		if refuse {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		a.server.Handler().ServeHTTP(w, r)
	})
	return c
}

// NewConnector starts a connector service for a test and stops it when the
// test ends.
func NewConnector(t testing.TB) *Connector {
	t.Helper()
	c := NewConnectorService("a secret made for this test")
	ts := httptest.NewServer(c.Handler())
	t.Cleanup(func() {
		c.mu.Lock()
		for _, a := range c.accounts {
			a.server.Release()
		}
		c.mu.Unlock()
		ts.CloseClientConnections()
		ts.Close()
	})
	c.URL = ts.URL
	return c
}

// Handler serves the connector protocol. A request without the secret, or
// one made while the service is Down, is refused.
func (c *Connector) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		down := c.down
		c.mu.Unlock()
		switch {
		case down:
			http.Error(w, "down", http.StatusServiceUnavailable)
		case r.Header.Get("Authorization") != "Bearer "+c.Secret:
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		default:
			c.mux.ServeHTTP(w, r)
		}
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// picture is a small PNG, standing in for what a sign-in would show.
func picture() []byte {
	img := image.NewGray(image.Rect(0, 0, 8, 8))
	for i := range 8 {
		img.SetGray(i, i, color.Gray{Y: 255})
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

func (c *Connector) setup(w http.ResponseWriter, r *http.Request, _ string) {
	c.mu.Lock()
	a := c.accounts[r.PathValue("key")]
	var state, phone string
	if a != nil {
		state, phone = a.state, a.phone
	}
	says := c.says
	c.mu.Unlock()
	if a == nil {
		http.NotFound(w, r)
		return
	}
	if says != nil {
		writeJSON(w, says)
		return
	}
	doc := map[string]any{"state": state}
	switch state {
	case "needed":
		doc["message"] = "Sign in to the test account."
		doc["form"] = map[string]any{"action": "sign-in", "submit": "Sign in", "fields": []map[string]any{
			{"name": "phone", "label": "Phone number", "kind": "tel", "hint": "Any number will do.", "required": true},
		}}
	case "waiting":
		doc["message"] = "Waiting for " + phone + " to approve."
		doc["show"] = []map[string]any{
			{"kind": "code", "label": "Enter this code", "text": SetupCode},
			{"kind": "image", "label": "Or scan this", "data": picture()},
		}
		doc["actions"] = []map[string]any{
			{"name": "finish", "label": "Pretend it was approved"},
			{"name": "sign-out", "label": "Cancel"},
		}
		doc["refresh_seconds"] = 2
	case "ready":
		doc["message"] = "Signed in as " + phone + "."
		doc["actions"] = []map[string]any{
			{"name": "sign-out", "label": "Sign out", "danger": true, "confirm": "The test account is signed out."},
		}
	}
	writeJSON(w, doc)
}

// Accounts returns the keys of the accounts the service holds, sorted.
func (c *Connector) Accounts() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	keys := make([]string, 0, len(c.accounts))
	for k := range c.accounts {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Erased returns the keys of the accounts it was told to erase.
func (c *Connector) Erased() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.erased)
}

// Finish ends the sign-in of every account that is waiting, as the far
// side approving it would.
func (c *Connector) Finish() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, a := range c.accounts {
		if a.state == "waiting" {
			a.state = "ready"
		}
	}
}

// Server returns the MCP server of the one account the service holds.
func (c *Connector) Server(t testing.TB) *Server {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.accounts) != 1 {
		t.Fatalf("the connector holds %d accounts, not one", len(c.accounts))
	}
	for _, a := range c.accounts {
		return a.server
	}
	return nil
}

// Down makes the service refuse every request, or answer again.
func (c *Connector) Down(down bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.down = down
}

// RefuseTools makes the service refuse to serve an account's tools while
// it answers everything else, or serve them again.
func (c *Connector) RefuseTools(refuse bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refuse = refuse
}

// Describe replaces what the service says it is: the JSON of its answer to
// GET /v1/connector.
func (c *Connector) Describe(doc map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.describe = doc
}

// Forget drops every account without being asked to, as a service that
// lost its storage would.
func (c *Connector) Forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.accounts = map[string]*account{}
}

// Say makes the service answer every question about a setup with doc, as
// it is, whatever the account's state. Nil ends that.
func (c *Connector) Say(doc map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.says = doc
}
