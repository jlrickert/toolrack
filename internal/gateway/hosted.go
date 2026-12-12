package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// A hosted connection's tools come from a connector service: a program the
// operator runs beside toolrackd and names in its configuration. toolrackd
// speaks one small protocol to every such service and knows nothing else
// about any of them. What a service says is an upstream's own text: it is
// bounded, stored and shown, and never interpreted.
//
// The protocol, below the service's address, with the operator's secret as
// a bearer token:
//
//	GET    /v1/connector               what the connector is
//	PUT    /v1/accounts/{key}          make an account
//	GET    /v1/accounts/{key}/setup    where its setup stands
//	POST   /v1/accounts/{key}/setup    one step of the setup
//	DELETE /v1/accounts/{key}          sign out, and erase what is held
//	       /v1/accounts/{key}/mcp      the account's tools, as MCP
//
// An account is named by a key toolrackd makes. The service is never told
// whose it is.

// ConnectorConfig names one connector service.
type ConnectorConfig struct {
	// Name is what the connector is called here: lower-case letters and
	// digits, in groups joined by single hyphens.
	Name string
	// URL is the service's address. It is the operator's own, so it may be
	// a private one.
	URL string
	// Secret is sent to the service as a bearer token.
	Secret string
}

// Feature is a part of a connector that can be allowed apart from the
// rest: the tools it covers are offered only to a person allowed it.
type Feature struct {
	Name, Title, Summary string
	Tools                []string
}

// ConnectorInfo is what a connector service says it is.
type ConnectorInfo struct {
	// Name is the operator's name for it, from the configuration.
	Name string
	// Title, Summary and Warning are the service's own text. Warning is
	// what a person is to read before adding the connection.
	Title, Summary, Warning string
	Features                []Feature
	// Unreachable says the service did not answer just now, so the rest is
	// what it last said, or nothing.
	Unreachable bool
}

// Access is what one person may do with one connector.
type Access struct {
	// Use says the person may add the connector and be offered its tools.
	Use bool
	// Features names the features the person may use. All means every one.
	Features []string
	All      bool
}

// Allows reports whether a tool of feature is for the person. A tool of no
// feature needs only the connector.
func (a Access) Allows(feature string) bool {
	return a.Use && (feature == "" || a.All || slices.Contains(a.Features, feature))
}

// AccessFunc answers what a person may do with a connector.
type AccessFunc func(ctx context.Context, userID int64, connector string) (Access, error)

// What a connector service may send, and how long it may take.
const (
	maxConnectorBody   = 512 << 10
	maxConnectorText   = 2000
	maxConnectorLabel  = 120
	maxConnectorItems  = 8
	maxConnectorImage  = 256 << 10
	maxFeatures        = 16
	maxFeatureTools    = 200
	connectorTimeout   = 10 * time.Second
	describeTimeout    = 3 * time.Second
	describeFor        = time.Minute
	maxSetupFieldValue = 256
	minSetupRefresh    = 2
	maxSetupRefresh    = 60
	// setupWait is how long a setup that is waiting is watched for.
	setupWait = 10 * time.Minute
)

// DefaultSetupPoll is how often an account that is being set up is asked
// whether it has come to work.
const DefaultSetupPoll = 3 * time.Second

// connectorService is one configured connector and what it last said it is.
type connectorService struct {
	name   string
	base   *url.URL
	secret string
	client *http.Client

	mu      sync.Mutex
	info    ConnectorInfo
	read    time.Time
	hasInfo bool
}

// errConnector marks a connector service that could not be reached or did
// not answer as one.
var errConnector = errors.New("gateway: the connector service did not answer")

// Errors about hosted connections, in words for the person.
const (
	errNoConnector          = UserError("There is no such hosted service here.")
	errConnectorOff         = UserError("This hosted service is not turned on for you. Ask the administrator of this server.")
	errConnectorUnreachable = UserError("The service behind this connection did not answer. Try again in a moment.")
	errConnectorTaken       = UserError("You have already added a connection from that hosted service.")
)

// CheckConnector reports whether c can be a connector service's
// configuration, in words for the operator.
func CheckConnector(c ConnectorConfig) error {
	_, err := newConnector(c)
	return err
}

