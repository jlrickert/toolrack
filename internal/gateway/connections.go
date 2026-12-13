package gateway

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/jlrickert/toolrack/internal/netguard"
)

// Connection is a source of tools that one namespace owns.
type Connection struct {
	ID          int64
	NamespaceID int64
	// Owner is the person whose personal namespace this is, or zero for a
	// namespace that is nobody's own. A relay is a person's, so a relay connection is reached
	// through its owner.
	Owner int64
	Name  string
	// Kind is KindRemote, KindRelay or KindHosted. A remote connection has
	// an Address and may have a credential. A relay connection has
	// neither: it names the relay and the server on it. A hosted one names
	// its Connector.
	Kind    string
	Address string
	// RelayID is the relay of a relay connection, RelayName its name and
	// RelayServer the server on it.
	RelayID                int64
	RelayName, RelayServer string
	Connector              string
	// AuthKind is how the credential is sent, and AuthHeader the header's
	// name when AuthKind is AuthHeader. The credential itself is not here.
	AuthKind, AuthHeader string
	// HasCredential reports whether one is stored.
	HasCredential bool
	// ListedAt is when the tools were last listed, or nil. ListFailed says
	// that attempt did not work.
	ListedAt   *time.Time
	ListFailed bool
	// Tools counts the tools the server offers; Direct, Draft and Custom,
	// those of them an agent served the rack the connection was read for
	// sees (Tool.Offered), by their mode there; Changed, those held until
	// their owner accepts a new definition.
	Tools, Direct, Draft, Custom, Changed int
	// Start is the starting mode the connection has in the rack it was
	// read for, or empty when that rack does not include it. Late counts
	// the tools its server added since that mode was set, which are off
	// until a person looks.
	Start string
	Late  int
	// PublishedAt is when the connection's owner published it, or nil.
	// Description is what they say it is for, and Added how many
	// namespaces have added it.
	PublishedAt *time.Time
	Description string
	Added       int
	// SourceID is the published connection a KindShared connection was
	// added from, Publisher the username of the person who published it
	// and SourceName its name there. Description is then the publisher's,
	// and ListedAt and ListFailed are the source's. Paused says publishing
	// is turned off on the server, so nobody is served its tools.
	SourceID              int64
	Publisher, SourceName string
	Paused                bool
	// PublishingOn says whether an administrator lets anybody publish.
	PublishingOn bool
	// sourceRelay and sourceServer are the relay and the server on it of
	// the connection a KindShared connection was added from, when that is
	// a relay's.
	sourceRelay  int64
	sourceServer string
}

// Published reports whether the connection's owner published it.
func (c Connection) Published() bool { return c.PublishedAt != nil }

// Shared reports whether the connection was added from one that somebody
// else published.
func (c Connection) Shared() bool { return c.Kind == KindShared }

// Included reports whether the rack the connection was read for includes
// it.
func (c Connection) Included() bool { return c.Start != "" }

// NewConnection describes a connection to add.
type NewConnection struct {
	Name, Address string
	// Credential is how to sign in to the server. The zero value means the
	// server needs none.
	Credential Credential
}

// canUse is the one place that says which connections belong to a
// namespace. It is a condition on toolrack.connections aliased c, with the
// namespace as parameter $1. Whether a person may act for that namespace
// is the caller's to have settled.
//
// A project's connection is not among them: it is the project's file's to
// set, and no person's workflow reads or changes one. canServe is what an
// agent's requests use.
const canUse = `c.namespace_id = $1 AND NOT c.directory`

// canServe is canUse for what an agent is served: the namespace's own
// connections, and those of the project whose relay's id is parameter n,
// or of none when that is zero. A connection of the namespace's own hides a
// project's of the same name, so a name an agent uses is one tool.
func canServe(n int) string {
	p := "$" + strconv.Itoa(n) + "::bigint"
	return `c.namespace_id = $1 AND (NOT c.directory OR (c.relay_id = ` + p + ` AND NOT EXISTS (
		SELECT 1 FROM toolrack.connections own WHERE own.namespace_id = c.namespace_id AND NOT own.directory AND own.name = c.name)))`
}

