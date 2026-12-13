package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
)

// Where the REST API is. Each address is one workflow: a request does one
// whole thing and its answer holds what the caller needs next, so nothing
// takes a second request to finish.
const (
	// AccountPath is the caller's own account.
	AccountPath = "/api/v1/account"
	// NamespacesPath is above every namespace, by name. OwnNamespace in
	// place of a name is the caller's own.
	NamespacesPath = "/api/v1/namespaces"
	// AdminPath is the service's totals, for administrators.
	AdminPath = "/api/v1/admin"
	// PeoplePath is every account, for administrators.
	PeoplePath = AdminPath + "/users"
	// SharingPath is who may make shared namespaces, for administrators.
	SharingPath = AdminPath + "/sharing"
	// PublishingPath is whether anybody may publish a connection, for
	// administrators.
	PublishingPath = AdminPath + "/publishing"
	// PublicPath is what anybody may read without signing in: the
	// connections people published.
	PublicPath = "/api/v1/public/connections"

	// OwnNamespace names the caller's own namespace in an address.
	OwnNamespace = "~"
)

// Capabilities of the REST API.
const (
	// CapAccounts: AccountPath and, for administrators, AdminPath and
	// PeoplePath exist.
	CapAccounts = "accounts"
	// CapNamespaces: NamespacesPath exists: connections, their tools, and
	// the calls made through them. CapRacks (gateway.go) adds a
	// namespace's racks.
	CapNamespaces = "namespaces"
	// CapConnectors: a namespace lists the connector services its reader
	// may use, a connection can be added to one, and a hosted connection
	// has a setup below its own address.
	CapConnectors = "connectors"
	// CapDrafts: a tool can be draft in a rack, an agent is offered
	// toolrack's own tools to write a draft with, and a namespace's drafts
	// are read and decided below NamespacesPath.
	CapDrafts = "drafts"
	// CapRaises: a draft or custom tool can be raised in a rack, so that
	// calls to it run at once until a time, below a rack's path.
	CapRaises = "raises"
	// CapProjects: a relay may register as a project's (relay protocol
	// version 2) and declare the modes of its servers' tools; MCPPath
	// serves the project ProjectHeader names beside the rack; and a
	// namespace's relays, a project's among them, are read, disconnected
	// and forgotten below NamespacesPath. `toolrack mcp` needs it to
	// forward a project's servers.
	CapProjects = "projects"
	// CapShared: a person can be in shared namespaces beside their own.
	// NamespacesPath lists the caller's namespaces and makes a shared one,
	// a shared namespace is removed at its own address, an access token
	// can be made for a rack of one, and SharingPath says who may make
	// them.
	CapShared = "shared-namespaces"
	// CapMembers: a shared namespace has members below its address, who
	// are invited by username, given a role, and removed; a person
	// answers their invitations below AccountPath, and leaves a namespace
	// at its membership.
	CapMembers = "members"
	// CapGroups: a shared namespace has groups of its members below its
	// address.
	CapGroups = "groups"
	// CapPolicies: a shared namespace says who is given each of its racks
	// below its address.
	CapPolicies = "policies"
	// CapPublished: a person publishes a connection at its publication,
	// anybody reads what is published below PublicPath, and a published
	// connection is added with "published" when a connection is added.
	CapPublished = "published-connections"
)

// maxBodyBytes bounds a request's JSON body.
const maxBodyBytes = 1 << 16

// RESTOptions configures the REST API.
type RESTOptions struct {
	Core   *core.Service
	Logger *slog.Logger
}

// rest is the REST adapter. It turns a request into one call on the core
// and the answer into JSON. Who may do what is the core's to say: nothing
// here checks a role, a credential or a namespace.
type rest struct {
	core *core.Service
	log  *slog.Logger
}

