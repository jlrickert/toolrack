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
	"strings"
	"time"

	"github.com/jlrickert/toolrack/internal/gateway"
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
	// Unreachable, when set, is added to the error for a server that
	// cannot be reached: what the person can do about it.
	Unreachable string
}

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
	if rq.auth && c.Credential == "" {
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
	if rq.auth {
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

// PollDevice asks once whether a sign-in was approved. It returns the
// access token, or the answer's error code ("authorization_pending",
// "slow_down", "access_denied", "expired_token") with an empty token.
func (c *Client) PollDevice(ctx context.Context, deviceCode string) (token, code string, err error) {
	var answer DeviceToken
	form := url.Values{"grant_type": {DeviceGrantType}, "device_code": {deviceCode}}
	if _, err := c.call(ctx, http.MethodPost, DeviceTokenPath, form, false, &answer, http.StatusOK, http.StatusBadRequest); err != nil {
		return "", "", err
	}
	if answer.AccessToken == "" && answer.Error == "" {
		return "", "", fmt.Errorf("the server at %s sent an incomplete answer", c.Server)
	}
	return answer.AccessToken, answer.Error, nil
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
const maxMCPAnswer = 2 * gateway.MaxResponse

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
	return resp.StatusCode, body, nil
}
