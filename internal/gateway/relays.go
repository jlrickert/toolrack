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
	// ErrTooManyRelays: the person has MaxRelays connected.
	ErrTooManyRelays = errors.New("gateway: too many relays are connected")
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
	userID int64
	name   string
	link   RelayLink
	since  time.Time

	// servers is what the relay offers now, and dirty the servers whose
	// tools are to be listed again. Service.mu guards both.
	servers map[string]bool
	dirty   map[string]bool
	// wake has room for one signal that dirty is not empty.
	wake chan struct{}
	// done is closed when the relay is detached.
	done chan struct{}
	once sync.Once

	// projectID is the project this relay forwards the servers of, or zero
	// for a person's own relay. name is then the project's key, and
	// declared what its file says of each server. Service.mu guards
	// declared.
	projectID int64
	declared  map[string]relay.Declared
}

// Relay is the gateway's side of a connected relay. Whoever attached it
// tells it what the relay says, and detaches it when the relay is gone.
type Relay struct {
	s *Service
	a *attached
}

// AttachRelay makes a connected relay usable: connections that name it are
// served through link from now on. The relay offers nothing until Offer.
func (s *Service) AttachRelay(userID int64, name string, link RelayLink) (*Relay, error) {
	if !relay.ValidName(name) {
		return nil, fmt.Errorf("gateway: attach a relay: %w", relay.ErrInvalid)
	}
	a := &attached{
		userID: userID, name: name, link: link, since: s.clock.Now(),
		servers: map[string]bool{}, dirty: map[string]bool{},
		wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
	s.mu.Lock()
	switch mine := s.relays[userID]; {
	case s.closed:
		s.mu.Unlock()
		return nil, ErrClosed
	case mine[name] != nil:
		s.mu.Unlock()
		return nil, ErrRelayNameTaken
	case len(mine) >= MaxRelays:
		s.mu.Unlock()
		return nil, ErrTooManyRelays
	case mine == nil:
		s.relays[userID] = map[string]*attached{}
	}
	s.relays[userID][name] = a
	s.mu.Unlock()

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
	if r.a.projectID != 0 {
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
	all := s.relays
	if a.projectID != 0 {
		all = s.projects
	}
	if mine := all[a.userID]; mine[a.name] == a {
		delete(mine, a.name)
		if len(mine) == 0 {
			delete(all, a.userID)
		}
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

		ctx, cancel := context.WithTimeout(s.ctx, owedTimeout)
		rows, err := s.pool.Query(ctx, `SELECT c.id, c.relay_server FROM toolrack.connections c
			JOIN toolrack.namespaces ns ON ns.id = c.namespace_id
			WHERE ns.user_id = $1 AND c.kind = $2 AND c.relay_name = $3
				AND c.project_id IS NOT DISTINCT FROM NULLIF($4::bigint, 0)`, a.userID, KindRelay, a.name, a.projectID)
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

// relayLink returns the link to a person's relay, if it is connected and
// offers server. With project, name is the key of a project of theirs,
// and the relay is the one that forwards it.
func (s *Service) relayLink(userID int64, name, server string, project bool) (RelayLink, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.relays[userID][name]
	if project {
		a = s.projects[userID][name]
	}
	if a == nil || !a.servers[server] {
		return nil, false
	}
	return a.link, true
}

// Online reports whether a connection can be used right now as far as
// toolrackd can tell without trying: always for a remote one, and for a
// relay connection when its relay is connected and offers its server.
func (s *Service) Online(c Connection) bool {
	if c.Kind != KindRelay {
		return true
	}
	_, ok := s.relayLink(c.Owner, c.RelayName, c.RelayServer, false)
	return ok
}

// RelayInfo is one of a person's connected relays.
type RelayInfo struct {
	Name string
	// Since is when it connected.
	Since  time.Time
	Offers []RelayOffer
}

// RelayOffer is a server a relay offers. ConnectionID and ConnectionName
// are the connection that uses it, or zero and empty when it has not been
// added.
type RelayOffer struct {
	Server         string
	ConnectionID   int64
	ConnectionName string
}

// Relays lists a person's connected relays by name, with what each offers.
func (s *Service) Relays(ctx context.Context, userID int64) ([]RelayInfo, error) {
	s.mu.Lock()
	out := make([]RelayInfo, 0, len(s.relays[userID]))
	for _, a := range s.relays[userID] {
		info := RelayInfo{Name: a.name, Since: a.since}
		for server := range a.servers {
			info.Offers = append(info.Offers, RelayOffer{Server: server})
		}
		sort.Slice(info.Offers, func(i, j int) bool { return info.Offers[i].Server < info.Offers[j].Server })
		out = append(out, info)
	}
	s.mu.Unlock()
	if len(out) == 0 {
		return nil, nil
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	type key struct{ relay, server string }
	added := map[key]RelayOffer{}
	rows, err := s.pool.Query(ctx, `SELECT c.id, c.name, c.relay_name, c.relay_server FROM toolrack.connections c
		JOIN toolrack.namespaces ns ON ns.id = c.namespace_id
		WHERE ns.user_id = $1 AND c.kind = $2 AND c.project_id IS NULL`, userID, KindRelay)
	if err == nil {
		var o RelayOffer
		var k key
		_, err = pgx.ForEachRow(rows, []any{&o.ConnectionID, &o.ConnectionName, &k.relay, &k.server}, func() error {
			added[k] = o
			return nil
		})
	}
	if err != nil {
		return nil, fmt.Errorf("gateway: list relay connections: %w", err)
	}
	for _, info := range out {
		for i, offer := range info.Offers {
			if c, ok := added[key{info.Name, offer.Server}]; ok {
				info.Offers[i].ConnectionID, info.Offers[i].ConnectionName = c.ConnectionID, c.ConnectionName
			}
		}
	}
	return out, nil
}

// DisconnectRelay ends one of a person's relays, or returns ErrNotFound. The
// relay is told a person did it, and does not connect again by itself.
func (s *Service) DisconnectRelay(userID int64, name string) error {
	s.mu.Lock()
	a := s.relays[userID][name]
	s.mu.Unlock()
	if a == nil {
		return ErrNotFound
	}
	a.link.Close(relay.CodeDisconnect)
	return nil
}

// AddRelayConnection adds a connection to a server one of the person's
// relays offers right now. Only a server on offer can be added: a name
// typed in could be anything.
func (s *Service) AddRelayConnection(ctx context.Context, userID int64, name, relayName, server string) (Connection, error) {
	if err := checkName(name); err != nil {
		return Connection{}, err
	}
	if _, ok := s.relayLink(userID, relayName, server, false); !ok {
		return Connection{}, UserError("That relay is not connected, or no longer offers that server.")
	}
	// A relay is a person's, so its servers go only to that person's own
	// namespace.
	var nsID int64
	if err := s.pool.QueryRow(ctx, `SELECT id FROM toolrack.namespaces WHERE user_id = $1`, userID).Scan(&nsID); err != nil {
		return Connection{}, fmt.Errorf("gateway: find the namespace of user %d: %w", userID, err)
	}
	id, err := s.insertConnection(ctx, nsID, newRow{name: name, kind: KindRelay, relay: relayName, server: server})
	if err != nil {
		return Connection{}, err
	}
	return s.Connection(ctx, nsID, id)
}

// relayed is a session to a server behind a relay. It holds no link: it
// finds the person's relay each time, so it is never left with one that
// has gone.
type relayed struct {
	s             *Service
	userID        int64
	relay, server string
	// project says relay is a project's key and not a relay's name.
	project bool
}

func (r *relayed) ListTools(ctx context.Context) ([]*mcp.Tool, error) {
	link, ok := r.s.relayLink(r.userID, r.relay, r.server, r.project)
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
	link, ok := r.s.relayLink(r.userID, r.relay, r.server, r.project)
	if !ok {
		return nil, ErrRelayOffline
	}
	return link.CallTool(ctx, r.server, name, args)
}

// Close ends nothing: the relay's connection is not this session's.
func (*relayed) Close() error { return nil }

// closeRelays ends every relay's connection.
func closeRelays(sets ...map[int64]map[string]*attached) {
	for _, all := range sets {
		for _, mine := range all {
			for _, a := range mine {
				a.link.Close(relay.CodeGoingAway)
				a.once.Do(func() { close(a.done) })
			}
		}
	}
}
