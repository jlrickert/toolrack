// Package gateway is the part of toolrackd between an agent and the MCP
// servers it uses. It keeps each user's connections to those servers, a
// catalog of the tools they offer, and the mode the user gave each tool,
// and it carries out the calls an agent makes.
//
// Three rules shape it:
//
//   - A connection, its tools, and its calls belong to one user. Every
//     query here is scoped by that user; see canUse.
//   - What an upstream server says (tool names, descriptions, schemas,
//     results, errors) is someone else's text. It is stored and passed on,
//     never interpreted, and a definition that changes is held back until
//     its owner has seen it.
//   - A connection's credential goes only to the server it is for. No
//     method returns it.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jlrickert/cli-toolkit/clock"

	"github.com/jlrickert/toolrack/internal/netguard"
	"github.com/jlrickert/toolrack/internal/secretbox"
)

// UserError is an error whose text is written for the person using toolrack
// and is safe to show them.
type UserError string

func (e UserError) Error() string { return string(e) }

// Errors a caller can tell apart.
const (
	// ErrNotFound means there is no such connection or tool for this user.
	ErrNotFound = UserError("There is no such connection or tool.")
	// ErrNoKey means a credential cannot be stored because the server has no
	// key to seal it with.
	ErrNoKey = UserError("This server cannot store credentials yet. Ask its administrator to set TOOLRACK_SECRET_KEY.")
)

// Separator joins a connection's name and a tool's name into the name an
// agent sees.
const Separator = "__"

// ReservedName is the connection name toolrack keeps for its own tools.
const ReservedName = "toolrack"

// Limits on what one user may add, and on what an upstream may send.
const (
	MaxConnections   = 50
	maxNameLen       = 32
	maxAddressLen    = 2048
	maxCredentialLen = 8192
	maxToolsListed   = 500
	maxDescription   = 64 << 10
	maxSchema        = 256 << 10
	// maxToolName is the longest tool name MCP allows.
	maxToolName = 128
)

// How a connection's credential is sent.
const (
	AuthNone   = "none"
	AuthBearer = "bearer"
	AuthHeader = "header"
)

// The modes of a tool. More arrive with drafts and shape rules.
const (
	// ModeHidden: agents do not see the tool.
	ModeHidden = "hidden"
	// ModeDirect: a call runs at once.
	ModeDirect = "direct"
)

// The outcomes of a call, as recorded.
const (
	OutcomeOK        = "ok"
	OutcomeToolError = "tool_error"
	OutcomeFailed    = "failed"
)

// KindRemote is a connection to an MCP server toolrackd reaches over HTTP.
const KindRemote = "remote"

// Connection is a source of tools that one user owns.
type Connection struct {
	ID      int64
	UserID  int64
	Name    string
	Kind    string
	Address string
	// AuthKind is how the credential is sent, and AuthHeader the header's
	// name when AuthKind is AuthHeader. The credential itself is not here.
	AuthKind, AuthHeader string
	// HasCredential reports whether one is stored.
	HasCredential bool
	CreatedAt     time.Time
	// ListedAt is when the tools were last listed, or nil. ListFailed says
	// that attempt did not work.
	ListedAt   *time.Time
	ListFailed bool
	// Tools counts the tools the server offers; Direct, those of them an
	// agent sees (Tool.Offered); Changed, those held until their owner
	// accepts a new definition.
	Tools, Direct, Changed int
}

// NewConnection describes a connection to add.
type NewConnection struct {
	Name, Address        string
	AuthKind, AuthHeader string
	// Credential is the secret to send. It is sealed before it is stored.
	Credential string
}

// Options configures a Service.
type Options struct {
	// Box seals credentials. Nil, or a box without a key, means none can be
	// stored.
	Box *secretbox.Box
	// Guard decides which addresses a connection may reach.
	Guard  netguard.Guard
	Logger *slog.Logger
	Clock  clock.Clock
	// ListTimeout and CallTimeout bound one listing and one call. Zero means
	// 20 and 50 seconds: a call has to end before the HTTP server gives up
	// on the request that carries it.
	ListTimeout, CallTimeout time.Duration
	// Version is toolrackd's version, which it tells upstream servers.
	Version string
}

