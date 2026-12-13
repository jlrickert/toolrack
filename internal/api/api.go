// Package api holds what toolrackd and the toolrack CLI both need to know
// about the HTTP API between them, and the client the CLI uses.
//
// The API is: the server description at /api/v1/server, which needs no
// sign-in (api.go); who a token belongs to, revoking it, and the two
// endpoints a CLI sign-in starts and finishes at (account.go); the REST API,
// where every workflow the web pages offer is one request (rest.go, with
// what it sends and takes in wire.go); and the endpoint an agent reaches
// its tools at, /api/v1/mcp (gateway.go). An access token works on these
// addresses and nowhere else. client.go is the CLI's side of all of them.
//
// # Compatibility
//
// The CLI and a server do not compare version numbers. A server lists the
// capabilities it offers by name, and a CLI feature checks for the name it
// needs. Any CLI therefore works with any server, and a feature is available
// when both sides have it. Four rules keep that true:
//
//  1. A released capability name never changes meaning. Changed behavior
//     gets a new name, and a server may offer the old and new names together
//     for a while.
//  2. A server stops offering a capability by listing its name as retired.
//  3. A CLI ignores names it does not know.
//  4. When the name a feature needs is missing, the CLI says which side has
//     to change: a retired name means the CLI is too old, and an absent name
//     means the server does not offer the feature.
package api

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"

	"github.com/go-chi/chi/v5"
)

// ServerInfoPath is where a server describes itself.
const ServerInfoPath = "/api/v1/server"

// Core lists the capabilities every toolrackd offers. A feature adds its name
// here in the change that ships it. See the package comment for the rules.
var Core = []string{CapDeviceLogin, CapTokens, CapGateway, CapRelay, CapAccounts, CapNamespaces, CapRacks, CapConnectors, CapDrafts, CapRaises, CapProjects, CapShared, CapMembers, CapGroups, CapPolicies, CapPublished}

// CoreRetired lists capabilities toolrackd offered once and no longer does.
var CoreRetired = []string{}

// ServerInfo is a server's description of itself. It needs no sign-in, so it
// holds only what is safe for anyone who can reach the server.
type ServerInfo struct {
	// Name is always "toolrack".
	Name string `json:"name"`
	// Version is the server's version. It is for people to read; nothing
	// decides compatibility from it.
	Version string `json:"version"`
	// Extensions names the extensions built into the server.
	Extensions []string `json:"extensions"`
	// Capabilities names what the server offers, sorted.
	Capabilities []string `json:"capabilities"`
	// Retired names what the server offered once and no longer does, sorted.
	Retired []string `json:"retired"`
}

// Offers reports whether the server offers the capability.
func (s ServerInfo) Offers(capability string) bool {
	return slices.Contains(s.Capabilities, capability)
}

var (
	capabilityName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	// An extension's name is the prefix; see pkg/daemon.Extension for its form.
	capability = regexp.MustCompile(`^([a-z][a-z0-9_]*\.)?[a-z0-9]+(-[a-z0-9]+)*$`)
)

// ValidCapabilityName reports whether name can be the part of a capability
// that a feature chooses: lower-case letters and digits in groups joined by
// single hyphens, such as "drafts" or "draft-review".
func ValidCapabilityName(name string) bool { return capabilityName.MatchString(name) }

// ValidCapability reports whether s is a whole capability: a name, or an
// extension's name and a name joined by a dot, such as "billing.invoices".
func ValidCapability(s string) bool { return capability.MatchString(s) }

// Mount returns a function that registers the server description route.
func Mount(info ServerInfo) func(chi.Router) {
	info.Extensions = sorted(info.Extensions, false)
	info.Capabilities = sorted(info.Capabilities, true)
	info.Retired = sorted(info.Retired, true)
	body, err := json.Marshal(info)
	if err != nil {
		// Strings and string slices always encode.
		panic(err)
	}
	body = append(body, '\n')

	return func(r chi.Router) {
		r.Get(ServerInfoPath, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(body)
		})
	}
}

// sorted returns a copy of in that is never nil, so it encodes as [] and not
// null. Extensions keep their registration order.
func sorted(in []string, sort bool) []string {
	out := append([]string{}, in...)
	if sort {
		slices.Sort(out)
	}
	return out
}