// MountREST returns a function that registers the REST API.
func MountREST(opts RESTOptions) func(chi.Router) {
	h := &rest{core: opts.Core, log: opts.Logger}
	if h.log == nil {
		h.log = slog.New(slog.DiscardHandler)
	}
	return func(r chi.Router) {
		r.Route(AccountPath, func(r chi.Router) {
			r.Get("/", h.account)
			r.Put("/password", h.password)
			r.Delete("/sessions", h.closeOtherSessions)
			r.Get("/invitations", h.invitations)
			r.Post("/invitations/{id}", h.answerInvitation)
			r.Get("/tokens", h.tokens)
			r.Post("/tokens", h.createToken)
			r.Delete("/tokens/{id}", h.revokeToken)
			r.Post("/sign-ins", h.decideSignIn)
			r.Delete("/sign-ins/{id}", h.closeSignIn)
		})
		r.Get(NamespacesPath, h.namespaces)
		r.Post(NamespacesPath, h.addNamespace)
		r.Route(NamespacesPath+"/{namespace}", func(r chi.Router) {
			r.Get("/", h.namespace)
			r.Delete("/", h.removeNamespace)
			r.Get("/members", h.members)
			r.Patch("/members/{member}", h.setMemberRole)
			r.Delete("/members/{member}", h.removeMember)
			r.Delete("/membership", h.leaveNamespace)
			r.Post("/invitations", h.invite)
			r.Delete("/invitations/{id}", h.withdrawInvitation)
			r.Get("/groups", h.groups)
			r.Post("/groups", h.addGroup)
			r.Delete("/groups/{group}", h.removeGroup)
			r.Put("/groups/{group}/members/{member}", h.addGroupMember)
			r.Delete("/groups/{group}/members/{member}", h.removeGroupMember)
			r.Get("/policies", h.policies)
			for _, to := range []string{"/everyone", "/groups/{group}", "/members/{member}"} {
				r.Put("/policies/{rack}"+to, h.giveRack)
				r.Delete("/policies/{rack}"+to, h.takeRack)
			}
			r.Get("/calls", h.calls)
			r.Get("/racks", h.racks)
			r.Post("/racks", h.addRack)
			r.Get("/racks/{rack}", h.rack)
			r.Delete("/racks/{rack}", h.removeRack)
			r.Get("/racks/{rack}/connections/{connection}", h.rackConnection)
			r.Put("/racks/{rack}/connections/{connection}", h.includeConnection)
			r.Delete("/racks/{rack}/connections/{connection}", h.excludeConnection)
			r.Get("/racks/{rack}/connections/{connection}/tools/{tool}/rule", h.rule)
			r.Put("/racks/{rack}/connections/{connection}/tools/{tool}/rule/edit", h.editRule)
			r.Post("/racks/{rack}/connections/{connection}/tools/{tool}/rule/versions", h.submitRule)
			r.Get("/relays", h.relays)
			r.Get("/relays/{relay}", h.relay)
			r.Delete("/relays/{relay}", h.forgetRelay)
			r.Post("/relays/{relay}/disconnect", h.disconnectRelay)
			r.Get("/racks/{rack}/raises", h.raises)
			r.Post("/racks/{rack}/raises", h.raise)
			r.Delete("/racks/{rack}/raises", h.endRaises)
			r.Get("/drafts", h.drafts)
			r.Get("/drafts/{draft}", h.draft)
			r.Delete("/drafts/{draft}", h.discardDraft)
			r.Post("/drafts/{draft}/apply", h.applyDraft)
			r.Post("/drafts/{draft}/note", h.noteDraft)
			r.Post("/connections", h.addConnection)
			r.Route("/connections/{connection}", func(r chi.Router) {
				r.Get("/", h.connection)
				r.Delete("/", h.removeConnection)
				r.Put("/credential", h.setCredential)
				r.Post("/refresh", h.refreshConnection)
				r.Get("/setup", h.setup)
				r.Post("/setup", h.setUp)
				r.Post("/tools", h.changeTools)
				r.Get("/tools/{tool}", h.tool)
				r.Put("/publication", h.publish)
				r.Delete("/publication", h.unpublish)
			})
		})
		r.Get(AdminPath, h.totals)
		r.Get(SharingPath, h.sharing)
		r.Put(SharingPath, h.setSharing)
		r.Get(PublishingPath, h.publishing)
		r.Put(PublishingPath, h.setPublishing)
		r.Get(PublicPath, h.published)
		r.Get(PublicPath+"/{publisher}/{connection}", h.publishedConnection)
		r.Route(PeoplePath, func(r chi.Router) {
			r.Get("/", h.people)
			r.Post("/", h.createPerson)
			r.Route("/{id}", func(r chi.Router) {
				r.Get("/", h.person)
				r.Patch("/", h.changePerson)
				r.Delete("/credentials", h.revokeCredentials)
				r.Delete("/tokens/{token}", h.revokePersonToken)
				r.Delete("/sign-ins/{signin}", h.closePersonSignIn)
			})
		})
	}
}

// write sends v as JSON.
func (h *rest) write(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// done answers a request that worked and has nothing to say.
func (h *rest) done(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) }

func (h *rest) problem(w http.ResponseWriter, code int, name, message string) {
	h.write(w, code, Problem{Error: name, Message: message})
}

// invalid answers a request whose own text cannot be used.
func (h *rest) invalid(w http.ResponseWriter, message string) {
	h.problem(w, http.StatusUnprocessableEntity, ProblemInvalid, message)
}

// fail answers for an error from the core. It reports whether there was
// one. Only text written for a person leaves the server; anything else is
// logged and answered as an internal error.
func (h *rest) fail(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, core.ErrNotSignedIn):
		w.Header().Set("WWW-Authenticate", "Bearer")
		h.problem(w, http.StatusUnauthorized, ProblemNotSignedIn,
			"Sign in first: this needs an access token, the CLI's sign-in, or a browser session.")
	case errors.Is(err, core.ErrRefused):
		h.problem(w, http.StatusForbidden, ProblemRefused,
			"This sign-in may not do that. An access token manages only when it was made to, and none changes its owner's account or administers.")
	case errors.Is(err, core.ErrNotFound), errors.Is(err, core.ErrNoGateway):
		h.problem(w, http.StatusNotFound, ProblemNotFound, "There is no such thing here.")
	case errors.Is(err, core.ErrThrottled):
		h.problem(w, http.StatusTooManyRequests, ProblemBusy, "Too many attempts. Try again later.")
	default:
		if text := core.UserText(err); text != "" {
			h.invalid(w, text)
			break
		}
		h.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		h.problem(w, http.StatusInternalServerError, ProblemInternal, "The server failed. The reason is in its log.")
	}
	return true
}

// read decodes a request's JSON body into v. It answers and reports false
// for a body that is not that.
func (h *rest) read(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		h.invalid(w, "The request's body is not the JSON this address takes: "+err.Error())
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		h.invalid(w, "The request's body holds more than one JSON value.")
		return false
	}
	return true
}

// id reads a number from the address. One that is not a number names
// nothing, which is answered as any other missing thing is.
func (h *rest) id(w http.ResponseWriter, r *http.Request, param string) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, param), 10, 64)
	if err != nil || id <= 0 {
		h.problem(w, http.StatusNotFound, ProblemNotFound, "There is no such thing here.")
		return 0, false
	}
	return id, true
}

// count reads a number of things from the query, or zero when it is absent.
func (h *rest) count(w http.ResponseWriter, r *http.Request, name string) (int, bool) {
	text := r.URL.Query().Get(name)
	if text == "" {
		return 0, true
	}
	n, err := strconv.Atoi(text)
	if err != nil || n < 0 {
		h.invalid(w, name+" is not a count.")
		return 0, false
	}
	return n, true
}

