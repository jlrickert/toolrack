package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/jlrickert/toolrack/internal/relay"
)

// RelayLink is a connected relay, as the gateway uses one: it lists and
// calls the tools of a server the relay offers. What it returns is the
// relay's own and is treated like any server's answer.
type RelayLink interface {
	ListTools(ctx context.Context, server string) ([]*mcp.Tool, error)
	CallTool(ctx context.Context, server, tool string, args json.RawMessage) (*mcp.CallToolResult, error)
	// Close ends the relay's connection and tells the relay why, with one
	// of the contract's codes. It may be called more than once.
	Close(code string)
}

// Why a relay could not be attached.
var (
	// ErrRelayNameTaken: a relay of that name is connected for this person.
	// It is not replaced, or whoever holds a token could take its place.
	ErrRelayNameTaken = errors.New("gateway: a relay with that name is already connected")
	// ErrRelayNameOther: the name is that of a relay of the other kind, a
	// machine's where a project's is asked for or the reverse.
	ErrRelayNameOther = errors.New("gateway: a relay of the other kind has that name")
	// ErrTooManyRelays: the person has as many relays of that kind
	// connected, or remembered, as one person may.
	ErrTooManyRelays = errors.New("gateway: too many relays")
	// ErrClosed: the service is stopping.
	ErrClosed = errClosed
)

// ErrRelayOffline is what using a relay connection fails with when its
// relay is not connected, or no longer offers the server.
var ErrRelayOffline = errors.New("gateway: the relay is not connected")

// errRelayOffline is ErrRelayOffline for the connection's owner.
const errRelayOffline = UserError("The relay that serves this connection is not connected. Start the relay on that machine and try again.")

// attached is one connected relay.
type attached struct {
	// relayID is its row, and userID the person it is connected for.
	relayID int64
	userID  int64
	name    string
	link    RelayLink
	since   time.Time

	// servers is what the relay offers now, and dirty the servers whose
	// tools are to be listed again. Service.mu guards both.
	servers map[string]bool
	dirty   map[string]bool
	// wake has room for one signal that dirty is not empty.
	wake chan struct{}
	// done is closed when the relay is detached.
	done chan struct{}
	once sync.Once

	// directory says the relay forwards the servers of a project's
	// directory. name is then the project's key, and declared what its
	// file says of each server. Service.mu guards declared.
	directory bool
	declared  map[string]relay.Declared
}

// Relay is the gateway's side of a connected relay. Whoever attached it
// tells it what the relay says, and detaches it when the relay is gone.
type Relay struct {
	s *Service
	a *attached
}