// Service holds connections, the catalog, and the calls.
type Service struct {
	pool  *pgxpool.Pool
	box   *secretbox.Box
	guard netguard.Guard
	log   *slog.Logger
	clock clock.Clock

	listTimeout, callTimeout time.Duration
	version                  string

	// ctx ends when the service closes. Work nobody is waiting for runs
	// under it, and wg counts that work so Close can wait for it.
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// mu guards the fields below.
	mu sync.Mutex
	// upstreams is the open session to each connection's server.
	upstreams map[int64]*upstream
	// relisting has an entry for each connection being listed again because
	// its server said its tools changed. True means it said so once more
	// meanwhile.
	relisting map[int64]bool
	closed    bool
}

// New returns a Service on pool. Close it when done.
func New(pool *pgxpool.Pool, opts Options) *Service {
	s := &Service{
		pool: pool, box: opts.Box, guard: opts.Guard, log: opts.Logger, clock: clock.OrDefault(opts.Clock),
		listTimeout: opts.ListTimeout, callTimeout: opts.CallTimeout, version: opts.Version,
		upstreams: map[int64]*upstream{}, relisting: map[int64]bool{},
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.listTimeout <= 0 {
		s.listTimeout = 20 * time.Second
	}
	if s.callTimeout <= 0 {
		s.callTimeout = 50 * time.Second
	}
	s.spawn(s.sweep)
	return s
}

// spawn runs work nobody is waiting for, which Close waits for. It reports
// false, and runs nothing, once the service is closed.
func (s *Service) spawn(work func()) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		work()
	}()
	return true
}

// Close stops the service's own work, waits for it, and ends every open
// session to an upstream server. Nothing uses the database after it
// returns.
func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	open := s.upstreams
	s.upstreams = map[int64]*upstream{}
	s.mu.Unlock()

	s.cancel()
	s.wg.Wait()
	closeAll(open)
}

var (
	connectionName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	headerName     = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
)

// reservedHeaders are headers a credential may not be sent in, because
// toolrackd or the protocol sets them.
var reservedHeaders = map[string]bool{
	"host": true, "content-length": true, "content-type": true, "transfer-encoding": true,
	"connection": true, "accept": true, "mcp-session-id": true, "mcp-protocol-version": true,
	"last-event-id": true, "upgrade": true, "te": true, "trailer": true,
}

// checkName reports whether name can be a connection's name.
func checkName(name string) error {
	switch {
	case !connectionName.MatchString(name) || len(name) > maxNameLen:
		return UserError(fmt.Sprintf("A connection's name is lower-case letters and digits, in groups joined by single hyphens, at most %d characters.", maxNameLen))
	case name == ReservedName:
		return UserError("That name is kept for toolrack's own tools. Choose another.")
	}
	return nil
}

// checkAuth reports whether the way to send a credential is well-formed.
// It returns the header name to store.
func checkAuth(kind, header, credential string) (string, error) {
	if len(credential) > maxCredentialLen {
		return "", UserError("The credential is too long.")
	}
	if strings.ContainsAny(credential, "\r\n") {
		return "", UserError("The credential must be a single line.")
	}
	switch kind {
	case AuthNone:
		if credential != "" {
			return "", UserError("Choose how the credential is sent, or leave it empty.")
		}
		return "", nil
	case AuthBearer:
		if credential == "" {
			return "", UserError("Enter the token to send.")
		}
		return "", nil
	case AuthHeader:
		header = strings.TrimSpace(header)
		if !headerName.MatchString(header) || reservedHeaders[strings.ToLower(header)] {
			return "", UserError("Enter the name of the header the credential goes in, such as X-Api-Key.")
		}
		if credential == "" {
			return "", UserError("Enter the value to send in the header.")
		}
		return header, nil
	}
	return "", UserError("Choose how the credential is sent.")
}

const errPlainCredential = UserError("A credential is sent only over https. Use an https address, or leave the credential out.")

