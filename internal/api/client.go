package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jlrickert/toolrack/internal/core"
)

// DefaultServer is the server the CLI talks to when none is configured:
// the hosted toolrack service.
const DefaultServer = "https://toolrack.foldwise.ai"

// maxAnswerBytes bounds a JSON answer other than MCP's. A real one is far
// smaller.
const maxAnswerBytes = 1 << 20

// answerTimeout is how long the client waits for an answer other than
// MCP's.
const answerTimeout = 10 * time.Second

// Client talks to a toolrack server: it reads the server's description,
// signs a person in, and carries an agent's MCP messages.
type Client struct {
	// Server is the server's base URL, such as https://mcp.example.com.
	Server string
	// HTTP makes the requests. Nil means a client that waits answerTimeout
	// for an answer, and MCPTimeout for an MCP answer.
	HTTP *http.Client
	// UserAgent is sent with each request when set.
	UserAgent string
	// Credential is the secret sent with requests that act as a user: an
	// access token or the CLI's sign-in. It is never sent when reading the
	// server's description.
	Credential string
	// ServeRack names the rack MCP asks the server to serve, as RackHeader
	// carries it. Empty asks for none: the server then serves the rack the
	// credential was made for, or the person's default.
	ServeRack string
	// ServeProject is the key of the project the agent works in, sent as
	// ProjectHeader, or empty for none.
	ServeProject string
	// Unreachable, when set, is added to the error for a server that
	// cannot be reached: what the person can do about it.
	Unreachable string
}

// SignedIn reports whether the client has a credential to act with.
func (c *Client) SignedIn() bool { return c.Credential != "" }

// ErrNotSignedIn means the server refused a request for lack of a valid
// access token.
var ErrNotSignedIn = errors.New("not signed in")

// endpoint returns the address of path on the server.
func (c *Client) endpoint(path string) (string, error) {
	base, err := url.Parse(c.Server)
	if err != nil || base.Host == "" || (base.Scheme != "http" && base.Scheme != "https") {
		return "", fmt.Errorf("server address %q is not an http or https URL", c.Server)
	}
	return strings.TrimRight(base.String(), "/") + path, nil
}

// request is one request to the server.
type request struct {
	method, path string
	// body is sent as contentType when not nil.
	body        io.Reader
	contentType string
	// accept is what the answer may be.
	accept string
	// header holds any other headers to send.
	header http.Header
	// auth sends the access token, and turns a 401 into ErrNotSignedIn.
	auth bool
	// timeout is how long to wait when the client has no HTTP client of
	// its own.
	timeout time.Duration
}

// send makes one request. The caller closes the answer's body.
func (c *Client) send(ctx context.Context, rq request) (*http.Response, error) {
	endpoint, err := c.endpoint(rq.path)
	if err != nil {
		return nil, err
	}
	if rq.auth && !c.SignedIn() {
		return nil, ErrNotSignedIn
	}
	req, err := http.NewRequestWithContext(ctx, rq.method, endpoint, rq.body)
	if err != nil {
		return nil, err
	}
	for name, values := range rq.header {
		req.Header[name] = values
	}
	req.Header.Set("Accept", rq.accept)
	if rq.body != nil {
		req.Header.Set("Content-Type", rq.contentType)
	}
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	if rq.auth && c.Credential != "" {
		req.Header.Set("Authorization", "Bearer "+c.Credential)
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: rq.timeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		if c.Unreachable != "" {
			return nil, fmt.Errorf("reach the server at %s: %w. %s", c.Server, err, c.Unreachable)
		}
		return nil, fmt.Errorf("reach the server at %s: %w", c.Server, err)
	}
	if rq.auth && resp.StatusCode == http.StatusUnauthorized {
		_ = resp.Body.Close()
		return nil, ErrNotSignedIn
	}
	return resp, nil
}

// call makes one request and decodes a JSON answer into out, when out is
// not nil and the status is one of ok. It returns the status. form, when
// not nil, is posted; auth sends the access token.
func (c *Client) call(ctx context.Context, method, path string, form url.Values, auth bool, out any, ok ...int) (int, error) {
	rq := request{method: method, path: path, accept: "application/json", auth: auth, timeout: answerTimeout}
	if form != nil {
		rq.body, rq.contentType = strings.NewReader(form.Encode()), "application/x-www-form-urlencoded"
	}
	resp, err := c.send(ctx, rq)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if !slices.Contains(ok, resp.StatusCode) {
		return resp.StatusCode, fmt.Errorf("the server at %s answered %s", c.Server, resp.Status)
	}
	if out != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, maxAnswerBytes)).Decode(out); err != nil {
			return resp.StatusCode, fmt.Errorf("the server at %s sent an answer this CLI cannot read: %w", c.Server, err)
		}
	}
	return resp.StatusCode, nil
}