// AttachRelay makes a connected relay usable, and remembers it for the
// person. With no project it is the relay of a machine: connections that
// name it are served through link from now on, and it offers nothing until
// Offer. With a project it is the relay of that project's directory, named
// by the project's key: what it declares from now on is the project's.
//
// A relay that is connected already is not taken over, or a second program
// could be sent the calls meant for the first.
func (s *Service) AttachRelay(ctx context.Context, userID int64, name string, project *relay.Project, link RelayLink) (*Relay, error) {
	directory, label := project != nil, ""
	if directory {
		name, label = project.Key, project.Label
	}
	if !relay.ValidName(name) {
		return nil, fmt.Errorf("gateway: attach a relay: %w", relay.ErrInvalid)
	}
	fail := func(err error) (*Relay, error) {
		return nil, fmt.Errorf("gateway: attach the relay %q: %w", name, err)
	}
	limit := limitsOf(directory)
	now := s.clock.Now()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// A relay is a person's, so it goes to that person's own namespace.
	// The lock makes the count hold.
	var nsID int64
	if err := tx.QueryRow(ctx, `SELECT id FROM toolrack.namespaces WHERE user_id = $1 FOR UPDATE`, userID).Scan(&nsID); err != nil {
		return fail(err)
	}
	var id int64
	var known bool
	err = tx.QueryRow(ctx, `UPDATE toolrack.relays SET label = CASE WHEN directory = $3 THEN $4 ELSE label END,
			seen_at = CASE WHEN directory = $3 THEN $5 ELSE seen_at END
		WHERE namespace_id = $1 AND name = $2 RETURNING id, directory = $3`, nsID, name, directory, label, now).Scan(&id, &known)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM toolrack.relays WHERE namespace_id = $1 AND directory = $2`, nsID, directory).Scan(&count); err != nil {
			return fail(err)
		}
		if count >= limit.remembered {
			return nil, ErrTooManyRelays
		}
		err = tx.QueryRow(ctx, `INSERT INTO toolrack.relays (namespace_id, directory, name, label, created_at, seen_at)
			VALUES ($1, $2, $3, $4, $5, $5) RETURNING id`, nsID, directory, name, label, now).Scan(&id)
	case err == nil && !known:
		return nil, ErrRelayNameOther
	}
	if err != nil {
		return fail(err)
	}

	a := &attached{
		relayID: id, userID: userID, name: name, link: link, since: now, directory: directory,
		servers: map[string]bool{}, dirty: map[string]bool{}, declared: map[string]relay.Declared{},
		wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
	s.mu.Lock()
	connected := 0
	for _, other := range s.relays {
		if other.userID == userID && other.directory == directory {
			connected++
		}
	}
	switch {
	case s.closed:
		s.mu.Unlock()
		return nil, ErrClosed
	case s.relays[id] != nil:
		s.mu.Unlock()
		return nil, ErrRelayNameTaken
	case connected >= limit.connected:
		s.mu.Unlock()
		return nil, ErrTooManyRelays
	}
	s.relays[id] = a
	s.mu.Unlock()

	if err := tx.Commit(ctx); err != nil {
		s.detach(a)
		return fail(err)
	}
	if !s.spawn(func() { s.follow(a) }) {
		s.detach(a)
		return nil, ErrClosed
	}
	return &Relay{s: s, a: a}, nil
}

// Offer replaces the list of servers the relay offers. The tools of a
// server that was not offered a moment ago are listed again, for the
// connections that use it. A project's relay declares instead, and its
// offer is not read.
func (r *Relay) Offer(servers []string) {
	if r.a.directory {
		return
	}
	next := make(map[string]bool, len(servers))
	for _, name := range servers {
		if relay.ValidName(name) && len(next) < relay.MaxServers {
			next[name] = true
		}
	}
	r.s.mu.Lock()
	for name := range next {
		if !r.a.servers[name] {
			r.a.dirty[name] = true
		}
	}
	r.a.servers = next
	r.s.mu.Unlock()
	r.a.signal()
}

// Changed says the tools of one server changed. A relay may say so as
// often as it likes: listings are started at most noticeGap apart.
func (r *Relay) Changed(server string) {
	r.s.mu.Lock()
	known := r.a.servers[server]
	if known {
		r.a.dirty[server] = true
	}
	r.s.mu.Unlock()
	if known {
		r.a.signal()
	}
}

// Detach is called when the relay is gone. Its connections stay, and say
// they are offline until it is back.
func (r *Relay) Detach() { r.s.detach(r.a) }

func (a *attached) signal() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

func (s *Service) detach(a *attached) {
	s.mu.Lock()
	if s.relays[a.relayID] == a {
		delete(s.relays, a.relayID)
	}
	s.mu.Unlock()
	a.once.Do(func() { close(a.done) })
}

// follow lists tools again for the connections of a relay's servers that
// became dirty, until the relay is detached. One query finds them however
// many servers there are, and rounds are noticeGap apart, so a relay cannot
// make toolrackd work without end.
func (s *Service) follow(a *attached) {
	for {
		select {
		case <-a.done:
			return
		case <-s.ctx.Done():
			return
		case <-a.wake:
		}
		s.mu.Lock()
		dirty := a.dirty
		a.dirty = map[string]bool{}
		s.mu.Unlock()
		if len(dirty) == 0 {
			// An offer that named nothing new asks nothing of the database.
			continue
		}

		ctx, cancel := context.WithTimeout(s.ctx, owedTimeout)
		rows, err := s.pool.Query(ctx, `SELECT c.id, c.relay_server FROM toolrack.connections c WHERE c.relay_id = $1`, a.relayID)
		if err == nil {
			var id int64
			var server string
			_, err = pgx.ForEachRow(rows, []any{&id, &server}, func() error {
				if dirty[server] {
					s.noticed(id)
				}
				return nil
			})
		}
		cancel()
		if err != nil && s.ctx.Err() == nil {
			s.log.Warn("gateway: finding a relay's connections failed", "relay", a.name, "error", err)
		}

		select {
		case <-a.done:
			return
		case <-s.ctx.Done():
			return
		case <-time.After(s.noticeGap):
		}
	}
}

// relayLink returns the link to a relay, if it is connected and offers
// server.
func (s *Service) relayLink(relayID int64, server string) (RelayLink, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.relays[relayID]
	if a == nil || !a.servers[server] {
		return nil, false
	}
	return a.link, true
}

// Online reports whether a connection can be used right now as far as
// toolrackd can tell without trying: always for a remote one, and for a
// relay connection when its relay is connected and offers its server.
func (s *Service) Online(c Connection) bool {
	if c.Kind == KindShared && c.sourceRelay != 0 {
		// It is as reachable as the relay of the person who published it.
		_, ok := s.relayLink(c.sourceRelay, c.sourceServer)
		return ok
	}
	if c.Kind != KindRelay {
		return true
	}
	_, ok := s.relayLink(c.RelayID, c.RelayServer)
	return ok
}

// RelayInfo is one of a namespace's relays: one that is connected, or one
// that was and is remembered.
type RelayInfo struct {
	ID          int64
	NamespaceID int64
	// Name tells the relay from the namespace's others. Directory says it
	// is the relay of a project's directory: Name is then the key that
	// machine made for the directory, and Label the directory's name, in
	// that machine's own words.
	Name, Label string
	Directory   bool
	// SeenAt is when it last connected. Connected says it is connected
	// now, and Since from when.
	SeenAt    time.Time
	Connected bool
	Since     time.Time
	// Servers counts the connections that use it: those a person added
	// from a machine's relay, or all the servers of a project. Tools counts
	// the tools of a project an agent that works there sees.
	Servers, Tools int
}

// RelayOffer is a server of a machine's relay. Offered says the relay
// offers it now. ConnectionID and ConnectionName are the connection that
// uses it, or zero and empty when it has not been added.
type RelayOffer struct {
	Server         string
	Offered        bool
	ConnectionID   int64
	ConnectionName string
}

// ProjectServer is one server of a project's relay, with its tools and the
// mode the project's file gives each.
type ProjectServer struct {
	ConnectionID int64
	Name         string
	// Online says the server is running where the project is.
	Online   bool
	ListedAt *time.Time
	Tools    []Tool
}

// selectRelays reads the relays, aliased r, of the namespace $1.
var selectRelays = `SELECT r.id, r.namespace_id, r.name, r.label, r.directory, r.seen_at,
		(SELECT count(*) FROM toolrack.connections c WHERE c.relay_id = r.id),
		(SELECT count(*) FROM toolrack.connections c JOIN toolrack.tools t ON t.connection_id = c.id
			WHERE c.relay_id = r.id AND c.directory AND COALESCE(t.declared_mode, '` + ModeOff + `') <> '` + ModeOff + `' AND ` + sqlUsable + `)
	FROM toolrack.relays r WHERE r.namespace_id = $1`

func (s *Service) scanRelays(rows pgx.Rows) ([]RelayInfo, error) {
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (RelayInfo, error) {
		var r RelayInfo
		err := row.Scan(&r.ID, &r.NamespaceID, &r.Name, &r.Label, &r.Directory, &r.SeenAt, &r.Servers, &r.Tools)
		return r, err
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	for i := range out {
		if a := s.relays[out[i].ID]; a != nil {
			out[i].Connected, out[i].Since = true, a.since
		}
	}
	s.mu.Unlock()
	return out, nil
}

// Relays lists a namespace's relays, the one that connected last first.
func (s *Service) Relays(ctx context.Context, nsID int64) ([]RelayInfo, error) {
	rows, err := s.pool.Query(ctx, selectRelays+` ORDER BY r.seen_at DESC, r.name`, nsID)
	if err != nil {
		return nil, fmt.Errorf("gateway: list the relays of namespace %d: %w", nsID, err)
	}
	out, err := s.scanRelays(rows)
	if err != nil {
		return nil, fmt.Errorf("gateway: list the relays of namespace %d: %w", nsID, err)
	}
	return out, nil
}

// RelayDetail is a relay with its servers: Offers for a machine's relay,
// Servers for a project's.
type RelayDetail struct {
	RelayInfo
	Offers  []RelayOffer
	Servers []ProjectServer
}

// Relay returns the relay a namespace knows by name, or ErrNotFound. A
// machine's relay comes with the servers it offers now and the ones a
// connection uses; a project's with its servers and their tools.
func (s *Service) Relay(ctx context.Context, nsID int64, name string) (RelayDetail, error) {
	fail := func(err error) (RelayDetail, error) {
		return RelayDetail{}, fmt.Errorf("gateway: read the relay %q: %w", name, err)
	}
	rows, err := s.pool.Query(ctx, selectRelays+` AND r.name = $2`, nsID, name)
	if err != nil {
		return fail(err)
	}
	found, err := s.scanRelays(rows)
	if err != nil {
		return fail(err)
	}
	if len(found) == 0 {
		return RelayDetail{}, ErrNotFound
	}
	v := RelayDetail{RelayInfo: found[0]}

	rows, err = s.pool.Query(ctx, `SELECT c.id, c.name, c.listed_at, c.relay_server FROM toolrack.connections c
		WHERE c.namespace_id = $1 AND c.relay_id = $2 ORDER BY c.name`, nsID, v.ID)
	if err != nil {
		return fail(err)
	}
	servers := map[int64]string{}
	v.Servers, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (ProjectServer, error) {
		var p ProjectServer
		var server string
		err := row.Scan(&p.ConnectionID, &p.Name, &p.ListedAt, &server)
		servers[p.ConnectionID] = server
		return p, err
	})
	if err != nil {
		return fail(err)
	}
	if !v.Directory {
		v.Offers, v.Servers = s.offers(v.ID, v.Servers, servers), nil
		return v, nil
	}
	byID := map[int64]int{}
	for i := range v.Servers {
		_, v.Servers[i].Online = s.relayLink(v.ID, servers[v.Servers[i].ConnectionID])
		byID[v.Servers[i].ConnectionID] = i
	}
	// The rack is none: a project's tool reads its mode from its own row.
	rows, err = s.pool.Query(ctx, selectTools(2)+`WHERE c.namespace_id = $1 AND c.relay_id = $3 AND `+sqlPresent+` ORDER BY c.name, t.name`,
		nsID, int64(0), v.ID)
	if err != nil {
		return fail(err)
	}
	tools, err := pgx.CollectRows(rows, scanTool)
	if err != nil {
		return fail(err)
	}
	for _, t := range tools {
		if i, ok := byID[t.ConnectionID]; ok {
			v.Servers[i].Tools = append(v.Servers[i].Tools, t)
		}
	}
	return v, nil
}

// offers lists the servers of a machine's relay by name: what it offers
// now, and what a connection uses whether or not it is offered.
func (s *Service) offers(relayID int64, added []ProjectServer, servers map[int64]string) []RelayOffer {
	byServer := map[string]*RelayOffer{}
	s.mu.Lock()
	if a := s.relays[relayID]; a != nil {
		for server := range a.servers {
			byServer[server] = &RelayOffer{Server: server, Offered: true}
		}
	}
	s.mu.Unlock()
	for _, c := range added {
		server := servers[c.ConnectionID]
		o := byServer[server]
		if o == nil {
			o = &RelayOffer{Server: server}
			byServer[server] = o
		}
		o.ConnectionID, o.ConnectionName = c.ConnectionID, c.Name
	}
	out := make([]RelayOffer, 0, len(byServer))
	for _, o := range byServer {
		out = append(out, *o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Server < out[j].Server })
	return out
}

// DisconnectRelay ends the connection of one of a namespace's relays, or
// returns ErrNotFound when it knows none of that name. The relay is told a
// person did it, and does not connect again by itself. It stays
// remembered. One that is not connected is as asked already.
func (s *Service) DisconnectRelay(ctx context.Context, nsID int64, name string) error {
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT id FROM toolrack.relays WHERE namespace_id = $1 AND name = $2`, nsID, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("gateway: find the relay %q: %w", name, err)
	}
	s.mu.Lock()
	a := s.relays[id]
	s.mu.Unlock()
	if a != nil {
		a.link.Close(relay.CodeDisconnect)
	}
	return nil
}