// selectConnections reads connections, aliased c, with their tools counted
// for the rack whose id is parameter $2, or for the default rack when that
// is zero: whether the rack includes the connection and with what starting
// mode, the tools it offers, and those waiting to be looked at.
var selectConnections = `SELECT c.id, c.namespace_id, COALESCE(ns.user_id, 0), c.name, c.kind, c.address, COALESCE(c.relay_id, 0), COALESCE(r.name, ''), c.relay_server, c.connector, c.auth_kind, c.auth_header,
		c.credential IS NOT NULL, COALESCE(src.listed_at, c.listed_at), COALESCE(src.list_failed, c.list_failed),
		n.tools, n.direct, n.draft, n.custom, n.changed, COALESCE(rc.mode, ''), n.late,
		c.published_at, COALESCE(src.description, c.description),
		(SELECT count(*) FROM toolrack.connections added WHERE added.source_id = c.id),
		COALESCE(c.source_id, 0), COALESCE(su.username, ''), COALESCE(src.name, ''), ` + sqlPaused + `,
		COALESCE(src.relay_id, 0), COALESCE(src.relay_server, ''), ` + sqlPublishing + `
	FROM toolrack.connections c
	JOIN toolrack.namespaces ns ON ns.id = c.namespace_id
	LEFT JOIN toolrack.relays r ON r.id = c.relay_id
	LEFT JOIN toolrack.connections src ON src.id = c.source_id
	LEFT JOIN toolrack.namespaces sns ON sns.id = src.namespace_id
	LEFT JOIN toolrack.users su ON su.id = sns.user_id
	LEFT JOIN toolrack.rack_connections rc ON rc.connection_id = c.id AND rc.rack_id = ` + rackSQL(2) + `
	CROSS JOIN LATERAL (SELECT
			count(*) FILTER (WHERE ` + sqlPresent + `) AS tools,
			count(*) FILTER (WHERE ` + sqlMode + ` = '` + ModeDirect + `' AND ` + sqlUsable + `) AS direct,
			count(*) FILTER (WHERE ` + sqlMode + ` = '` + ModeDraft + `' AND ` + sqlUsable + `) AS draft,
			count(*) FILTER (WHERE ` + sqlMode + ` = '` + ModeCustom + `' AND ` + sqlUsable + `) AS custom,
			count(*) FILTER (WHERE ` + sqlChanged + `) AS changed,
			count(*) FILTER (WHERE ` + sqlLate + ` AND ` + sqlPresent + `) AS late
		FROM toolrack.tools t` + ownRow(rackSQL(2)) + `WHERE ` + toolsOf + `) n`

func scanConnection(row pgx.CollectableRow) (Connection, error) {
	var c Connection
	err := row.Scan(&c.ID, &c.NamespaceID, &c.Owner, &c.Name, &c.Kind, &c.Address, &c.RelayID, &c.RelayName, &c.RelayServer, &c.Connector, &c.AuthKind, &c.AuthHeader,
		&c.HasCredential, &c.ListedAt, &c.ListFailed, &c.Tools, &c.Direct, &c.Draft, &c.Custom, &c.Changed, &c.Start, &c.Late,
		&c.PublishedAt, &c.Description, &c.Added, &c.SourceID, &c.Publisher, &c.SourceName, &c.Paused, &c.sourceRelay, &c.sourceServer, &c.PublishingOn)
	return c, err
}

// Connections lists a namespace's connections by name. Their offered tools
// are counted for the default rack.
func (s *Service) Connections(ctx context.Context, nsID int64) ([]Connection, error) {
	return s.ConnectionsInRack(ctx, nsID, 0)
}

// Connection returns one of a namespace's connections, or ErrNotFound. Its
// offered tools are counted for the default rack.
func (s *Service) Connection(ctx context.Context, nsID, connectionID int64) (Connection, error) {
	return s.ConnectionInRack(ctx, nsID, 0, connectionID)
}

