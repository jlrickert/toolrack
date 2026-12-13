package gateway

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Published connections.
//
// A person may publish a connection of their own namespace: one they
// added by its address, or one of a relay of theirs. Anybody may then read
// what it is called, what its owner says it is for, and its tools. Any
// person on the server may add it to a namespace they run, where it is a
// connection of kind KindShared that names it. A call through that goes
// through the published connection: with its owner's credential, or on
// its owner's machine.
//
// An administrator of the server decides whether anybody may publish.
// While they have not, nothing is published, nothing published is listed,
// and nothing added is served.

// MaxDescription is how long a published connection's description may be.
const MaxDescription = 500

// errPublishers refuses, for a connection that was added from a published
// one, what only the person who published it does.
const errPublishers = UserError("This connection was added from one somebody published. Only they refresh it, accept its changed tools, or change how it signs in.")

// errPublishingOff refuses publishing while it is turned off.
const errPublishingOff = UserError("Publishing is turned off on this server. An administrator turns it on.")

// sqlPublishing is whether anybody may publish, as SQL.
const sqlPublishing = `(SELECT p.people_may_publish FROM toolrack.publishing p)`

// sqlListed holds for a connection, aliased c, that anybody may read and
// add: its owner published it, and publishing is on.
const sqlListed = `(c.published_at IS NOT NULL AND NOT c.directory AND ` + sqlPublishing + `)`

// Publishing is what an administrator of the server has decided about
// publishing, with how many connections are published.
type Publishing struct {
	// PeopleMayPublish is whether anybody may publish a connection.
	PeopleMayPublish bool
	// Published is how many connections are marked as published, listed
	// or not.
	Published int
}

// Publishing returns what is decided about publishing.
func (s *Service) Publishing(ctx context.Context) (Publishing, error) {
	var p Publishing
	err := s.pool.QueryRow(ctx, `SELECT p.people_may_publish,
			(SELECT count(*) FROM toolrack.connections WHERE published_at IS NOT NULL)
		FROM toolrack.publishing p`).Scan(&p.PeopleMayPublish, &p.Published)
	if err != nil {
		return Publishing{}, fmt.Errorf("gateway: read what is decided about publishing: %w", err)
	}
	return p, nil
}

// SetPublishing decides whether anybody may publish a connection. Turned
// off, what is published stays marked and is neither listed nor served;
// turned on again, it is as it was.
func (s *Service) SetPublishing(ctx context.Context, on bool) error {
	if _, err := s.pool.Exec(ctx, `UPDATE toolrack.publishing SET people_may_publish = $1`, on); err != nil {
		return fmt.Errorf("gateway: decide about publishing: %w", err)
	}
	return nil
}

// checkDescription returns a description as it is stored: one line, with
// single spaces.
func checkDescription(text string) (string, error) {
	text = strings.Join(strings.Fields(clean(text)), " ")
	if !utf8.ValidString(text) || utf8.RuneCountInString(text) > MaxDescription {
		return "", UserError(fmt.Sprintf("A description is at most %d characters.", MaxDescription))
	}
	if text == "" {
		return "", UserError("Say what the connection is for: it is what people read before they add it.")
	}
	return text, nil
}

// Publish marks one of a namespace's connections as published, with what
// its owner says it is for. Publishing one that is published changes the
// description. Only a connection added by its address or a relay's is
// published.
func (s *Service) Publish(ctx context.Context, nsID int64, c Connection, description string) error {
	description, err := checkDescription(description)
	if err != nil {
		return err
	}
	connectionID := c.ID
	if c.Kind != KindRemote && c.Kind != KindRelay {
		return UserError("Only a connection you added by its address, or one of a relay of yours, can be published.")
	}
	tag, err := s.pool.Exec(ctx, `UPDATE toolrack.connections c SET published_at = COALESCE(c.published_at, $3), description = $4
		WHERE `+canUse+` AND c.id = $2 AND `+sqlPublishing, nsID, connectionID, s.clock.Now(), description)
	if err != nil {
		return fmt.Errorf("gateway: publish connection %d: %w", connectionID, err)
	}
	if tag.RowsAffected() == 0 {
		return errPublishingOff
	}
	return nil
}