// namespaceOf returns the namespace an address names, as the core takes it.
func namespaceIn(r *http.Request) string {
	if name := chi.URLParam(r, "namespace"); name != OwnNamespace {
		return name
	}
	return core.Own
}

// connectionIn returns the connection an address names.
func connectionIn(r *http.Request) core.ConnectionRef {
	return core.ByName(chi.URLParam(r, "connection"))
}

// The caller's own account.

func (h *rest) account(w http.ResponseWriter, r *http.Request) {
	v, err := h.core.Account(r.Context(), actor(r))
	if h.fail(w, r, err) {
		return
	}
	out := Account{Person: personOf(v.Person), SignIns: signInsOf(v.SignIns), Tokens: tokensOf(v.Tokens), Sessions: make([]Session, 0, len(v.Sessions))}
	for _, s := range v.Sessions {
		out.Sessions = append(out.Sessions, Session{Method: s.Method, CreatedAt: s.CreatedAt, LastSeen: s.LastSeen, Current: s.Current})
	}
	h.write(w, http.StatusOK, out)
}

func (h *rest) password(w http.ResponseWriter, r *http.Request) {
	var in NewPassword
	if !h.read(w, r, &in) {
		return
	}
	if h.fail(w, r, h.core.ChangePassword(r.Context(), actor(r), in.Current, in.New, in.New)) {
		return
	}
	h.done(w)
}

func (h *rest) closeOtherSessions(w http.ResponseWriter, r *http.Request) {
	if h.fail(w, r, h.core.CloseOtherSessions(r.Context(), actor(r))) {
		return
	}
	h.done(w)
}

func (h *rest) tokens(w http.ResponseWriter, r *http.Request) {
	v, err := h.core.Tokens(r.Context(), actor(r))
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, Tokens{Tokens: tokensOf(v)})
}

func (h *rest) createToken(w http.ResponseWriter, r *http.Request) {
	var in NewToken
	if !h.read(w, r, &in) {
		return
	}
	if in.ExpiresIn < 0 {
		h.invalid(w, "expires_in is not a number of seconds.")
		return
	}
	secret, tok, err := h.core.CreateToken(r.Context(), actor(r), core.NewToken{
		Name: in.Name, Lifetime: time.Duration(in.ExpiresIn) * time.Second, Manage: in.Manage, Rack: in.Rack,
	})
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusCreated, CreatedToken{Token: tokenOf(tok), Secret: secret})
}

func (h *rest) revokeToken(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r, "id")
	if !ok || h.fail(w, r, h.core.RevokeToken(r.Context(), actor(r), id)) {
		return
	}
	h.done(w)
}

func (h *rest) decideSignIn(w http.ResponseWriter, r *http.Request) {
	var in SignInDecision
	if !h.read(w, r, &in) {
		return
	}
	if h.fail(w, r, h.core.DecideCLISignIn(r.Context(), actor(r), in.UserCode, in.Approve)) {
		return
	}
	h.done(w)
}

func (h *rest) closeSignIn(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r, "id")
	if !ok || h.fail(w, r, h.core.CloseCLISignIn(r.Context(), actor(r), id)) {
		return
	}
	h.done(w)
}

// What a namespace holds.

func (h *rest) namespace(w http.ResponseWriter, r *http.Request) {
	v, err := h.core.Namespace(r.Context(), actor(r), namespaceIn(r))
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, namespaceOf(v))
}

// The caller's namespaces.

func (h *rest) namespaces(w http.ResponseWriter, r *http.Request) {
	v, err := h.core.Namespaces(r.Context(), actor(r))
	if h.fail(w, r, err) {
		return
	}
	out := Namespaces{Namespaces: []NamespaceRef{namespaceRef(v.Own)}, MayMake: v.MayMake, MostPerPerson: v.Most}
	for _, ns := range v.Shared {
		out.Namespaces = append(out.Namespaces, namespaceRef(ns))
	}
	h.write(w, http.StatusOK, out)
}

func (h *rest) addNamespace(w http.ResponseWriter, r *http.Request) {
	var in NewNamespace
	if !h.read(w, r, &in) {
		return
	}
	ns, err := h.core.AddNamespace(r.Context(), actor(r), core.NewNamespace{Name: in.Name, Owner: in.Owner})
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusCreated, namespaceRef(ns))
}

func (h *rest) removeNamespace(w http.ResponseWriter, r *http.Request) {
	if h.fail(w, r, h.core.RemoveNamespace(r.Context(), actor(r), namespaceIn(r))) {
		return
	}
	h.done(w)
}

// A shared namespace's members.

func (h *rest) members(w http.ResponseWriter, r *http.Request) {
	v, err := h.core.Members(r.Context(), actor(r), namespaceIn(r))
	if h.fail(w, r, err) {
		return
	}
	out := Members{Members: make([]Member, 0, len(v.Members)), Invitations: invitationsOf(v.Invitations)}
	for _, m := range v.Members {
		out.Members = append(out.Members, Member{Username: m.Username, Name: m.DisplayName, Role: m.Role, Since: m.AddedAt})
	}
	h.write(w, http.StatusOK, out)
}

func (h *rest) invite(w http.ResponseWriter, r *http.Request) {
	var in NewInvitation
	if !h.read(w, r, &in) {
		return
	}
	if h.fail(w, r, h.core.Invite(r.Context(), actor(r), namespaceIn(r), in.Username, in.Role)) {
		return
	}
	h.done(w)
}

func (h *rest) withdrawInvitation(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r, "id")
	if !ok || h.fail(w, r, h.core.WithdrawInvitation(r.Context(), actor(r), namespaceIn(r), id)) {
		return
	}
	h.done(w)
}