// mayCarryCredential reports whether a credential may be sent to address:
// over https, or over http to a literal address the administrator allowed,
// which is how a server on the same machine or network is reached.
func (s *Service) mayCarryCredential(address *url.URL) bool {
	if address.Scheme == "https" {
		return true
	}
	host := address.Hostname()
	if host == "localhost" {
		host = "127.0.0.1"
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	for _, p := range s.guard.Allow {
		if p.Contains(addr.Unmap()) {
			return true
		}
	}
	return false
}

// binding names the row a sealed credential belongs to.
func binding(connectionID, userID int64) string {
	return fmt.Sprintf("connection:%d:user:%d", connectionID, userID)
}

const connectionColumns = `c.id, c.user_id, c.name, c.kind, c.address, c.auth_kind, c.auth_header,
	c.credential IS NOT NULL, c.created_at, c.listed_at, c.list_failed,
	(SELECT count(*) FROM toolrack.tools t WHERE t.connection_id = c.id AND t.missing_at IS NULL),
	(SELECT count(*) FROM toolrack.tools t WHERE t.connection_id = c.id AND ` + sqlOffered + `),
	(SELECT count(*) FROM toolrack.tools t WHERE t.connection_id = c.id AND t.missing_at IS NULL
		AND t.hash <> t.accepted_hash)`

func scanConnection(row pgx.Row) (Connection, error) {
	var c Connection
	err := row.Scan(&c.ID, &c.UserID, &c.Name, &c.Kind, &c.Address, &c.AuthKind, &c.AuthHeader,
		&c.HasCredential, &c.CreatedAt, &c.ListedAt, &c.ListFailed, &c.Tools, &c.Direct, &c.Changed)
	if errors.Is(err, pgx.ErrNoRows) {
		return Connection{}, ErrNotFound
	}
	return c, err
}

// canUse is the one place that says which connections a user may use: the
// ones they own. It is a condition on toolrack.connections aliased c, with
// the user as parameter $1.
const canUse = `c.user_id = $1`

// Connections lists a user's connections by name.
func (s *Service) Connections(ctx context.Context, userID int64) ([]Connection, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+connectionColumns+` FROM toolrack.connections c WHERE `+canUse+` ORDER BY c.name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Connection
	for rows.Next() {
		c, err := scanConnection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Connection returns one of a user's connections, or ErrNotFound.
func (s *Service) Connection(ctx context.Context, userID, id int64) (Connection, error) {
	return scanConnection(s.pool.QueryRow(ctx,
		`SELECT `+connectionColumns+` FROM toolrack.connections c WHERE `+canUse+` AND c.id = $2`, userID, id))
}

// CreateConnection adds a connection for a user. It does not reach the
// server; call Refresh to list its tools.
func (s *Service) CreateConnection(ctx context.Context, userID int64, n NewConnection) (Connection, error) {
	n.Name = strings.TrimSpace(n.Name)
	n.Address = strings.TrimSpace(n.Address)
	if err := checkName(n.Name); err != nil {
		return Connection{}, err
	}
	if len(n.Address) > maxAddressLen {
		return Connection{}, UserError("The address is too long.")
	}
	address, err := netguard.CheckURL(n.Address)
	if err != nil {
		return Connection{}, UserError(upperFirst(err.Error()) + ".")
	}
	header, err := checkAuth(n.AuthKind, n.AuthHeader, n.Credential)
	if err != nil {
		return Connection{}, err
	}
	if n.Credential != "" && !s.mayCarryCredential(address) {
		return Connection{}, errPlainCredential
	}
	if n.Credential != "" && !s.box.HasKey() {
		return Connection{}, ErrNoKey
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Connection{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Serialize a user's additions, so the limit holds.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM toolrack.users WHERE id = $1 FOR UPDATE`, userID); err != nil {
		return Connection{}, err
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM toolrack.connections WHERE user_id = $1`, userID).Scan(&count); err != nil {
		return Connection{}, err
	}
	if count >= MaxConnections {
		return Connection{}, UserError(fmt.Sprintf("You have %d connections, which is the most one person can have. Remove one first.", MaxConnections))
	}

	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO toolrack.connections (user_id, name, kind, address, auth_kind, auth_header)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`, userID, n.Name, KindRemote, n.Address, n.AuthKind, header).Scan(&id)
	if isUnique(err) {
		return Connection{}, UserError("You already have a connection with that name. Choose another.")
	}
	if err != nil {
		return Connection{}, err
	}
	if n.Credential != "" {
		// The sealed value is bound to the row, so it needs the row's id.
		sealed, keyID, err := s.box.Seal(n.Credential, binding(id, userID))
		if err != nil {
			return Connection{}, err
		}
		if _, err := tx.Exec(ctx, `UPDATE toolrack.connections SET credential = $2, key_id = $3 WHERE id = $1`, id, sealed, keyID); err != nil {
			return Connection{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Connection{}, err
	}
	return s.Connection(ctx, userID, id)
}

// SetCredential replaces how a connection signs in to its server. An empty
// credential with AuthNone removes it.
func (s *Service) SetCredential(ctx context.Context, userID, id int64, kind, header, credential string) error {
	header, err := checkAuth(kind, header, credential)
	if err != nil {
		return err
	}
	var sealed []byte
	var keyID string
	if credential != "" {
		if !s.box.HasKey() {
			return ErrNoKey
		}
		c, err := s.Connection(ctx, userID, id)
		if err != nil {
			return err
		}
		if address, err := netguard.CheckURL(c.Address); err != nil || !s.mayCarryCredential(address) {
			return errPlainCredential
		}
		if sealed, keyID, err = s.box.Seal(credential, binding(id, userID)); err != nil {
			return err
		}
	}
	tag, err := s.pool.Exec(ctx, `UPDATE toolrack.connections c
		SET auth_kind = $3, auth_header = $4, credential = $5, key_id = $6
		WHERE `+canUse+` AND c.id = $2`, userID, id, kind, header, sealed, keyID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	// The open session signed in the old way.
	s.drop(id)
	return nil
}

// RemoveConnection deletes a connection and its tools.
func (s *Service) RemoveConnection(ctx context.Context, userID, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM toolrack.connections c WHERE `+canUse+` AND c.id = $2`, userID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	s.drop(id)
	return nil
}

// CanStoreCredentials reports whether the server has a key to seal a
// credential with.
func (s *Service) CanStoreCredentials() bool { return s.box.HasKey() }

// Counts are totals for the whole service. They name no user and no tool.
type Counts struct {
	Connections, Tools int
	// Calls is the number of calls in the last day.
	Calls int
}

// Counts returns totals for the status page.
func (s *Service) Counts(ctx context.Context) (Counts, error) {
	var c Counts
	err := s.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM toolrack.connections),
		(SELECT count(*) FROM toolrack.tools WHERE missing_at IS NULL),
		(SELECT count(*) FROM toolrack.calls WHERE called_at > $1)`,
		s.clock.Now().Add(-24*time.Hour)).Scan(&c.Connections, &c.Tools, &c.Calls)
	return c, err
}

// Reseal seals again, with the current key, every credential an older key
// sealed. It returns how many it changed.
func (s *Service) Reseal(ctx context.Context) (int, error) {
	if !s.box.HasKey() {
		return 0, secretbox.ErrNoKey
	}
	rows, err := s.pool.Query(ctx, `SELECT id, user_id, credential, key_id FROM toolrack.connections
		WHERE credential IS NOT NULL AND key_id <> $1`, s.box.KeyID())
	if err != nil {
		return 0, err
	}
	type sealedRow struct {
		id, userID int64
		sealed     []byte
		keyID      string
	}
	var old []sealedRow
	for rows.Next() {
		var r sealedRow
		if err := rows.Scan(&r.id, &r.userID, &r.sealed, &r.keyID); err != nil {
			rows.Close()
			return 0, err
		}
		old = append(old, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	changed := 0
	for _, r := range old {
		plain, err := s.box.Open(r.sealed, r.keyID, binding(r.id, r.userID))
		if err != nil {
			return changed, fmt.Errorf("gateway: connection %d: %w", r.id, err)
		}
		sealed, keyID, err := s.box.Seal(plain, binding(r.id, r.userID))
		if err != nil {
			return changed, err
		}
		// Only if nobody replaced the credential meanwhile.
		tag, err := s.pool.Exec(ctx, `UPDATE toolrack.connections SET credential = $2, key_id = $3
			WHERE id = $1 AND key_id = $4`, r.id, sealed, keyID, r.keyID)
		if err != nil {
			return changed, err
		}
		changed += int(tag.RowsAffected())
	}
	return changed, nil
}

// callRetention is how long a call's record is kept.
const callRetention = 30 * 24 * time.Hour

// sweep closes idle sessions and forgets old calls, until Close.
func (s *Service) sweep() {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	var lastPrune time.Time
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
		}
		s.closeIdle()
		if now := s.clock.Now(); now.Sub(lastPrune) >= time.Hour {
			lastPrune = now
			ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
			if _, err := s.pool.Exec(ctx, `DELETE FROM toolrack.calls WHERE called_at < $1`, now.Add(-callRetention)); err != nil {
				s.log.Warn("gateway: removing old call records failed", "error", err)
			}
			cancel()
		}
	}
}

func isUnique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