// ConnectionInRack is Connection with the offered tools counted for a rack.
func (s *Service) ConnectionInRack(ctx context.Context, nsID, rackID, connectionID int64) (Connection, error) {
	rows, err := s.pool.Query(ctx, selectConnections+` WHERE `+canUse+` AND c.id = $3`, nsID, rackID, connectionID)
	if err != nil {
		return Connection{}, fmt.Errorf("gateway: read connection %d: %w", connectionID, err)
	}
	c, err := pgx.CollectExactlyOneRow(rows, scanConnection)
	if errors.Is(err, pgx.ErrNoRows) {
		return Connection{}, ErrNotFound
	}
	if err != nil {
		return Connection{}, fmt.Errorf("gateway: read connection %d: %w", connectionID, err)
	}
	return c, nil
}

// ConnectionByName returns the connection a namespace knows by name, or
// ErrNotFound. Its offered tools are counted for the default rack.
func (s *Service) ConnectionByName(ctx context.Context, nsID int64, name string) (Connection, error) {
	return s.ConnectionByNameInRack(ctx, nsID, 0, name)
}

// ConnectionByNameInRack is ConnectionByName with the offered tools counted
// for a rack.
func (s *Service) ConnectionByNameInRack(ctx context.Context, nsID, rackID int64, name string) (Connection, error) {
	rows, err := s.pool.Query(ctx, selectConnections+` WHERE `+canUse+` AND c.name = $3`, nsID, rackID, name)
	if err != nil {
		return Connection{}, fmt.Errorf("gateway: read the connection %q: %w", name, err)
	}
	c, err := pgx.CollectExactlyOneRow(rows, scanConnection)
	if errors.Is(err, pgx.ErrNoRows) {
		return Connection{}, ErrNotFound
	}
	if err != nil {
		return Connection{}, fmt.Errorf("gateway: read the connection %q: %w", name, err)
	}
	return c, nil
}

var connectionName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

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

// checkAddress reports whether address can be a connection's, in words for
// the person who typed it.
func checkAddress(address string) error {
	if len(address) > maxAddressLen {
		return UserError("The address is too long.")
	}
	_, err := netguard.CheckURL(address)
	var problem netguard.URLProblem
	switch {
	case err == nil:
		return nil
	case errors.As(err, &problem) && problem == netguard.HasUserinfo:
		return UserError("The address must not contain a username or password; enter the credential in its own field.")
	case errors.As(err, &problem) && problem == netguard.HasFragment:
		return UserError("The address must not contain a fragment (the part after #).")
	}
	return UserError("The address must be an http or https URL, such as https://mcp.example.com/mcp.")
}

// CreateConnection adds a connection to a namespace. It does not reach the
// server; call Refresh to list its tools.
func (s *Service) CreateConnection(ctx context.Context, nsID int64, n NewConnection) (Connection, error) {
	n.Name = strings.TrimSpace(n.Name)
	n.Address = strings.TrimSpace(n.Address)
	if err := checkName(n.Name); err != nil {
		return Connection{}, err
	}
	if err := checkAddress(n.Address); err != nil {
		return Connection{}, err
	}
	cred, err := s.checkCredential(n.Credential, n.Address)
	if err != nil {
		return Connection{}, err
	}
	id, err := s.insertConnection(ctx, nsID, newRow{name: n.Name, kind: KindRemote, address: n.Address, cred: cred})
	if err != nil {
		return Connection{}, err
	}
	return s.Connection(ctx, nsID, id)
}

// newRow is a checked connection to store.
type newRow struct {
	name, kind string
	// address and cred are a remote connection's; relay and server, a relay
	// connection's.
	address string
	cred    Credential
	relay   int64
	server  string
	// connector and account are a hosted connection's.
	connector, account string
	// source is the published connection a shared one is added from.
	source int64
}