func (h *rest) setMemberRole(w http.ResponseWriter, r *http.Request) {
	var in MemberChange
	if !h.read(w, r, &in) {
		return
	}
	if h.fail(w, r, h.core.SetMemberRole(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "member"), in.Role)) {
		return
	}
	h.done(w)
}

func (h *rest) removeMember(w http.ResponseWriter, r *http.Request) {
	if h.fail(w, r, h.core.RemoveMember(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "member"))) {
		return
	}
	h.done(w)
}

func (h *rest) leaveNamespace(w http.ResponseWriter, r *http.Request) {
	if h.fail(w, r, h.core.LeaveNamespace(r.Context(), actor(r), namespaceIn(r))) {
		return
	}
	h.done(w)
}

// A shared namespace's groups.

func groupOf(g core.Group) Group {
	return Group{Name: g.Name, Members: append([]string{}, g.Members...)}
}

func (h *rest) groups(w http.ResponseWriter, r *http.Request) {
	v, err := h.core.Groups(r.Context(), actor(r), namespaceIn(r))
	if h.fail(w, r, err) {
		return
	}
	out := Groups{Groups: make([]Group, 0, len(v.Groups))}
	for _, g := range v.Groups {
		out.Groups = append(out.Groups, groupOf(g))
	}
	h.write(w, http.StatusOK, out)
}

func (h *rest) addGroup(w http.ResponseWriter, r *http.Request) {
	var in NewGroup
	if !h.read(w, r, &in) {
		return
	}
	g, err := h.core.AddGroup(r.Context(), actor(r), namespaceIn(r), in.Name)
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusCreated, groupOf(g))
}

func (h *rest) removeGroup(w http.ResponseWriter, r *http.Request) {
	if h.fail(w, r, h.core.RemoveGroup(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "group"))) {
		return
	}
	h.done(w)
}

func (h *rest) addGroupMember(w http.ResponseWriter, r *http.Request) {
	if h.fail(w, r, h.core.AddGroupMember(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "group"), chi.URLParam(r, "member"))) {
		return
	}
	h.done(w)
}

func (h *rest) removeGroupMember(w http.ResponseWriter, r *http.Request) {
	if h.fail(w, r, h.core.RemoveGroupMember(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "group"), chi.URLParam(r, "member"))) {
		return
	}
	h.done(w)
}

// A shared namespace's policies.

func (h *rest) policies(w http.ResponseWriter, r *http.Request) {
	v, err := h.core.Policies(r.Context(), actor(r), namespaceIn(r))
	if h.fail(w, r, err) {
		return
	}
	out := Policies{Policies: make([]Policy, 0, len(v.Policies))}
	for _, p := range v.Policies {
		out.Policies = append(out.Policies, Policy{Rack: p.Rack, Everyone: p.Everyone, Groups: p.Groups, Members: p.Members})
	}
	h.write(w, http.StatusOK, out)
}

// grantee reads who a rack is given to from a policy's address: a group
// or a member when it names one, and everybody otherwise.
func grantee(r *http.Request) core.Grantee {
	g := core.Grantee{Group: chi.URLParam(r, "group"), Member: chi.URLParam(r, "member")}
	g.Everyone = g.Group == "" && g.Member == ""
	return g
}

func (h *rest) giveRack(w http.ResponseWriter, r *http.Request) {
	if h.fail(w, r, h.core.GiveRack(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "rack"), grantee(r))) {
		return
	}
	h.done(w)
}

func (h *rest) takeRack(w http.ResponseWriter, r *http.Request) {
	if h.fail(w, r, h.core.TakeRack(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "rack"), grantee(r))) {
		return
	}
	h.done(w)
}

// The caller's own invitations.

func (h *rest) invitations(w http.ResponseWriter, r *http.Request) {
	list, err := h.core.Invitations(r.Context(), actor(r))
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, Invitations{Invitations: invitationsOf(list)})
}

func (h *rest) answerInvitation(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r, "id")
	if !ok {
		return
	}
	var in InvitationAnswer
	if !h.read(w, r, &in) {
		return
	}
	ns, err := h.core.AnswerInvitation(r.Context(), actor(r), id, in.Accept)
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, namespaceRef(ns))
}

func (h *rest) calls(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, ok := h.count(w, r, "limit")
	if !ok {
		return
	}
	after, err := core.ParseCursor(q.Get("after"))
	if err != nil {
		h.invalid(w, "after is not the next of a page of calls.")
		return
	}
	v, err := h.core.Calls(r.Context(), actor(r), namespaceIn(r), core.CallFilter{
		Outcome: q.Get("outcome"), Query: q.Get("q"), By: q.Get("by"), After: after, Limit: limit,
	})
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, callsOf(v))
}

// A namespace's racks.

func (h *rest) racks(w http.ResponseWriter, r *http.Request) {
	v, err := h.core.Racks(r.Context(), actor(r), namespaceIn(r))
	if h.fail(w, r, err) {
		return
	}
	out := Racks{Racks: make([]Rack, 0, len(v.Racks))}
	for _, rack := range v.Racks {
		out.Racks = append(out.Racks, rackOf(v.Namespace, rack))
	}
	h.write(w, http.StatusOK, out)
}

// A namespace's relays.

func (h *rest) relays(w http.ResponseWriter, r *http.Request) {
	v, err := h.core.Relays(r.Context(), actor(r), namespaceIn(r))
	if h.fail(w, r, err) {
		return
	}
	out := Relays{Relays: make([]Relay, 0, len(v.Relays))}
	for _, info := range v.Relays {
		out.Relays = append(out.Relays, relayOf(info))
	}
	h.write(w, http.StatusOK, out)
}