func newConnector(c ConnectorConfig) (*connectorService, error) {
	if !connectionName.MatchString(c.Name) || len(c.Name) > maxNameLen {
		return nil, fmt.Errorf("%q cannot name a connector: use lower-case letters and digits, in groups joined by single hyphens", c.Name)
	}
	u, err := url.Parse(strings.TrimRight(c.URL, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("the address of the connector %q must be an http or https URL", c.Name)
	}
	if c.Secret == "" {
		return nil, fmt.Errorf("the connector %q has no secret", c.Name)
	}
	return &connectorService{name: c.Name, base: u, secret: c.Secret, client: &http.Client{
		Timeout: connectorTimeout,
		// The service's address is the operator's word. Where it would
		// send toolrackd next is not.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// newConnectors keeps the configured connector services by name. One that
// cannot be used is left out and logged: the daemon checks its
// configuration before it gets here.
func (s *Service) newConnectors(configs []ConnectorConfig) {
	for _, c := range configs {
		svc, err := newConnector(c)
		if err != nil {
			s.log.Error("gateway: a connector is not configured as one can be", "error", err)
			continue
		}
		s.connectors[c.Name] = svc
	}
}

// do sends one request of the protocol and decodes a JSON answer into out,
// when out is not nil. A status the protocol does not expect is
// errConnector; notFound is reported apart, for the caller to mend.
func (c *connectorService) do(ctx context.Context, method, path string, in, out any) (notFound bool, err error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return false, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base.String()+path, body)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.client.Do(req)
	if err != nil {
		return false, fmt.Errorf("%w: %w", errConnector, err)
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxConnectorBody+1))
	if err != nil {
		return false, fmt.Errorf("%w: %w", errConnector, err)
	}
	switch {
	case res.StatusCode == http.StatusNotFound:
		return true, nil
	case res.StatusCode < 200 || res.StatusCode > 299:
		return false, fmt.Errorf("%w: status %d", errConnector, res.StatusCode)
	case len(data) > maxConnectorBody:
		return false, fmt.Errorf("%w: its answer is too large", errConnector)
	case out == nil:
		return false, nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return false, fmt.Errorf("%w: %w", errConnector, err)
	}
	return false, nil
}

// cut bounds a piece of a service's text and drops what a page or the
// database cannot hold.
func cut(s string, limit int) string {
	s = strings.ToValidUTF8(clean(s), "")
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

// wireConnector is the answer to GET /v1/connector.
type wireConnector struct {
	Title    string `json:"title"`
	Summary  string `json:"summary"`
	Warning  string `json:"warning"`
	Features []struct {
		Name    string   `json:"name"`
		Title   string   `json:"title"`
		Summary string   `json:"summary"`
		Tools   []string `json:"tools"`
	} `json:"features"`
}

// describe asks the service what it is. The answer is kept for describeFor,
// so a page that lists connectors does not wait on every one each time;
// with fresh it is asked now.
func (c *connectorService) describe(ctx context.Context, now time.Time, fresh bool) (ConnectorInfo, error) {
	c.mu.Lock()
	if c.hasInfo && !fresh && now.Sub(c.read) < describeFor {
		info := c.info
		c.mu.Unlock()
		return info, nil
	}
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, describeTimeout)
	defer cancel()
	var w wireConnector
	if _, err := c.do(ctx, http.MethodGet, "/v1/connector", nil, &w); err != nil {
		c.mu.Lock()
		info := c.info
		c.mu.Unlock()
		info.Name, info.Unreachable = c.name, true
		if info.Title == "" {
			info.Title = c.name
		}
		return info, err
	}
	info := ConnectorInfo{Name: c.name, Title: cut(w.Title, maxConnectorLabel), Summary: cut(w.Summary, maxConnectorText), Warning: cut(w.Warning, maxConnectorText)}
	if info.Title == "" {
		info.Title = c.name
	}
	for _, f := range w.Features {
		if len(info.Features) == maxFeatures {
			break
		}
		// A feature is named in configuration and in addresses, so its name
		// is held to the same form as a connection's.
		if !connectionName.MatchString(f.Name) || len(f.Name) > maxNameLen {
			continue
		}
		feature := Feature{Name: f.Name, Title: cut(f.Title, maxConnectorLabel), Summary: cut(f.Summary, maxConnectorText)}
		if feature.Title == "" {
			feature.Title = f.Name
		}
		for _, tool := range f.Tools {
			if len(feature.Tools) < maxFeatureTools && storableName(tool) {
				feature.Tools = append(feature.Tools, tool)
			}
		}
		info.Features = append(info.Features, feature)
	}
	c.mu.Lock()
	c.info, c.read, c.hasInfo = info, now, true
	c.mu.Unlock()
	return info, nil
}

// Connectors lists the configured connectors by name, each as its service
// describes it.
func (s *Service) Connectors(ctx context.Context) []ConnectorInfo {
	names := make([]string, 0, len(s.connectors))
	for name := range s.connectors {
		names = append(names, name)
	}
	slices.Sort(names)
	out := make([]ConnectorInfo, 0, len(names))
	for _, name := range names {
		info, err := s.connectors[name].describe(ctx, s.clock.Now(), false)
		if err != nil {
			s.log.Warn("gateway: a connector service did not describe itself", "connector", name, "error", err)
		}
		out = append(out, info)
	}
	return out
}

// AccessTo answers what a person may do with a connector. With nobody to
// ask, whatever the operator configured is for everyone.
func (s *Service) AccessTo(ctx context.Context, userID int64, connector string) (Access, error) {
	if _, ok := s.connectors[connector]; !ok {
		return Access{}, nil
	}
	if s.access == nil {
		return Access{Use: true, All: true}, nil
	}
	a, err := s.access(ctx, userID, connector)
	if err != nil {
		return Access{}, fmt.Errorf("gateway: ask who may use the connector %q: %w", connector, err)
	}
	return a, nil
}

// permitted reports which of tools are for the person: every tool that is
// not a connector's, and a connector's when the person is allowed it and
// the feature it was listed under.
func (s *Service) permitted(ctx context.Context, userID int64, tools []Tool) ([]Tool, error) {
	asked := map[string]Access{}
	out := tools[:0]
	for _, t := range tools {
		if t.Connector == "" {
			out = append(out, t)
			continue
		}
		a, ok := asked[t.Connector]
		if !ok {
			var err error
			if a, err = s.AccessTo(ctx, userID, t.Connector); err != nil {
				return nil, err
			}
			asked[t.Connector] = a
		}
		if a.Allows(t.Feature) {
			out = append(out, t)
		}
	}
	return out, nil
}

// ConnectorOffer is a connector a person may add, and the connection that
// already uses it, if there is one.
type ConnectorOffer struct {
	ConnectorInfo
	ConnectionID   int64
	ConnectionName string
}

// ConnectorOffers lists the connectors a person may use. It reads the
// database only when there is one.
func (s *Service) ConnectorOffers(ctx context.Context, userID int64) ([]ConnectorOffer, error) {
	var out []ConnectorOffer
	for _, info := range s.Connectors(ctx) {
		a, err := s.AccessTo(ctx, userID, info.Name)
		if err != nil {
			return nil, err
		}
		if a.Use {
			out = append(out, ConnectorOffer{ConnectorInfo: info})
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT c.connector, c.id, c.name FROM toolrack.connections c
		JOIN toolrack.namespaces ns ON ns.id = c.namespace_id WHERE ns.user_id = $1 AND c.kind = $2`, userID, KindHosted)
	if err != nil {
		return nil, fmt.Errorf("gateway: list the hosted connections of user %d: %w", userID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var connector, name string
		var id int64
		if err := rows.Scan(&connector, &id, &name); err != nil {
			return nil, fmt.Errorf("gateway: list the hosted connections of user %d: %w", userID, err)
		}
		for i := range out {
			if out[i].Name == connector {
				out[i].ConnectionID, out[i].ConnectionName = id, name
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("gateway: list the hosted connections of user %d: %w", userID, err)
	}
	return out, nil
}

// accountPath is where an account lives on its service.
func accountPath(key string) string { return "/v1/accounts/" + url.PathEscape(key) }

// AddHostedConnection adds a connection to a connector, for a person
// allowed it, and makes its account on the service. The account is set up
// afterwards, on the connection's page.
func (s *Service) AddHostedConnection(ctx context.Context, userID int64, name, connector string) (Connection, error) {
	if err := checkName(name); err != nil {
		return Connection{}, err
	}
	svc, ok := s.connectors[connector]
	if !ok {
		return Connection{}, errNoConnector
	}
	a, err := s.AccessTo(ctx, userID, connector)
	if err != nil {
		return Connection{}, err
	}
	if !a.Use {
		// The same answer as for a connector that is not there: what the
		// administrator keeps for others is not this person's to learn.
		return Connection{}, errNoConnector
	}
	// What a connector reaches is a person's own account somewhere, so it
	// goes only to that person's own namespace.
	var nsID int64
	if err := s.pool.QueryRow(ctx, `SELECT id FROM toolrack.namespaces WHERE user_id = $1`, userID).Scan(&nsID); err != nil {
		return Connection{}, fmt.Errorf("gateway: find the namespace of user %d: %w", userID, err)
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return Connection{}, fmt.Errorf("gateway: make an account key: %w", err)
	}
	key := hex.EncodeToString(raw)
	// The account first: a connection whose service has never heard of it
	// would be a page that cannot be set up.
	if _, err := svc.do(ctx, http.MethodPut, accountPath(key), nil, nil); err != nil {
		s.log.Warn("gateway: making an account on a connector service failed", "connector", connector, "error", err)
		return Connection{}, errConnectorUnreachable
	}
	id, err := s.insertConnection(ctx, nsID, newRow{name: name, kind: KindHosted, connector: connector, account: key})
	if err != nil {
		// Nothing here names the account, so the service is told to forget it.
		s.forgetAccount(ctx, svc, key)
		return Connection{}, err
	}
	return s.Connection(ctx, nsID, id)
}

// forgetAccount tells a service to erase an account that no connection
// will name. Nobody is waiting for it.
func (s *Service) forgetAccount(ctx context.Context, svc *connectorService, key string) {
	owed, cancel := context.WithTimeout(context.WithoutCancel(ctx), owedTimeout)
	defer cancel()
	if _, err := svc.do(owed, http.MethodDelete, accountPath(key), nil, nil); err != nil {
		s.log.Warn("gateway: an account on a connector service was left behind", "connector", svc.name, "error", err)
	}
}

// hostedAccount returns the service and account key of a hosted connection
// of the namespace. svc is nil when the operator no longer configures the
// connector.
func (s *Service) hostedAccount(ctx context.Context, nsID, connectionID int64) (svc *connectorService, connector, key string, err error) {
	err = s.pool.QueryRow(ctx, `SELECT c.connector, c.account_key FROM toolrack.connections c
		WHERE `+canUse+` AND c.id = $2 AND c.kind = $3`, nsID, connectionID, KindHosted).Scan(&connector, &key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", "", ErrNotFound
	}
	if err != nil {
		return nil, "", "", fmt.Errorf("gateway: read the account of connection %d: %w", connectionID, err)
	}
	return s.connectors[connector], connector, key, nil
}

// eraseHosted erases a hosted connection's account on its service, before
// the connection is removed. A service that does not answer keeps the
// connection: its owner is told to try again, and is not told that what
// the service holds is gone when it is not.
func (s *Service) eraseHosted(ctx context.Context, nsID, connectionID int64) error {
	svc, connector, key, err := s.hostedAccount(ctx, nsID, connectionID)
	if errors.Is(err, ErrNotFound) {
		// Not a hosted connection, or not this namespace's: the caller's
		// own statement says which.
		return nil
	}
	if err != nil {
		return err
	}
	if svc == nil {
		// The operator took the connector away: there is nothing to reach.
		return nil
	}
	if _, err := svc.do(ctx, http.MethodDelete, accountPath(key), nil, nil); err != nil {
		s.log.Warn("gateway: erasing an account on a connector service failed", "connector", connector, "connection", connectionID, "error", err)
		return UserError("The service behind this connection did not answer, so what it holds for you could not be erased. The connection is kept. Try again in a moment.")
	}
	return nil
}

// The states of a hosted connection's setup.
const (
	// SetupNeeded: the person has something to do.
	SetupNeeded = "needed"
	// SetupWaiting: the service is waiting, for the person or for the
	// account it reaches.
	SetupWaiting = "waiting"
	// SetupReady: the account works.
	SetupReady = "ready"
	// SetupFailed: it does not, and the message says why.
	SetupFailed = "failed"
	// SetupOff: the person is not allowed the connector. The service was
	// not asked.
	SetupOff = "off"
	// SetupUnreachable: the service did not answer.
	SetupUnreachable = "unreachable"
)

// The kinds of thing a setup shows.
const (
	ShowText  = "text"
	ShowCode  = "code"
	ShowImage = "image"
)

// Setup is where a hosted connection's account stands and what its person
// can do next, as the service put it. Every string in it is the service's.
type Setup struct {
	State, Message string
	Show           []SetupItem
	// Form is what the service asks for, or nil.
	Form    *SetupForm
	Actions []SetupAction
	// RefreshSeconds is how soon to ask again, or zero for not at all.
	RefreshSeconds int
}

// SetupItem is one thing to show: a line of text, a code to copy or type,
// or a PNG image.
type SetupItem struct {
	Kind, Label, Text string
	// Image is the PNG, for ShowImage.
	Image []byte
}

// SetupForm is fields to fill and the action that takes them.
type SetupForm struct {
	Action, Submit string
	Fields         []SetupField
}

// SetupField is one field of a form.
type SetupField struct {
	Name, Label, Hint string
	// Kind is "text" or "tel".
	Kind     string
	Required bool
}

// SetupAction is something the person can press.
type SetupAction struct {
	Name, Label string
	// Confirm, when set, is asked before the action is sent.
	Confirm string
	Danger  bool
}

// wireSetup is the service's setup document.
type wireSetup struct {
	State   string `json:"state"`
	Message string `json:"message"`
	Show    []struct {
		Kind  string `json:"kind"`
		Label string `json:"label"`
		Text  string `json:"text"`
		// Data is a PNG, in base64.
		Data []byte `json:"data"`
	} `json:"show"`
	Form *struct {
		Action string `json:"action"`
		Submit string `json:"submit"`
		Fields []struct {
			Name     string `json:"name"`
			Label    string `json:"label"`
			Hint     string `json:"hint"`
			Kind     string `json:"kind"`
			Required bool   `json:"required"`
		} `json:"fields"`
	} `json:"form"`
	Actions []struct {
		Name    string `json:"name"`
		Label   string `json:"label"`
		Confirm string `json:"confirm"`
		Danger  bool   `json:"danger"`
	} `json:"actions"`
	RefreshSeconds int `json:"refresh_seconds"`
}

// pngMagic is how a PNG begins.
var pngMagic = []byte("\x89PNG\r\n\x1a\n")

// readSetup turns a service's document into what a page may show. What is
// out of bounds, or of a kind this protocol does not have, is left out.
func readSetup(w wireSetup) Setup {
	out := Setup{State: w.State, Message: cut(w.Message, maxConnectorText)}
	switch w.State {
	case SetupNeeded, SetupWaiting, SetupReady, SetupFailed:
	default:
		out.State = SetupFailed
	}
	for _, item := range w.Show {
		if len(out.Show) == maxConnectorItems {
			break
		}
		it := SetupItem{Kind: item.Kind, Label: cut(item.Label, maxConnectorLabel)}
		switch item.Kind {
		case ShowText:
			it.Text = cut(item.Text, maxConnectorText)
		case ShowCode:
			it.Text = cut(item.Text, maxConnectorLabel)
		case ShowImage:
			if len(item.Data) == 0 || len(item.Data) > maxConnectorImage || !bytes.HasPrefix(item.Data, pngMagic) {
				continue
			}
			it.Image = item.Data
		default:
			continue
		}
		out.Show = append(out.Show, it)
	}
	if f := w.Form; f != nil && actionName(f.Action) {
		form := &SetupForm{Action: f.Action, Submit: cut(f.Submit, maxConnectorLabel)}
		if form.Submit == "" {
			form.Submit = "Continue"
		}
		for _, field := range f.Fields {
			if len(form.Fields) == maxConnectorItems || !actionName(field.Name) {
				continue
			}
			kind := "text"
			if field.Kind == "tel" {
				kind = "tel"
			}
			label := cut(field.Label, maxConnectorLabel)
			if label == "" {
				label = field.Name
			}
			form.Fields = append(form.Fields, SetupField{Name: field.Name, Label: label, Hint: cut(field.Hint, maxConnectorText), Kind: kind, Required: field.Required})
		}
		out.Form = form
	}
	for _, a := range w.Actions {
		if len(out.Actions) == maxConnectorItems || !actionName(a.Name) {
			continue
		}
		label := cut(a.Label, maxConnectorLabel)
		if label == "" {
			label = a.Name
		}
		out.Actions = append(out.Actions, SetupAction{Name: a.Name, Label: label, Confirm: cut(a.Confirm, maxConnectorText), Danger: a.Danger})
	}
	// A page that asks again replaces what is on it, so one with a form to
	// fill does not: the person is typing.
	if w.RefreshSeconds > 0 && out.Form == nil {
		out.RefreshSeconds = min(max(w.RefreshSeconds, minSetupRefresh), maxSetupRefresh)
	}
	return out
}

// actionName reports whether name can name an action or a field: it goes
// into a form and back to the service, so it is held to a plain form.
func actionName(name string) bool {
	return len(name) <= maxNameLen && connectionName.MatchString(name)
}

// setup asks the service where an account stands, with a step to take
// first when step is not nil. An account the service does not know is made
// and asked about once more: a service that lost what it held starts over.
func (s *Service) setup(ctx context.Context, svc *connectorService, key string, step any) (Setup, error) {
	method := http.MethodGet
	if step != nil {
		method = http.MethodPost
	}
	var w wireSetup
	for attempt := range 2 {
		notFound, err := svc.do(ctx, method, accountPath(key)+"/setup", step, &w)
		if err != nil {
			return Setup{}, err
		}
		if !notFound {
			return readSetup(w), nil
		}
		if attempt == 0 {
			if _, err := svc.do(ctx, http.MethodPut, accountPath(key), nil, nil); err != nil {
				return Setup{}, err
			}
		}
	}
	return Setup{}, fmt.Errorf("%w: it does not keep the account it was asked to make", errConnector)
}

// hostedSetup is the common part of reading a setup and taking a step.
func (s *Service) hostedSetup(ctx context.Context, nsID, connectionID, userID int64, step any) (Setup, error) {
	svc, connector, key, err := s.hostedAccount(ctx, nsID, connectionID)
	if err != nil {
		return Setup{}, err
	}
	a, err := s.AccessTo(ctx, userID, connector)
	if err != nil {
		return Setup{}, err
	}
	if svc == nil || !a.Use {
		return Setup{State: SetupOff}, nil
	}
	out, err := s.setup(ctx, svc, key, step)
	if errors.Is(err, errConnector) {
		s.log.Warn("gateway: a connector service did not answer about a setup", "connector", connector, "connection", connectionID, "error", err)
		return Setup{State: SetupUnreachable}, nil
	}
	if err != nil {
		return Setup{}, err
	}
	return out, nil
}

// ConnectionSetup returns where a hosted connection's account stands.
// ErrNotFound is for a connection that is not a hosted one of the
// namespace. It reads, and changes nothing here.
func (s *Service) ConnectionSetup(ctx context.Context, nsID, connectionID, userID int64) (Setup, error) {
	return s.hostedSetup(ctx, nsID, connectionID, userID, nil)
}

// SetUpConnection takes one step of a hosted connection's setup: an action
// the service offered, with the fields of its form. The answer is where
// the account stands afterwards.
func (s *Service) SetUpConnection(ctx context.Context, nsID, connectionID, userID int64, action string, fields map[string]string) (Setup, error) {
	if !actionName(action) {
		return Setup{}, UserError("That is not something this connection offers.")
	}
	step := struct {
		Action string            `json:"action"`
		Fields map[string]string `json:"fields"`
	}{Action: action, Fields: map[string]string{}}
	for name, value := range fields {
		if len(step.Fields) == maxConnectorItems {
			break
		}
		if actionName(name) {
			step.Fields[name] = cut(strings.TrimSpace(value), maxSetupFieldValue)
		}
	}
	out, err := s.hostedSetup(ctx, nsID, connectionID, userID, step)
	if err != nil {
		return Setup{}, err
	}
	// Whatever the step did, the tools are whatever the account now has.
	s.drop(connectionID)
	switch out.State {
	case SetupReady:
		s.noticed(connectionID)
	case SetupWaiting:
		// The rest happens somewhere else: on a phone, or at the far side.
		// The step that started it is what lists the tools when it ends.
		s.await(nsID, connectionID)
	}
	return out, nil
}

// await asks a hosted connection's service, for a while, whether the
// account that is being set up has come to work, and lists its tools when
// it has. Nobody waits for it, and one runs at a time for a connection.
func (s *Service) await(nsID, connectionID int64) {
	s.mu.Lock()
	if _, running := s.awaiting[connectionID]; running {
		s.mu.Unlock()
		return
	}
	s.awaiting[connectionID] = struct{}{}
	s.mu.Unlock()
	done := func() {
		s.mu.Lock()
		delete(s.awaiting, connectionID)
		s.mu.Unlock()
	}
	if !s.spawn(func() {
		defer done()
		ctx, cancel := context.WithTimeout(s.ctx, setupWait)
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(s.setupPoll):
			}
			svc, _, key, err := s.hostedAccount(ctx, nsID, connectionID)
			if err != nil || svc == nil {
				// Removed meanwhile, or no longer configured.
				return
			}
			out, err := s.setup(ctx, svc, key, nil)
			switch {
			case err != nil:
				// It may answer the next time.
			case out.State == SetupReady:
				s.noticed(connectionID)
				return
			case out.State != SetupWaiting:
				return
			}
		}
	}) {
		done()
	}
}

// resume watches, once at start, every hosted connection whose tools were
// never listed. The watcher of a setup lives in memory, so a sign-in that
// ended while toolrackd was not running would otherwise list nothing until
// its person asked.
func (s *Service) resume() {
	ctx, cancel := context.WithTimeout(s.ctx, owedTimeout)
	defer cancel()
	rows, err := s.pool.Query(ctx, `SELECT c.id, c.namespace_id FROM toolrack.connections c
		WHERE c.kind = '`+KindHosted+`' AND c.listed_at IS NULL`)
	if err != nil {
		if s.ctx.Err() == nil {
			s.log.Warn("gateway: reading the hosted connections not yet listed failed", "error", err)
		}
		return
	}
	type waiting struct{ id, ns int64 }
	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (waiting, error) {
		var w waiting
		return w, row.Scan(&w.id, &w.ns)
	})
	if err != nil {
		if s.ctx.Err() == nil {
			s.log.Warn("gateway: reading the hosted connections not yet listed failed", "error", err)
		}
		return
	}
	for _, w := range found {
		s.await(w.ns, w.id)
	}
}

// hosted is a session to a hosted connection's account: an MCP session,
// and the service to ask which feature each tool belongs to.
type hosted struct {
	serverSession
	svc *connectorService
	now func() time.Time
}

// featured is a session whose tools belong to features.
type featured interface {
	// features maps each tool that belongs to a feature to it, as the
	// service says just now.
	features(ctx context.Context) (map[string]string, error)
}

func (h *hosted) features(ctx context.Context) (map[string]string, error) {
	info, err := h.svc.describe(ctx, h.now(), true)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, f := range info.Features {
		for _, tool := range f.Tools {
			// A tool two features claim is in the first: each tool has one
			// switch.
			if _, taken := out[tool]; !taken {
				out[tool] = f.Name
			}
		}
	}
	return out, nil
}

// dialHosted opens the MCP session to a hosted connection's account.
func (s *Service) dialHosted(ctx context.Context, t dialTarget) (serverSession, error) {
	svc, ok := s.connectors[t.connector]
	if !ok {
		return nil, fromUpstream(fmt.Errorf("%w: the connector %q is not configured", errConnector, t.connector))
	}
	endpoint := *svc.base
	endpoint.Path += accountPath(t.account) + "/mcp"
	client := &http.Client{
		Transport: &upstreamTransport{
			base:       &http.Transport{ResponseHeaderTimeout: s.callTimeout + headerGrace, MaxIdleConnsPerHost: 2, IdleConnTimeout: idleClose},
			endpoint:   &endpoint,
			credential: Credential{Kind: AuthBearer, Value: svc.secret},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	conn, err := s.dialMCP(ctx, t.id, &endpoint, client)
	if err != nil {
		return nil, fromUpstream(err)
	}
	return &hosted{serverSession: conn, svc: svc, now: s.clock.Now}, nil
}