// Whoami asks the server who the access token belongs to.
func (c *Client) Whoami(ctx context.Context) (Whoami, error) {
	var who Whoami
	_, err := c.call(ctx, http.MethodGet, WhoamiPath, nil, true, &who, http.StatusOK)
	return who, err
}

// SignOut ends the credential this client presents, on the server: it
// revokes an access token, and signs a CLI sign-in out.
func (c *Client) SignOut(ctx context.Context) error {
	_, err := c.call(ctx, http.MethodDelete, CredentialPath, nil, true, nil, http.StatusNoContent)
	return err
}

// StartDevice begins a sign-in that a person approves in a browser.
// clientName is what to call this machine on the approval page.
func (c *Client) StartDevice(ctx context.Context, clientName string) (DeviceAuthorization, error) {
	var start DeviceAuthorization
	_, err := c.call(ctx, http.MethodPost, DeviceAuthorizationPath, url.Values{"client_name": {clientName}}, false, &start, http.StatusOK)
	if err == nil && (start.DeviceCode == "" || start.UserCode == "" || start.VerificationURI == "") {
		err = fmt.Errorf("the server at %s sent an incomplete answer", c.Server)
	}
	return start, err
}

// PollDevice asks once whether a sign-in was approved. The answer holds
// the access token and who it acts as, or an error code
// ("authorization_pending", "slow_down", "access_denied", "expired_token")
// and no token.
func (c *Client) PollDevice(ctx context.Context, deviceCode string) (DeviceToken, error) {
	var answer DeviceToken
	form := url.Values{"grant_type": {DeviceGrantType}, "device_code": {deviceCode}}
	if _, err := c.call(ctx, http.MethodPost, DeviceTokenPath, form, false, &answer, http.StatusOK, http.StatusBadRequest); err != nil {
		return DeviceToken{}, err
	}
	if answer.AccessToken == "" && answer.Error == "" {
		return DeviceToken{}, fmt.Errorf("the server at %s sent an incomplete answer", c.Server)
	}
	return answer, nil
}

// Info fetches the server's description.
func (c *Client) Info(ctx context.Context) (ServerInfo, error) {
	var info ServerInfo
	status, err := c.call(ctx, http.MethodGet, ServerInfoPath, nil, false, &info, http.StatusOK)
	switch {
	case status == http.StatusNotFound:
		return ServerInfo{}, fmt.Errorf("the server at %s does not describe itself at %s: it is not a toolrack server, or it predates this command", c.Server, ServerInfoPath)
	case err != nil:
		return ServerInfo{}, err
	case info.Name != "toolrack":
		return ServerInfo{}, fmt.Errorf("the server at %s is not a toolrack server", c.Server)
	}
	return info, nil
}

// MissingCapabilityError says that a server does not offer what a CLI
// feature needs, and which side has to change.
type MissingCapabilityError struct {
	// Capability is the name the feature needs.
	Capability string
	// Retired is true when the server offered the capability once and has
	// dropped it, which means this CLI is the side that is out of date.
	Retired bool
	// Server is the server's address, and Version what it reports.
	Server, Version string
}

func (e *MissingCapabilityError) Error() string {
	if e.Retired {
		return fmt.Sprintf("this toolrack is too old for the server at %s: the server no longer offers %q. Update toolrack (`toolrack update`)", e.Server, e.Capability)
	}
	return fmt.Sprintf("the server at %s (version %s) does not offer %q: it needs an upgrade, or it is built without that feature", e.Server, e.Version, e.Capability)
}

// Explain is for a command whose one request failed with err. It asks the
// server what it offers and returns the reason the request could not have
// worked, a *MissingCapabilityError or that the server is not toolrack, in
// place of err; or err when the server does offer the capability. A command
// that asks first spends a round trip every time; one that explains
// afterwards spends it only on a failure.
func (c *Client) Explain(ctx context.Context, capability string, err error) error {
	if ctx.Err() != nil {
		return err
	}
	if why := c.Require(ctx, capability); why != nil {
		return why
	}
	return err
}

// Require returns nil when the server offers the capability, and a
// *MissingCapabilityError when it does not. A command that depends on a
// server feature calls it before using the feature.
func (c *Client) Require(ctx context.Context, capability string) error {
	info, err := c.Info(ctx)
	if err != nil {
		return err
	}
	if info.Offers(capability) {
		return nil
	}
	return &MissingCapabilityError{
		Capability: capability,
		Retired:    slices.Contains(info.Retired, capability),
		Server:     c.Server,
		Version:    info.Version,
	}
}