func (h *rest) relay(w http.ResponseWriter, r *http.Request) {
	v, err := h.core.Relay(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "relay"))
	if h.fail(w, r, err) {
		return
	}
	out := RelayDetail{Relay: relayOf(v.Relay), Offers: make([]RelayOffer, 0, len(v.Offers)), Servers: make([]ProjectServer, 0, len(v.Servers))}
	for _, o := range v.Offers {
		out.Offers = append(out.Offers, RelayOffer{Server: o.Server, Offered: o.Offered, Connection: o.ConnectionName})
	}
	for _, server := range v.Servers {
		out.Servers = append(out.Servers, ProjectServer{
			Name: server.Name, Online: server.Online, ListedAt: server.ListedAt,
			Tools: toolsOf(server.Tools, core.Access{}),
		})
	}
	h.write(w, http.StatusOK, out)
}

func (h *rest) disconnectRelay(w http.ResponseWriter, r *http.Request) {
	if h.fail(w, r, h.core.DisconnectRelay(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "relay"))) {
		return
	}
	h.done(w)
}

func (h *rest) forgetRelay(w http.ResponseWriter, r *http.Request) {
	if h.fail(w, r, h.core.ForgetRelay(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "relay"))) {
		return
	}
	h.done(w)
}

func (h *rest) rack(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, ok := h.count(w, r, "limit")
	if !ok {
		return
	}
	offset, ok := h.count(w, r, "offset")
	if !ok {
		return
	}
	v, err := h.core.Rack(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "rack"), q.Get("open"), core.ToolFilter{
		Query: q.Get("q"), State: q.Get("state"), Limit: limit, Offset: offset,
	})
	if h.fail(w, r, err) {
		return
	}
	out := RackDetail{Rack: rackOf(v.Namespace, v.Rack), Connections: make([]Connection, 0, len(v.Connections)), Raises: raisesOf(v.Raises).Raises}
	for _, c := range v.Connections {
		out.Connections = append(out.Connections, connectionOf(c))
	}
	if o := v.Open; o != nil {
		out.Open = &RackConnection{Rack: o.Rack.Name, Connection: connectionOf(o.Connection), Tools: toolsOf(o.Tools, o.Allowed), Total: o.Total}
	}
	h.write(w, http.StatusOK, out)
}

func (h *rest) addRack(w http.ResponseWriter, r *http.Request) {
	var in NewRack
	if !h.read(w, r, &in) {
		return
	}
	// Opening the namespace again costs no statement, and gives the name
	// the new rack's address is written with.
	rack, err := h.core.AddRack(r.Context(), actor(r), namespaceIn(r), in.Name)
	if h.fail(w, r, err) {
		return
	}
	ns, err := h.core.Open(r.Context(), actor(r), namespaceIn(r))
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusCreated, rackOf(ns, rack))
}

func (h *rest) removeRack(w http.ResponseWriter, r *http.Request) {
	if h.fail(w, r, h.core.RemoveRack(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "rack"))) {
		return
	}
	h.done(w)
}

func (h *rest) rackConnection(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, ok := h.count(w, r, "limit")
	if !ok {
		return
	}
	offset, ok := h.count(w, r, "offset")
	if !ok {
		return
	}
	v, err := h.core.RackConnection(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "rack"), connectionIn(r), core.ToolFilter{
		Query: q.Get("q"), State: q.Get("state"), Limit: limit, Offset: offset,
	})
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, RackConnection{
		Rack: v.Rack.Name, Connection: connectionOf(v.Connection), Tools: toolsOf(v.Tools, v.Allowed), Total: v.Total,
	})
}

func (h *rest) includeConnection(w http.ResponseWriter, r *http.Request) {
	var in Included
	if !h.read(w, r, &in) {
		return
	}
	if h.fail(w, r, h.core.IncludeConnection(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "rack"), connectionIn(r), in.Mode)) {
		return
	}
	h.done(w)
}

func (h *rest) excludeConnection(w http.ResponseWriter, r *http.Request) {
	if h.fail(w, r, h.core.ExcludeConnection(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "rack"), connectionIn(r))) {
		return
	}
	h.done(w)
}

func (h *rest) raises(w http.ResponseWriter, r *http.Request) {
	live, err := h.core.Raises(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "rack"))
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, raisesOf(live))
}

func (h *rest) raise(w http.ResponseWriter, r *http.Request) {
	var in NewRaise
	if !h.read(w, r, &in) {
		return
	}
	// A number too large to be a time is as wrong as one a little too
	// large, and is told so by the same rule.
	seconds := min(in.For, int64(2*core.MaxRaise/time.Second))
	live, err := h.core.Raise(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "rack"), in.Tools, time.Duration(seconds)*time.Second)
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, raisesOf(live))
}

// endRaises ends the raises of the tools the query names, all or none, or
// every raise of the rack when it names no tool.
func (h *rest) endRaises(w http.ResponseWriter, r *http.Request) {
	tools := r.URL.Query()["tool"]
	n, err := h.core.EndRaises(r.Context(), actor(r), namespaceIn(r), chi.URLParam(r, "rack"), tools)
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, Ended{Ended: n})
}

func (h *rest) drafts(w http.ResponseWriter, r *http.Request) {
	limit, ok := h.count(w, r, "limit")
	if !ok {
		return
	}
	offset, ok := h.count(w, r, "offset")
	if !ok {
		return
	}
	v, err := h.core.Drafts(r.Context(), actor(r), namespaceIn(r), core.DraftFilter{State: r.URL.Query().Get("state"), Query: r.URL.Query().Get("q"), Limit: limit, Offset: offset})
	if h.fail(w, r, err) {
		return
	}
	out := Drafts{Drafts: make([]Draft, 0, len(v.Drafts)), Total: v.Total}
	for _, d := range v.Drafts {
		out.Drafts = append(out.Drafts, draftOf(d))
	}
	h.write(w, http.StatusOK, out)
}