// relayServerIndex is the index that keeps a relay's server to one
// connection.
const relayServerIndex = "connections_relay_server"

// sourceIndex is the index that keeps a published connection to one
// connection in a namespace that added it.
const sourceIndex = "connections_source"

// connectorIndex is the index that keeps a connector to one connection in
// a namespace.
const connectorIndex = "connections_connector"

// insertConnection stores a checked connection and its sealed credential,
// and returns its id. It holds a namespace to MaxConnections.
func (s *Service) insertConnection(ctx context.Context, nsID int64, n newRow) (int64, error) {
	cred := n.cred
	if cred.Kind == "" {
		cred.Kind = AuthNone
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("gateway: add a connection: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Serialize a namespace's additions, so the limit holds.
	var count int
	if _, err := tx.Exec(ctx, `SELECT 1 FROM toolrack.namespaces WHERE id = $1 FOR UPDATE`, nsID); err != nil {
		return 0, fmt.Errorf("gateway: add a connection: %w", err)
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM toolrack.connections WHERE namespace_id = $1 AND NOT directory`, nsID).Scan(&count); err != nil {
		return 0, fmt.Errorf("gateway: add a connection: %w", err)
	}
	if count >= MaxConnections {
		return 0, UserError(fmt.Sprintf("You have %d connections, which is the most one person can have. Remove one first.", MaxConnections))
	}

	if n.source != 0 {
		// Held against its owner stopping: a connection is added from one
		// that is published, and stopping removes what was added from it.
		var held int
		err := tx.QueryRow(ctx, `SELECT 1 FROM toolrack.connections c WHERE c.id = $1 AND `+sqlListed+` FOR SHARE OF c`, n.source).Scan(&held)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrNotFound
		}
		if err != nil {
			return 0, fmt.Errorf("gateway: add a connection: %w", err)
		}
	}
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO toolrack.connections (namespace_id, name, kind, address, relay_id, relay_server, auth_kind, auth_header, connector, account_key, source_id)
		VALUES ($1, $2, $3, $4, NULLIF($5::bigint, 0), $6, $7, $8, $9, $10, NULLIF($11::bigint, 0)) RETURNING id`,
		nsID, n.name, n.kind, n.address, n.relay, n.server, cred.Kind, cred.Header, n.connector, n.account, n.source).Scan(&id)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.ConstraintName == sourceIndex {
		return 0, UserError("That connection is already added here.")
	}
	if errors.As(err, &pg) && pg.ConstraintName == relayServerIndex {
		return 0, UserError("You have already added that server.")
	}
	if errors.As(err, &pg) && pg.ConstraintName == connectorIndex {
		return 0, errConnectorTaken
	}
	if isUnique(err) {
		return 0, UserError("You already have a connection with that name. Choose another.")
	}
	if err != nil {
		return 0, fmt.Errorf("gateway: add a connection: %w", err)
	}
	if cred.Value != "" {
		// The sealed value is bound to the row, so it needs the row's id.
		sealed, keyID, err := s.box.Seal(cred.Value, binding(nsID, id))
		if err != nil {
			return 0, fmt.Errorf("gateway: seal the credential of connection %d: %w", id, err)
		}
		if _, err := tx.Exec(ctx, `UPDATE toolrack.connections SET credential = $2, key_id = $3 WHERE id = $1`, id, sealed, keyID); err != nil {
			return 0, fmt.Errorf("gateway: add a connection: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("gateway: add a connection: %w", err)
	}
	return id, nil
}

// RemoveConnection deletes a connection and its tools. A hosted
// connection's account is erased on its service first.
func (s *Service) RemoveConnection(ctx context.Context, nsID, connectionID int64) error {
	if err := s.eraseHosted(ctx, nsID, connectionID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM toolrack.connections c WHERE `+canUse+` AND c.id = $2`, nsID, connectionID)
	if err != nil {
		return fmt.Errorf("gateway: remove connection %d: %w", connectionID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	s.drop(connectionID)
	return nil
}

func isUnique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}