// maxMCPAnswer bounds one MCP answer from the server: the largest answer an
// upstream server may give, with room for the server writing it out again.
const maxMCPAnswer = 2 * core.MaxResponse

// MCPTimeout is how long the client waits for one MCP answer. It is longer
// than the server allows any request (server.RequestTimeout), so the
// server's own answer about a slow tool arrives before the client gives up.
const MCPTimeout = 90 * time.Second

// ProtocolVersionHeader carries the MCP version a client and the server
// agreed on.
const ProtocolVersionHeader = "Mcp-Protocol-Version"

// MCP posts one MCP message to the server as the signed-in user and returns
// its answer: the status, and the body when the answer is JSON. A message
// that expects no answer gets status 202 and no body. version is the MCP
// version agreed on, once there is one.
func (c *Client) MCP(ctx context.Context, message []byte, version string) (int, []byte, error) {
	rq := request{
		method: http.MethodPost, path: MCPPath,
		body: bytes.NewReader(message), contentType: "application/json",
		accept: "application/json, text/event-stream",
		header: http.Header{}, auth: true, timeout: MCPTimeout,
	}
	if version != "" {
		rq.header.Set(ProtocolVersionHeader, version)
	}
	if c.ServeRack != "" {
		rq.header.Set(RackHeader, c.ServeRack)
	}
	if c.ServeProject != "" {
		rq.header.Set(ProjectHeader, c.ServeProject)
	}
	resp, err := c.send(ctx, rq)
	if errors.Is(err, ErrNotSignedIn) {
		return http.StatusUnauthorized, nil, err
	}
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMCPAnswer+1))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("read the answer from %s: %w", c.Server, err)
	}
	if len(body) > maxMCPAnswer {
		// Part of an answer is not JSON an agent can read.
		return resp.StatusCode, nil, fmt.Errorf("the answer from %s is too large", c.Server)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		body = nil
	}
	if resp.StatusCode >= 400 && body != nil {
		// The server's own word that it will not serve this request, such
		// as a rack the credential may not have. It is no MCP answer.
		e := &Error{Status: resp.StatusCode}
		if json.Unmarshal(body, &e.Problem) == nil && e.Problem.Error != "" {
			return resp.StatusCode, nil, e
		}
	}
	return resp.StatusCode, body, nil
}

// Error is an answer from the REST API that is not a success.
type Error struct {
	// Status is the HTTP status, and Problem what the server said.
	Status int
	Problem
}

func (e *Error) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("the server answered %d", e.Status)
}

// IsProblem reports whether err is the REST API's answer of that name: one
// of the Problem constants.
func IsProblem(err error, name string) bool {
	var e *Error
	return errors.As(err, &e) && e.Problem.Error == name
}

// rest makes one request to the REST API as the signed-in user: in is sent
// as JSON when not nil, and a successful answer is decoded into out when
// not nil. Every method below is one call of it, which is one round trip.
func (c *Client) rest(ctx context.Context, method, path string, in, out any) error {
	rq := request{method: method, path: path, accept: "application/json", auth: true, timeout: answerTimeout}
	if in != nil {
		body, err := json.Marshal(in)
		if err != nil {
			return err
		}
		rq.body, rq.contentType = bytes.NewReader(body), "application/json"
	}
	resp, err := c.send(ctx, rq)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body := io.LimitReader(resp.Body, maxAnswerBytes)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		e := &Error{Status: resp.StatusCode}
		// An answer that is not a Problem came from something in front of
		// the server, and its status is all there is to say.
		_ = json.NewDecoder(body).Decode(&e.Problem)
		return e
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := json.NewDecoder(body).Decode(out); err != nil {
		return fmt.Errorf("the server at %s sent an answer this CLI cannot read: %w", c.Server, err)
	}
	return nil
}

// namespacePath returns the address of a namespace, or of something below
// it. An empty name is the caller's own.
func namespacePath(namespace string, below ...string) string {
	if namespace == "" {
		namespace = OwnNamespace
	}
	p := NamespacesPath + "/" + url.PathEscape(namespace)
	for _, part := range below {
		p += "/" + url.PathEscape(part)
	}
	return p
}