func (h *rest) draft(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r, "draft")
	if !ok {
		return
	}
	v, err := h.core.Draft(r.Context(), actor(r), namespaceIn(r), id)
	if h.fail(w, r, err) {
		return
	}
	out := DraftDetail{Draft: draftOf(v.Draft), Steps: make([]DraftStep, 0, len(v.Steps))}
	for _, p := range v.Steps {
		out.Steps = append(out.Steps, DraftStep{
			ID: p.ID, Position: p.Position, Tool: p.FullName, Arguments: p.Arguments, State: p.State,
			Mode: p.Mode, Problem: p.Problem, Detail: p.Detail, Result: p.Result, RanAt: p.RanAt,
		})
	}
	h.write(w, http.StatusOK, out)
}

func (h *rest) applyDraft(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r, "draft")
	if !ok {
		return
	}
	var in ApplyDraft
	if !h.read(w, r, &in) {
		return
	}
	if h.fail(w, r, h.core.ApplyDraft(r.Context(), actor(r), namespaceIn(r), id, in.Version, in.Steps)) {
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (h *rest) noteDraft(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r, "draft")
	if !ok {
		return
	}
	var in DraftNote
	if !h.read(w, r, &in) {
		return
	}
	if h.fail(w, r, h.core.NoteDraft(r.Context(), actor(r), namespaceIn(r), id, in.Note)) {
		return
	}
	h.done(w)
}

func (h *rest) discardDraft(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r, "draft")
	if !ok {
		return
	}
	if h.fail(w, r, h.core.DiscardDraft(r.Context(), actor(r), namespaceIn(r), id)) {
		return
	}
	h.done(w)
}

func (h *rest) addConnection(w http.ResponseWriter, r *http.Request) {
	var in NewConnection
	if !h.read(w, r, &in) {
		return
	}
	var (
		added core.Added
		err   error
	)
	switch {
	case in.Published != "":
		publisher, connection, ok := publishedAddress(in.Published)
		if !ok {
			h.invalid(w, "Name a published connection as @PUBLISHER/NAME.")
			return
		}
		added, err = h.core.AddPublished(r.Context(), actor(r), namespaceIn(r), publisher, connection, in.Name)
	case in.Connector != "":
		added, err = h.core.AddHostedConnection(r.Context(), actor(r), namespaceIn(r), in.Name, in.Connector)
	case in.Relay != "":
		added, err = h.core.AddRelayConnection(r.Context(), actor(r), namespaceIn(r), in.Name, in.Relay, in.Server)
	default:
		added, err = h.core.AddConnection(r.Context(), actor(r), namespaceIn(r), core.NewConnection{
			Name: in.Name, Address: in.Address, Credential: in.Credential.core(),
		})
	}
	if h.fail(w, r, err) {
		return
	}
	// One answer holds the connection as it now stands, its tools counted,
	// so the caller asks nothing more to see what it added.
	out := AddedConnection{}
	if added.ListErr != nil {
		if out.ListError = core.UserText(added.ListErr); out.ListError == "" {
			h.log.Error("listing a new connection's tools", "connection", added.Connection.ID, "error", added.ListErr)
			out.ListError = "The connection was added, but its tools could not be listed."
		}
	}
	v, err := h.core.Connection(r.Context(), actor(r), namespaceIn(r), core.ByID(added.Connection.ID), "", core.ToolFilter{Limit: 1})
	if h.fail(w, r, err) {
		return
	}
	out.Connection = connectionOf(v.Connection)
	h.write(w, http.StatusCreated, out)
}

func (h *rest) connection(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, ok := h.count(w, r, "limit")
	if !ok {
		return
	}
	offset, ok := h.count(w, r, "offset")
	if !ok {
		return
	}
	v, err := h.core.Connection(r.Context(), actor(r), namespaceIn(r), connectionIn(r), q.Get("rack"), core.ToolFilter{
		Query: q.Get("q"), State: q.Get("state"), Limit: limit, Offset: offset,
	})
	if h.fail(w, r, err) {
		return
	}
	out := ConnectionDetail{
		Connection: connectionOf(v.Connection), Tools: toolsOf(v.Tools, v.Allowed), Total: v.Total,
		Changed: toolsOf(v.Changed, v.Allowed), CanStoreCredentials: v.CanStoreCredentials, Rack: v.Rack.Name,
	}
	out.Racks = []InRack{}
	for _, rack := range v.Racks {
		if start, ok := v.In[rack.ID]; ok {
			out.Racks = append(out.Racks, InRack{Rack: rack.Name, Start: start})
		}
	}
	if v.Setup != nil {
		setup := setupOf(*v.Setup)
		out.Setup = &setup
	}
	h.write(w, http.StatusOK, out)
}

func (h *rest) setup(w http.ResponseWriter, r *http.Request) {
	got, err := h.core.ConnectionSetup(r.Context(), actor(r), namespaceIn(r), connectionIn(r))
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, setupOf(got))
}

func (h *rest) setUp(w http.ResponseWriter, r *http.Request) {
	var in SetupStep
	if !h.read(w, r, &in) {
		return
	}
	got, err := h.core.SetUpConnection(r.Context(), actor(r), namespaceIn(r), connectionIn(r), in.Action, in.Fields)
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, setupOf(got))
}

func (h *rest) removeConnection(w http.ResponseWriter, r *http.Request) {
	if h.fail(w, r, h.core.RemoveConnection(r.Context(), actor(r), namespaceIn(r), connectionIn(r))) {
		return
	}
	h.done(w)
}