// Unpublish stops publishing one of a namespace's connections, and removes
// it from every namespace that added it, with what their racks said about
// it. It returns how many had. ErrNotFound is for a connection that is not
// the namespace's or is not published.
func (s *Service) Unpublish(ctx context.Context, nsID, connectionID int64) (int, error) {
	var removed int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE toolrack.connections c SET published_at = NULL
			WHERE `+canUse+` AND c.id = $2 AND c.published_at IS NOT NULL`, nsID, connectionID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if tag, err = tx.Exec(ctx, `DELETE FROM toolrack.connections WHERE source_id = $1`, connectionID); err != nil {
			return err
		}
		removed = tag.RowsAffected()
		// A changed tool nobody is shown any more takes its new
		// definition.
		_, err = tx.Exec(ctx, settleTools, connectionID)
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("gateway: stop publishing connection %d: %w", connectionID, err)
	}
	return int(removed), nil
}

// Published is a published connection as anybody may read it. It says
// nothing of where its server is or how it signs in.
type Published struct {
	// Publisher is the username of the person who published it, and Name
	// its name in their namespace. The two name it.
	Publisher, Name string
	// Description is what its publisher says it is for.
	Description string
	// Relayed says its server is on its publisher's machine, and Online
	// whether it can be reached now as far as toolrackd can tell without
	// trying.
	Relayed, Online bool
	// Tools is how many tools it offers.
	Tools int
	// At is when it was published.
	At time.Time

	id, namespace int64
	relay         int64
	server        string
}

// PublishedTool is a tool of a published connection as anybody may read
// it: the definition its publisher accepted. The words are its server's.
type PublishedTool struct {
	Name, Title, Description string
	// ReadOnly is the server's claim that the tool changes nothing.
	ReadOnly bool
}

// PublishedFilter narrows and pages the published connections.
type PublishedFilter struct {
	// Query matches part of a name, a publisher's username or a
	// description.
	Query         string
	Limit, Offset int
}

var selectPublished = `SELECT c.id, c.namespace_id, u.username, c.name, c.description, COALESCE(c.relay_id, 0), c.relay_server, c.published_at,
		(SELECT count(*) FROM toolrack.tools t WHERE t.connection_id = c.id AND ` + sqlPresent + `)
	FROM toolrack.connections c
	JOIN toolrack.namespaces ns ON ns.id = c.namespace_id
	JOIN toolrack.users u ON u.id = ns.user_id `

func (s *Service) scanPublished(row pgx.CollectableRow) (Published, error) {
	var p Published
	err := row.Scan(&p.id, &p.namespace, &p.Publisher, &p.Name, &p.Description, &p.relay, &p.server, &p.At, &p.Tools)
	p.Relayed, p.Online = p.relay != 0, true
	if p.Relayed {
		_, p.Online = s.relayLink(p.relay, p.server)
	}
	return p, err
}

// maxPublishedListed is the most published connections one page holds.
const maxPublishedListed = 100

// Published lists the published connections by name, and how many match
// in all. ErrNotFound is for a server where publishing is turned off.
func (s *Service) Published(ctx context.Context, f PublishedFilter) ([]Published, int, error) {
	pattern := ""
	if q := strings.TrimSpace(f.Query); q != "" {
		pattern = "%" + likeEscape(q) + "%"
	}
	limit := f.Limit
	if limit <= 0 || limit > maxPublishedListed {
		limit = maxPublishedListed
	}
	const where = `WHERE c.published_at IS NOT NULL AND NOT c.directory
		AND ($1 = '' OR c.name ILIKE $1 OR u.username ILIKE $1 OR c.description ILIKE $1)`
	fail := func(err error) ([]Published, int, error) {
		return nil, 0, fmt.Errorf("gateway: list the published connections: %w", err)
	}
	var on bool
	var total int
	err := s.pool.QueryRow(ctx, `SELECT `+sqlPublishing+`, (SELECT count(*) FROM toolrack.connections c
			JOIN toolrack.namespaces ns ON ns.id = c.namespace_id JOIN toolrack.users u ON u.id = ns.user_id `+where+`)`, pattern).Scan(&on, &total)
	if err != nil {
		return fail(err)
	}
	if !on {
		return nil, 0, ErrNotFound
	}
	rows, err := s.pool.Query(ctx, selectPublished+where+` ORDER BY c.name, u.username LIMIT $2 OFFSET $3`, pattern, limit, max(f.Offset, 0))
	if err != nil {
		return fail(err)
	}
	out, err := pgx.CollectRows(rows, s.scanPublished)
	if err != nil {
		return fail(err)
	}
	return out, total, nil
}

// publishedBy finds the connection a person published under a name, or
// ErrNotFound: for one that is not published, and while publishing is
// turned off.
func (s *Service) publishedBy(ctx context.Context, publisher, name string) (Published, error) {
	rows, err := s.pool.Query(ctx, selectPublished+`WHERE `+sqlListed+` AND u.username = $1 AND c.name = $2`,
		strings.ToLower(strings.TrimSpace(publisher)), name)
	if err != nil {
		return Published{}, fmt.Errorf("gateway: read a published connection: %w", err)
	}
	p, err := pgx.CollectExactlyOneRow(rows, s.scanPublished)
	if errors.Is(err, pgx.ErrNoRows) {
		return Published{}, ErrNotFound
	}
	if err != nil {
		return Published{}, fmt.Errorf("gateway: read a published connection: %w", err)
	}
	return p, nil
}

// PublishedConnection returns one published connection and its tools by
// name, a page of them, with how many match in all. Only tools its server
// still offers are among them, each as its publisher accepted it.
func (s *Service) PublishedConnection(ctx context.Context, publisher, name string, f ToolFilter) (Published, []PublishedTool, int, error) {
	p, err := s.publishedBy(ctx, publisher, name)
	if err != nil {
		return Published{}, nil, 0, err
	}
	pattern := ""
	if q := strings.TrimSpace(f.Query); q != "" {
		pattern = "%" + likeEscape(q) + "%"
	}
	limit := f.Limit
	if limit <= 0 || limit > maxToolsListed {
		limit = maxToolsListed
	}
	fail := func(err error) (Published, []PublishedTool, int, error) {
		return Published{}, nil, 0, fmt.Errorf("gateway: list the tools of a published connection: %w", err)
	}
	// The count rides with each row, and a page past the end has none.
	rows, err := s.pool.Query(ctx, `SELECT t.name, t.accepted_title, t.accepted_description, t.read_only, count(*) OVER ()
		FROM toolrack.tools t
		WHERE t.connection_id = $1 AND `+sqlPresent+`
			AND ($2 = '' OR t.name ILIKE $2 OR t.accepted_title ILIKE $2 OR t.accepted_description ILIKE $2)
		ORDER BY t.name LIMIT $3 OFFSET $4`, p.id, pattern, limit, max(f.Offset, 0))
	if err != nil {
		return fail(err)
	}
	total := 0
	tools, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (PublishedTool, error) {
		var t PublishedTool
		err := row.Scan(&t.Name, &t.Title, &t.Description, &t.ReadOnly, &total)
		return t, err
	})
	if err != nil {
		return fail(err)
	}
	if len(tools) == 0 && f.Offset > 0 {
		// Past the end: how many there are is still owed.
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM toolrack.tools t WHERE t.connection_id = $1 AND `+sqlPresent+`
			AND ($2 = '' OR t.name ILIKE $2 OR t.accepted_title ILIKE $2 OR t.accepted_description ILIKE $2)`, p.id, pattern).Scan(&total); err != nil {
			return fail(err)
		}
	}
	return p, tools, total, nil
}

// errOwnPublished refuses adding a published connection to the namespace
// that published it.
const errOwnPublished = UserError("That connection is this namespace's own already.")

// AddShared adds a published connection to a namespace under a name, and
// returns the connection it is there. ErrNotFound is for one that is not
// published.
func (s *Service) AddShared(ctx context.Context, nsID int64, publisher, connection, name string) (Connection, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = connection
	}
	if err := checkName(name); err != nil {
		return Connection{}, err
	}
	p, err := s.publishedBy(ctx, publisher, connection)
	if err != nil {
		return Connection{}, err
	}
	if p.namespace == nsID {
		return Connection{}, errOwnPublished
	}
	id, err := s.insertConnection(ctx, nsID, newRow{name: name, kind: KindShared, source: p.id})
	if err != nil {
		return Connection{}, err
	}
	return s.Connection(ctx, nsID, id)
}