func withQuery(path string, q url.Values) string {
	for name, values := range q {
		if len(values) == 1 && (values[0] == "" || values[0] == "0") {
			delete(q, name)
		}
	}
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// Account returns the caller's own account.
func (c *Client) Account(ctx context.Context) (Account, error) {
	var out Account
	return out, c.rest(ctx, http.MethodGet, AccountPath, nil, &out)
}

// Tokens lists the caller's access tokens that still work, without their
// secrets.
func (c *Client) Tokens(ctx context.Context) (Tokens, error) {
	var out Tokens
	return out, c.rest(ctx, http.MethodGet, AccountPath+"/tokens", nil, &out)
}

// CreateToken makes an access token. The answer's Secret is the token, and
// it is not sent again.
func (c *Client) CreateToken(ctx context.Context, n NewToken) (CreatedToken, error) {
	var out CreatedToken
	return out, c.rest(ctx, http.MethodPost, AccountPath+"/tokens", n, &out)
}

// RevokeToken ends one of the caller's access tokens.
func (c *Client) RevokeToken(ctx context.Context, id int64) error {
	return c.rest(ctx, http.MethodDelete, AccountPath+"/tokens/"+itoa(id), nil, nil)
}

// CloseSignIn signs one of the caller's machines out.
func (c *Client) CloseSignIn(ctx context.Context, id int64) error {
	return c.rest(ctx, http.MethodDelete, AccountPath+"/sign-ins/"+itoa(id), nil, nil)
}

// DecideSignIn approves or denies a CLI that asked to sign in as the
// caller.
func (c *Client) DecideSignIn(ctx context.Context, d SignInDecision) error {
	return c.rest(ctx, http.MethodPost, AccountPath+"/sign-ins", d, nil)
}

// CloseOtherSessions signs the caller out of every browser but the one the
// request came from.
func (c *Client) CloseOtherSessions(ctx context.Context) error {
	return c.rest(ctx, http.MethodDelete, AccountPath+"/sessions", nil, nil)
}

// ChangePassword sets the caller's password.
func (c *Client) ChangePassword(ctx context.Context, p NewPassword) error {
	return c.rest(ctx, http.MethodPut, AccountPath+"/password", p, nil)
}

// Relays lists a namespace's relays, the one that connected last first.
func (c *Client) Relays(ctx context.Context, namespace string) (Relays, error) {
	var out Relays
	return out, c.rest(ctx, http.MethodGet, namespacePath(namespace, "relays"), nil, &out)
}

// Relay returns one relay with its servers.
func (c *Client) Relay(ctx context.Context, namespace, relay string) (RelayDetail, error) {
	var out RelayDetail
	return out, c.rest(ctx, http.MethodGet, namespacePath(namespace, "relays", relay), nil, &out)
}

// DisconnectRelay ends the connection of one of a namespace's relays. The
// relay stays remembered.
func (c *Client) DisconnectRelay(ctx context.Context, namespace, relay string) error {
	return c.rest(ctx, http.MethodPost, namespacePath(namespace, "relays", relay, "disconnect"), nil, nil)
}

// ForgetRelay removes a relay with the connections that use it.
func (c *Client) ForgetRelay(ctx context.Context, namespace, relay string) error {
	return c.rest(ctx, http.MethodDelete, namespacePath(namespace, "relays", relay), nil, nil)
}

// Namespace returns what a namespace holds. An empty name is the caller's
// own, here and in every method that takes one.
func (c *Client) Namespace(ctx context.Context, namespace string) (Namespace, error) {
	var out Namespace
	return out, c.rest(ctx, http.MethodGet, namespacePath(namespace), nil, &out)
}

// Namespaces lists the namespaces the caller is in: their own, then the
// shared ones.
func (c *Client) Namespaces(ctx context.Context) (Namespaces, error) {
	var out Namespaces
	return out, c.rest(ctx, http.MethodGet, NamespacesPath, nil, &out)
}

// AddNamespace makes a shared namespace.
func (c *Client) AddNamespace(ctx context.Context, n NewNamespace) (NamespaceRef, error) {
	var out NamespaceRef
	return out, c.rest(ctx, http.MethodPost, NamespacesPath, n, &out)
}

// RemoveNamespace removes a shared namespace with everything it holds.
func (c *Client) RemoveNamespace(ctx context.Context, namespace string) error {
	return c.rest(ctx, http.MethodDelete, namespacePath(namespace), nil, nil)
}

// Members lists a shared namespace's members and, for a caller who runs
// it, the invitations that wait.
func (c *Client) Members(ctx context.Context, namespace string) (Members, error) {
	var out Members
	return out, c.rest(ctx, http.MethodGet, namespacePath(namespace, "members"), nil, &out)
}

// Invite invites whoever has a username to a shared namespace.
func (c *Client) Invite(ctx context.Context, namespace string, n NewInvitation) error {
	return c.rest(ctx, http.MethodPost, namespacePath(namespace, "invitations"), n, nil)
}

// WithdrawInvitation takes back an invitation of a shared namespace.
func (c *Client) WithdrawInvitation(ctx context.Context, namespace string, id int64) error {
	return c.rest(ctx, http.MethodDelete, namespacePath(namespace, "invitations", itoa(id)), nil, nil)
}

// SetMemberRole gives a member of a shared namespace a role.
func (c *Client) SetMemberRole(ctx context.Context, namespace, username, role string) error {
	return c.rest(ctx, http.MethodPatch, namespacePath(namespace, "members", username), MemberChange{Role: role}, nil)
}

// RemoveMember takes somebody else out of a shared namespace.
func (c *Client) RemoveMember(ctx context.Context, namespace, username string) error {
	return c.rest(ctx, http.MethodDelete, namespacePath(namespace, "members", username), nil, nil)
}

// LeaveNamespace takes the caller out of a shared namespace.
func (c *Client) LeaveNamespace(ctx context.Context, namespace string) error {
	return c.rest(ctx, http.MethodDelete, namespacePath(namespace, "membership"), nil, nil)
}

// Groups lists a shared namespace's groups, each with who is in it.
func (c *Client) Groups(ctx context.Context, namespace string) (Groups, error) {
	var out Groups
	return out, c.rest(ctx, http.MethodGet, namespacePath(namespace, "groups"), nil, &out)
}

// AddGroup makes a group in a shared namespace, with nobody in it.
func (c *Client) AddGroup(ctx context.Context, namespace, name string) (Group, error) {
	var out Group
	return out, c.rest(ctx, http.MethodPost, namespacePath(namespace, "groups"), NewGroup{Name: name}, &out)
}

// RemoveGroup removes a group of a shared namespace.
func (c *Client) RemoveGroup(ctx context.Context, namespace, group string) error {
	return c.rest(ctx, http.MethodDelete, namespacePath(namespace, "groups", group), nil, nil)
}

// AddGroupMember puts a member of a shared namespace in one of its groups.
func (c *Client) AddGroupMember(ctx context.Context, namespace, group, username string) error {
	return c.rest(ctx, http.MethodPut, namespacePath(namespace, "groups", group, "members", username), nil, nil)
}

// RemoveGroupMember takes a member out of a group.
func (c *Client) RemoveGroupMember(ctx context.Context, namespace, group, username string) error {
	return c.rest(ctx, http.MethodDelete, namespacePath(namespace, "groups", group, "members", username), nil, nil)
}

// Policies lists who each rack of a shared namespace is given to.
func (c *Client) Policies(ctx context.Context, namespace string) (Policies, error) {
	var out Policies
	return out, c.rest(ctx, http.MethodGet, namespacePath(namespace, "policies"), nil, &out)
}

// policyPath is the address of what a rack is given to.
func policyPath(namespace, rack string, to Grantee) string {
	switch {
	case to.Group != "":
		return namespacePath(namespace, "policies", rack, "groups", to.Group)
	case to.Member != "":
		return namespacePath(namespace, "policies", rack, "members", to.Member)
	}
	return namespacePath(namespace, "policies", rack, "everyone")
}

// GiveRack gives a rack of a shared namespace to all its members, to one
// of its groups, or to one of its members.
func (c *Client) GiveRack(ctx context.Context, namespace, rack string, to Grantee) error {
	return c.rest(ctx, http.MethodPut, policyPath(namespace, rack, to), nil, nil)
}

// TakeRack takes back what GiveRack gave.
func (c *Client) TakeRack(ctx context.Context, namespace, rack string, from Grantee) error {
	return c.rest(ctx, http.MethodDelete, policyPath(namespace, rack, from), nil, nil)
}

// Invitations lists the invitations that wait for the caller's answer.
func (c *Client) Invitations(ctx context.Context) (Invitations, error) {
	var out Invitations
	return out, c.rest(ctx, http.MethodGet, AccountPath+"/invitations", nil, &out)
}

// AnswerInvitation accepts or declines an invitation, and returns the
// namespace it was to.
func (c *Client) AnswerInvitation(ctx context.Context, id int64, accept bool) (NamespaceRef, error) {
	var out NamespaceRef
	return out, c.rest(ctx, http.MethodPost, AccountPath+"/invitations/"+itoa(id), InvitationAnswer{Accept: accept}, &out)
}

// Sharing returns who may make shared namespaces, for an administrator.
func (c *Client) Sharing(ctx context.Context) (Sharing, error) {
	var out Sharing
	return out, c.rest(ctx, http.MethodGet, SharingPath, nil, &out)
}

// SetSharing decides who may make shared namespaces.
func (c *Client) SetSharing(ctx context.Context, n NewSharing) error {
	return c.rest(ctx, http.MethodPut, SharingPath, n, nil)
}

// Calls lists the calls made through a namespace's connections, newest
// first.
func (c *Client) Calls(ctx context.Context, namespace string, f CallFilter) (Calls, error) {
	var out Calls
	q := url.Values{"outcome": {f.Outcome}, "q": {f.Query}, "by": {f.By}, "after": {f.After}, "limit": {strconv.Itoa(f.Limit)}}
	return out, c.rest(ctx, http.MethodGet, withQuery(namespacePath(namespace, "calls"), q), nil, &out)
}

// AddConnection adds a connection and lists its tools.
func (c *Client) AddConnection(ctx context.Context, namespace string, n NewConnection) (AddedConnection, error) {
	var out AddedConnection
	return out, c.rest(ctx, http.MethodPost, namespacePath(namespace, "connections"), n, &out)
}

// Publish publishes one of the caller's own connections, or changes what
// it says it is for.
func (c *Client) Publish(ctx context.Context, connection, description string) error {
	return c.rest(ctx, http.MethodPut, namespacePath("", "connections", connection, "publication"), Publication{Description: description}, nil)
}

// Connection returns one connection with the tools a filter chooses.
func (c *Client) Connection(ctx context.Context, namespace, connection string, f ToolFilter) (ConnectionDetail, error) {
	var out ConnectionDetail
	q := url.Values{"q": {f.Query}, "state": {f.State}, "rack": {f.Rack}, "limit": {strconv.Itoa(f.Limit)}, "offset": {strconv.Itoa(f.Offset)}}
	return out, c.rest(ctx, http.MethodGet, withQuery(namespacePath(namespace, "connections", connection), q), nil, &out)
}

// Racks lists a namespace's racks, the default first.
func (c *Client) Racks(ctx context.Context, namespace string) (Racks, error) {
	var out Racks
	return out, c.rest(ctx, http.MethodGet, namespacePath(namespace, "racks"), nil, &out)
}

// Rack returns one rack, with what each connection offers in it.
func (c *Client) Rack(ctx context.Context, namespace, rack string) (RackDetail, error) {
	var out RackDetail
	return out, c.rest(ctx, http.MethodGet, namespacePath(namespace, "racks", rack), nil, &out)
}

// RackWith returns one rack as Rack does, and with it one connection the
// rack includes and the tools of it a filter chooses, as RackConnection
// returns them: the answer's Open.
func (c *Client) RackWith(ctx context.Context, namespace, rack, connection string, f ToolFilter) (RackDetail, error) {
	var out RackDetail
	q := url.Values{"open": {connection}, "q": {f.Query}, "state": {f.State}, "limit": {strconv.Itoa(f.Limit)}, "offset": {strconv.Itoa(f.Offset)}}
	return out, c.rest(ctx, http.MethodGet, withQuery(namespacePath(namespace, "racks", rack), q), nil, &out)
}

// AddRack makes an empty rack.
func (c *Client) AddRack(ctx context.Context, namespace, name string) (Rack, error) {
	var out Rack
	return out, c.rest(ctx, http.MethodPost, namespacePath(namespace, "racks"), NewRack{Name: name}, &out)
}

// RemoveRack removes a rack and ends the access tokens made for it.
func (c *Client) RemoveRack(ctx context.Context, namespace, rack string) error {
	return c.rest(ctx, http.MethodDelete, namespacePath(namespace, "racks", rack), nil, nil)
}

// Drafts lists a namespace's drafts.
func (c *Client) Drafts(ctx context.Context, namespace string, f DraftFilter) (Drafts, error) {
	var out Drafts
	q := url.Values{"state": {f.State}, "q": {f.Query}, "limit": {strconv.Itoa(f.Limit)}, "offset": {strconv.Itoa(f.Offset)}}
	return out, c.rest(ctx, http.MethodGet, withQuery(namespacePath(namespace, "drafts"), q), nil, &out)
}

// Draft returns one draft with its steps.
func (c *Client) Draft(ctx context.Context, namespace string, id int64) (DraftDetail, error) {
	var out DraftDetail
	return out, c.rest(ctx, http.MethodGet, namespacePath(namespace, "drafts", strconv.FormatInt(id, 10)), nil, &out)
}

// ApplyDraft starts running the steps of a draft that was read at version.
// steps names the ones to run, by id. Read the draft again to see how far
// they got.
func (c *Client) ApplyDraft(ctx context.Context, namespace string, id int64, version int, steps []int64) error {
	return c.rest(ctx, http.MethodPost, namespacePath(namespace, "drafts", strconv.FormatInt(id, 10), "apply"), ApplyDraft{Version: version, Steps: steps}, nil)
}

// NoteDraft sends an open draft back to its agent with a note.
func (c *Client) NoteDraft(ctx context.Context, namespace string, id int64, note string) error {
	return c.rest(ctx, http.MethodPost, namespacePath(namespace, "drafts", strconv.FormatInt(id, 10), "note"), DraftNote{Note: note}, nil)
}

// DiscardDraft throws an open draft away.
func (c *Client) DiscardDraft(ctx context.Context, namespace string, id int64) error {
	return c.rest(ctx, http.MethodDelete, namespacePath(namespace, "drafts", strconv.FormatInt(id, 10)), nil, nil)
}

// IncludeConnection puts a connection in a rack with a starting mode, or
// sets that mode again for one the rack already has.
func (c *Client) IncludeConnection(ctx context.Context, namespace, rack, connection, mode string) error {
	return c.rest(ctx, http.MethodPut, namespacePath(namespace, "racks", rack, "connections", connection), Included{Mode: mode}, nil)
}

// ExcludeConnection takes a connection out of a rack.
func (c *Client) ExcludeConnection(ctx context.Context, namespace, rack, connection string) error {
	return c.rest(ctx, http.MethodDelete, namespacePath(namespace, "racks", rack, "connections", connection), nil, nil)
}

// RackConnection returns one connection of a rack with the tools a filter
// chooses, each with its mode there.
func (c *Client) RackConnection(ctx context.Context, namespace, rack, connection string, f ToolFilter) (RackConnection, error) {
	var out RackConnection
	q := url.Values{"q": {f.Query}, "state": {f.State}, "limit": {strconv.Itoa(f.Limit)}, "offset": {strconv.Itoa(f.Offset)}}
	return out, c.rest(ctx, http.MethodGet, withQuery(namespacePath(namespace, "racks", rack, "connections", connection), q), nil, &out)
}

// Raises lists the raises that are live in a rack.
func (c *Client) Raises(ctx context.Context, namespace, rack string) (Raises, error) {
	var out Raises
	return out, c.rest(ctx, http.MethodGet, namespacePath(namespace, "racks", rack, "raises"), nil, &out)
}

// Raise makes calls to draft or custom tools of a rack run at once for a
// while, and returns the rack's live raises.
func (c *Client) Raise(ctx context.Context, namespace, rack string, n NewRaise) (Raises, error) {
	var out Raises
	return out, c.rest(ctx, http.MethodPost, namespacePath(namespace, "racks", rack, "raises"), n, &out)
}

// Tool returns one tool of a connection by its id: everything its server
// says about it, and its mode in a rack. An empty rack is the default one.
func (c *Client) Tool(ctx context.Context, namespace, connection, rack string, tool int64) (Tool, error) {
	var out Tool
	path := namespacePath(namespace, "connections", connection, "tools", strconv.FormatInt(tool, 10))
	if rack != "" {
		path += "?" + url.Values{"rack": {rack}}.Encode()
	}
	return out, c.rest(ctx, http.MethodGet, path, nil, &out)
}

// Rule returns the rule of a tool of a connection in a rack: its versions
// and the caller's working copy.
func (c *Client) Rule(ctx context.Context, namespace, rack, connection string, tool int64) (Rule, error) {
	var out Rule
	return out, c.rest(ctx, http.MethodGet, rulePath(namespace, rack, connection, tool), nil, &out)
}

// EditRule keeps a rule as the caller's working copy for a tool in a rack,
// or takes the copy away when the rule is empty.
func (c *Client) EditRule(ctx context.Context, namespace, rack, connection string, tool int64, rule string) (RuleChecked, error) {
	var out RuleChecked
	return out, c.rest(ctx, http.MethodPut, rulePath(namespace, rack, connection, tool, "edit"), RuleText{Rule: rule}, &out)
}

// SubmitRule makes a rule the next version for a tool in a rack. A tool is
// set to a version with ChangeTools.
func (c *Client) SubmitRule(ctx context.Context, namespace, rack, connection string, tool int64, rule string) (RuleVersion, error) {
	var out RuleVersion
	return out, c.rest(ctx, http.MethodPost, rulePath(namespace, rack, connection, tool, "versions"), RuleText{Rule: rule}, &out)
}

func rulePath(namespace, rack, connection string, tool int64, more ...string) string {
	parts := append([]string{"racks", rack, "connections", connection, "tools", strconv.FormatInt(tool, 10), "rule"}, more...)
	return namespacePath(namespace, parts...)
}

// EndRaises ends the raises of the named tools in a rack, all or none, or
// every raise there when tools is empty, and returns how many it ended.
func (c *Client) EndRaises(ctx context.Context, namespace, rack string, tools []string) (int, error) {
	var out Ended
	path := namespacePath(namespace, "racks", rack, "raises")
	if len(tools) > 0 {
		path += "?" + url.Values{"tool": tools}.Encode()
	}
	return out.Ended, c.rest(ctx, http.MethodDelete, path, nil, &out)
}

// RemoveConnection removes a connection, its tools and its credential.
func (c *Client) RemoveConnection(ctx context.Context, namespace, connection string) error {
	return c.rest(ctx, http.MethodDelete, namespacePath(namespace, "connections", connection), nil, nil)
}

// SetCredential replaces how a connection signs in to its server.
func (c *Client) SetCredential(ctx context.Context, namespace, connection string, cred Credential) error {
	return c.rest(ctx, http.MethodPut, namespacePath(namespace, "connections", connection, "credential"), cred, nil)
}

// RefreshConnection lists a connection's tools again.
func (c *Client) RefreshConnection(ctx context.Context, namespace, connection string) (Refreshed, error) {
	var out Refreshed
	return out, c.rest(ctx, http.MethodPost, namespacePath(namespace, "connections", connection, "refresh"), nil, &out)
}

// ConnectionSetup returns where a hosted connection's account stands.
func (c *Client) ConnectionSetup(ctx context.Context, namespace, connection string) (Setup, error) {
	var out Setup
	return out, c.rest(ctx, http.MethodGet, namespacePath(namespace, "connections", connection, "setup"), nil, &out)
}

// SetUpConnection takes one step of a hosted connection's setup and
// returns where the account stands afterwards.
func (c *Client) SetUpConnection(ctx context.Context, namespace, connection string, step SetupStep) (Setup, error) {
	var out Setup
	return out, c.rest(ctx, http.MethodPost, namespacePath(namespace, "connections", connection, "setup"), step, &out)
}

// ChangeTools sets modes and accepts changed definitions, in one batch.
func (c *Client) ChangeTools(ctx context.Context, namespace, connection string, ch ToolChanges) (ToolsChanged, error) {
	var out ToolsChanged
	return out, c.rest(ctx, http.MethodPost, namespacePath(namespace, "connections", connection, "tools"), ch, &out)
}

// Totals returns the service's totals. It and the methods below are for
// administrators.
func (c *Client) Totals(ctx context.Context) (Totals, error) {
	var out Totals
	return out, c.rest(ctx, http.MethodGet, AdminPath, nil, &out)
}

// People lists accounts.
func (c *Client) People(ctx context.Context, f PersonFilter) (People, error) {
	var out People
	q := url.Values{"q": {f.Query}, "role": {f.Role}, "limit": {strconv.Itoa(f.Limit)}, "offset": {strconv.Itoa(f.Offset)}}
	return out, c.rest(ctx, http.MethodGet, withQuery(PeoplePath, q), nil, &out)
}

// CreatePerson creates an account.
func (c *Client) CreatePerson(ctx context.Context, n NewPerson) (Person, error) {
	var out Person
	return out, c.rest(ctx, http.MethodPost, PeoplePath, n, &out)
}

// Person returns one account, its sign-ins and its tokens.
func (c *Client) Person(ctx context.Context, id int64) (PersonDetail, error) {
	var out PersonDetail
	return out, c.rest(ctx, http.MethodGet, PeoplePath+"/"+itoa(id), nil, &out)
}

// ChangePerson changes an account and returns it as it then stands.
func (c *Client) ChangePerson(ctx context.Context, id int64, ch PersonChanges) (PersonDetail, error) {
	var out PersonDetail
	return out, c.rest(ctx, http.MethodPatch, PeoplePath+"/"+itoa(id), ch, &out)
}

// RevokeCredentials ends every session, sign-in and token of an account.
func (c *Client) RevokeCredentials(ctx context.Context, id int64) error {
	return c.rest(ctx, http.MethodDelete, PeoplePath+"/"+itoa(id)+"/credentials", nil, nil)
}

// RevokePersonToken ends one access token of an account.
func (c *Client) RevokePersonToken(ctx context.Context, id, token int64) error {
	return c.rest(ctx, http.MethodDelete, PeoplePath+"/"+itoa(id)+"/tokens/"+itoa(token), nil, nil)
}

// ClosePersonSignIn signs one machine of an account out.
func (c *Client) ClosePersonSignIn(ctx context.Context, id, signIn int64) error {
	return c.rest(ctx, http.MethodDelete, PeoplePath+"/"+itoa(id)+"/sign-ins/"+itoa(signIn), nil, nil)
}