// ForgetRelay removes a relay with the connections that use it and their
// tools, and ends its connection. The relay is told a person did it, and
// does not connect again by itself. One that connects again later is a new
// one.
func (s *Service) ForgetRelay(ctx context.Context, nsID int64, name string) error {
	rows, err := s.pool.Query(ctx, `WITH found AS (SELECT id FROM toolrack.relays WHERE namespace_id = $1 AND name = $2),
			used AS (SELECT c.id FROM toolrack.connections c JOIN found ON found.id = c.relay_id),
			gone AS (DELETE FROM toolrack.relays r USING found WHERE r.id = found.id RETURNING r.id)
		SELECT gone.id, COALESCE(used.id, 0) FROM gone LEFT JOIN used ON true`, nsID, name)
	if err != nil {
		return fmt.Errorf("gateway: forget the relay %q: %w", name, err)
	}
	var relayID, id int64
	var connections []int64
	found := false
	if _, err := pgx.ForEachRow(rows, []any{&relayID, &id}, func() error {
		found = true
		if id != 0 {
			connections = append(connections, id)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("gateway: forget the relay %q: %w", name, err)
	}
	if !found {
		return ErrNotFound
	}
	s.mu.Lock()
	a := s.relays[relayID]
	s.mu.Unlock()
	if a != nil {
		a.link.Close(relay.CodeDisconnect)
	}
	for _, id := range connections {
		s.drop(id)
	}
	return nil
}

// AddRelayConnection adds a connection to a server the relay of one of the
// person's machines offers right now. Only a server on offer can be added:
// a name typed in could be anything. A project's servers are its file's,
// and are never added.
func (s *Service) AddRelayConnection(ctx context.Context, userID int64, name, relayName, server string) (Connection, error) {
	if err := checkName(name); err != nil {
		return Connection{}, err
	}
	const gone = UserError("That relay is not connected, or no longer offers that server.")
	// A relay is a person's, so its servers go only to that person's own
	// namespace.
	var nsID, relayID int64
	err := s.pool.QueryRow(ctx, `SELECT r.namespace_id, r.id FROM toolrack.relays r JOIN toolrack.namespaces ns ON ns.id = r.namespace_id
		WHERE ns.user_id = $1 AND r.name = $2 AND NOT r.directory`, userID, relayName).Scan(&nsID, &relayID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Connection{}, gone
	}
	if err != nil {
		return Connection{}, fmt.Errorf("gateway: find the relay %q of user %d: %w", relayName, userID, err)
	}
	if _, ok := s.relayLink(relayID, server); !ok {
		return Connection{}, gone
	}
	id, err := s.insertConnection(ctx, nsID, newRow{name: name, kind: KindRelay, relay: relayID, server: server})
	if err != nil {
		return Connection{}, err
	}
	return s.Connection(ctx, nsID, id)
}

// relayed is a session to a server behind a relay. It holds no link: it
// finds the relay each time, so it is never left with one that has gone.
type relayed struct {
	s       *Service
	relayID int64
	server  string
}

func (r *relayed) ListTools(ctx context.Context) ([]*mcp.Tool, error) {
	link, ok := r.s.relayLink(r.relayID, r.server)
	if !ok {
		return nil, ErrRelayOffline
	}
	tools, err := link.ListTools(ctx, r.server)
	if err != nil {
		return nil, err
	}
	if len(tools) > maxToolsListed {
		tools = tools[:maxToolsListed]
	}
	return slices.DeleteFunc(tools, func(t *mcp.Tool) bool { return t == nil }), nil
}

func (r *relayed) CallTool(ctx context.Context, name string, args json.RawMessage) (*mcp.CallToolResult, error) {
	link, ok := r.s.relayLink(r.relayID, r.server)
	if !ok {
		return nil, ErrRelayOffline
	}
	return link.CallTool(ctx, r.server, name, args)
}

// Close ends nothing: the relay's connection is not this session's.
func (*relayed) Close() error { return nil }

// closeRelays ends every relay's connection.
func closeRelays(all map[int64]*attached) {
	for _, a := range all {
		a.link.Close(relay.CodeGoingAway)
		a.once.Do(func() { close(a.done) })
	}
}