func (h *rest) setCredential(w http.ResponseWriter, r *http.Request) {
	var in Credential
	if !h.read(w, r, &in) {
		return
	}
	if h.fail(w, r, h.core.SetCredential(r.Context(), actor(r), namespaceIn(r), connectionIn(r), in.core())) {
		return
	}
	h.done(w)
}

func (h *rest) refreshConnection(w http.ResponseWriter, r *http.Request) {
	got, err := h.core.RefreshConnection(r.Context(), actor(r), namespaceIn(r), connectionIn(r))
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, Refreshed{Tools: got.Tools, New: got.New, Changed: got.Changed, Missing: got.Missing, Skipped: got.Skipped})
}

func (h *rest) changeTools(w http.ResponseWriter, r *http.Request) {
	var in ToolChanges
	if !h.read(w, r, &in) {
		return
	}
	ch := core.ToolChanges{Rack: in.Rack}
	for _, d := range in.Modes {
		ch.Modes = append(ch.Modes, core.ModeChange{Seen: core.Seen{ToolID: d.Tool, Hash: d.Hash}, Mode: d.Mode, Rule: d.Rule, Version: d.Version})
	}
	for _, d := range in.Accept {
		ch.Accept = append(ch.Accept, core.Seen{ToolID: d.Tool, Hash: d.Hash})
	}
	did, err := h.core.ChangeTools(r.Context(), actor(r), namespaceIn(r), connectionIn(r), ch)
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, ToolsChanged{Changed: did.Changed, Stale: did.Stale})
}

// ruleIn is the tool in a rack a request's address names. A tool that is
// not a number names none.
func ruleIn(r *http.Request) core.RuleRef {
	tool, err := strconv.ParseInt(chi.URLParam(r, "tool"), 10, 64)
	if err != nil {
		tool = 0
	}
	return core.RuleRef{Rack: chi.URLParam(r, "rack"), Connection: connectionIn(r), Tool: tool}
}

func ruleVersionOf(v core.RuleVersion) RuleVersion {
	return RuleVersion{Version: v.N, Rule: v.Rule, MadeBy: v.MadeBy, MadeAt: v.MadeAt, Live: v.Live}
}

// tool answers with one tool of a connection: everything its server says
// about it, and its mode in the rack the query names, or the default one.
func (h *rest) tool(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "tool"), 10, 64)
	if err != nil || id <= 0 {
		h.fail(w, r, core.ErrNotFound)
		return
	}
	v, err := h.core.Tool(r.Context(), actor(r), namespaceIn(r), connectionIn(r), r.URL.Query().Get("rack"), id)
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, toolsOf([]core.Tool{v.Tool}, v.Allowed)[0])
}

func (h *rest) rule(w http.ResponseWriter, r *http.Request) {
	v, err := h.core.Rule(r.Context(), actor(r), namespaceIn(r), ruleIn(r))
	if h.fail(w, r, err) {
		return
	}
	out := Rule{Tool: v.Tool.ID, Hash: v.Tool.Hash, Mode: v.Tool.Own, Versions: []RuleVersion{}, Edit: v.Edit, Problem: v.Problem}
	for _, version := range v.Versions {
		out.Versions = append(out.Versions, ruleVersionOf(version))
	}
	if v.Edit != "" {
		out.EditedAt = &v.Edited
	}
	h.write(w, http.StatusOK, out)
}

func (h *rest) editRule(w http.ResponseWriter, r *http.Request) {
	var in RuleText
	if !h.read(w, r, &in) {
		return
	}
	c, err := h.core.EditRule(r.Context(), actor(r), namespaceIn(r), ruleIn(r), in.Rule)
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, RuleChecked{Problem: c.Problem, Unlisted: c.Unlisted, Tidy: c.Tidy})
}

func (h *rest) submitRule(w http.ResponseWriter, r *http.Request) {
	var in RuleText
	if !h.read(w, r, &in) {
		return
	}
	v, err := h.core.SubmitRule(r.Context(), actor(r), namespaceIn(r), ruleIn(r), in.Rule)
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusCreated, ruleVersionOf(v))
}

// Every account, for administrators.

func (h *rest) totals(w http.ResponseWriter, r *http.Request) {
	n, err := h.core.Totals(r.Context(), actor(r))
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, Totals{Connections: n.Connections, Tools: n.Tools, CallsToday: n.Calls})
}

func (h *rest) sharing(w http.ResponseWriter, r *http.Request) {
	v, err := h.core.Sharing(r.Context(), actor(r))
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, Sharing{PeopleMayMake: v.PeopleMayMake, MostPerPerson: v.MostPerPerson, Namespaces: v.Namespaces})
}

func (h *rest) setSharing(w http.ResponseWriter, r *http.Request) {
	var in NewSharing
	if !h.read(w, r, &in) {
		return
	}
	if h.fail(w, r, h.core.SetSharing(r.Context(), actor(r), core.Sharing{PeopleMayMake: in.PeopleMayMake, MostPerPerson: in.MostPerPerson})) {
		return
	}
	h.done(w)
}

func (h *rest) people(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, ok := h.count(w, r, "limit")
	if !ok {
		return
	}
	offset, ok := h.count(w, r, "offset")
	if !ok {
		return
	}
	list, total, err := h.core.People(r.Context(), actor(r), core.PersonFilter{Query: q.Get("q"), Role: q.Get("role"), Limit: limit, Offset: offset})
	if h.fail(w, r, err) {
		return
	}
	out := People{People: make([]Person, 0, len(list)), Total: total}
	for _, p := range list {
		out.People = append(out.People, personOf(p))
	}
	h.write(w, http.StatusOK, out)
}

func (h *rest) createPerson(w http.ResponseWriter, r *http.Request) {
	var in NewPerson
	if !h.read(w, r, &in) {
		return
	}
	p, err := h.core.CreatePerson(r.Context(), actor(r), core.NewPerson{
		Username: in.Username, DisplayName: in.Name, Email: in.Email, Password: in.Password,
		Admin: in.Admin, MustChangePassword: in.MustChangePassword,
	})
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusCreated, personOf(p))
}

func (h *rest) person(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r, "id")
	if !ok {
		return
	}
	h.showPerson(w, r, id)
}

func (h *rest) showPerson(w http.ResponseWriter, r *http.Request, id int64) {
	v, err := h.core.Person(r.Context(), actor(r), id)
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, PersonDetail{Person: personOf(v.Person), SignIns: signInsOf(v.SignIns), Tokens: tokensOf(v.Tokens)})
}

// changePerson applies each change it was sent and answers with the
// account as it then stands. The changes are separate decisions: one that
// is refused stops the ones after it and leaves the ones before it made.
func (h *rest) changePerson(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r, "id")
	if !ok {
		return
	}
	var in PersonChanges
	if !h.read(w, r, &in) {
		return
	}
	ctx, a := r.Context(), actor(r)
	if in.Admin != nil && h.fail(w, r, h.core.SetAdmin(ctx, a, id, *in.Admin)) {
		return
	}
	if in.Disabled != nil && h.fail(w, r, h.core.SetDisabled(ctx, a, id, *in.Disabled)) {
		return
	}
	if in.Password != nil && h.fail(w, r, h.core.ResetPassword(ctx, a, id, *in.Password)) {
		return
	}
	h.showPerson(w, r, id)
}

func (h *rest) revokeCredentials(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r, "id")
	if !ok || h.fail(w, r, h.core.RevokeCredentials(r.Context(), actor(r), id)) {
		return
	}
	h.done(w)
}

func (h *rest) revokePersonToken(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r, "id")
	if !ok {
		return
	}
	token, ok := h.id(w, r, "token")
	if !ok || h.fail(w, r, h.core.RevokePersonToken(r.Context(), actor(r), id, token)) {
		return
	}
	h.done(w)
}

func (h *rest) closePersonSignIn(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r, "id")
	if !ok {
		return
	}
	signIn, ok := h.id(w, r, "signin")
	if !ok || h.fail(w, r, h.core.ClosePersonSignIn(r.Context(), actor(r), id, signIn)) {
		return
	}
	h.done(w)
}

// publishedAddress splits @PUBLISHER/NAME.
func publishedAddress(s string) (publisher, name string, ok bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(s), "@")
	if !ok {
		return "", "", false
	}
	publisher, name, ok = strings.Cut(rest, "/")
	return publisher, name, ok && publisher != "" && name != ""
}

func (h *rest) publish(w http.ResponseWriter, r *http.Request) {
	var in Publication
	if !h.read(w, r, &in) {
		return
	}
	if h.fail(w, r, h.core.Publish(r.Context(), actor(r), namespaceIn(r), connectionIn(r), in.Description)) {
		return
	}
	h.done(w)
}

func (h *rest) unpublish(w http.ResponseWriter, r *http.Request) {
	removed, err := h.core.Unpublish(r.Context(), actor(r), namespaceIn(r), connectionIn(r))
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, Unpublished{RemovedFrom: removed})
}

// published lists what people published. It needs no sign-in.
func (h *rest) published(w http.ResponseWriter, r *http.Request) {
	limit, ok := h.count(w, r, "limit")
	if !ok {
		return
	}
	offset, ok := h.count(w, r, "offset")
	if !ok {
		return
	}
	v, err := h.core.PublishedConnections(r.Context(), actor(r), core.PublishedFilter{Query: r.URL.Query().Get("q"), Limit: limit, Offset: offset})
	if h.fail(w, r, err) {
		return
	}
	out := PublishedConnections{Connections: make([]PublishedConnection, 0, len(v.Connections)), Total: v.Total}
	for _, p := range v.Connections {
		out.Connections = append(out.Connections, publishedOf(p))
	}
	h.write(w, http.StatusOK, out)
}

// publishedConnection is one published connection with its tools. It
// needs no sign-in.
func (h *rest) publishedConnection(w http.ResponseWriter, r *http.Request) {
	limit, ok := h.count(w, r, "limit")
	if !ok {
		return
	}
	offset, ok := h.count(w, r, "offset")
	if !ok {
		return
	}
	v, err := h.core.PublishedConnection(r.Context(), actor(r), chi.URLParam(r, "publisher"), chi.URLParam(r, "connection"),
		core.ToolFilter{Query: r.URL.Query().Get("q"), Limit: limit, Offset: offset})
	if h.fail(w, r, err) {
		return
	}
	out := PublishedDetail{Connection: publishedOf(v.Connection), Tools: make([]PublishedTool, 0, len(v.Tools)), Total: v.Total}
	for _, t := range v.Tools {
		out.Tools = append(out.Tools, PublishedTool{Name: t.Name, Title: t.Title, Description: t.Description, ReadOnly: t.ReadOnly})
	}
	h.write(w, http.StatusOK, out)
}

func (h *rest) publishing(w http.ResponseWriter, r *http.Request) {
	v, err := h.core.Publishing(r.Context(), actor(r))
	if h.fail(w, r, err) {
		return
	}
	h.write(w, http.StatusOK, Publishing{PeopleMayPublish: v.PeopleMayPublish, Published: v.Published})
}

func (h *rest) setPublishing(w http.ResponseWriter, r *http.Request) {
	var in NewPublishing
	if !h.read(w, r, &in) {
		return
	}
	if h.fail(w, r, h.core.SetPublishing(r.Context(), actor(r), in.PeopleMayPublish)) {
		return
	}
	h.done(w)
}
