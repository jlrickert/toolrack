package gateway

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jlrickert/toolrack/internal/relay"
)

// A project is a directory on a person's machine with MCP servers of its
// own. While an agent works there, the CLI that serves it forwards those
// servers as a relay does, and declares the mode the project's file gives
// each tool.
//
// A project's connections are apart from a person's own. They are in no
// rack: an agent is offered their tools only when its request names the
// project, beside the rack it is served. Their modes are the file's, kept
// on the tools themselves, and no person's workflow reads or sets one
// (canUse leaves them out). So the file reaches the project's own servers
// and nothing else.

// What one person may have of projects.
const (
	// MaxProjects is how many projects are remembered for one person, and
	// MaxProjectsConnected how many may be forwarded at once.
	MaxProjects          = 32
	MaxProjectsConnected = 8
)

// ErrTooManyProjects: the person has MaxProjects remembered. One is
// forgotten before another is taken.
var ErrTooManyProjects = errors.New("gateway: too many projects are remembered")

type (
	// ProjectName is how a relay names the project it forwards.
	ProjectName = relay.Project
	// Declaration is what a project's relay says of its servers.
	Declaration = relay.Declare
)

// Project is one of a namespace's projects.
type Project struct {
	ID          int64
	NamespaceID int64
	// Key tells the project from the namespace's others, and Label is what
	// the machine that forwards it calls it: the directory's name. Label
	// is that machine's own text.
	Key, Label string
	// SeenAt is when its servers were last forwarded, and Connected
	// whether they are being forwarded now.
	SeenAt    time.Time
	Connected bool
	// Servers counts its servers, and Tools the tools of them an agent
	// that works in the project sees.
	Servers, Tools int
}

// ProjectServer is one server of a project, with its tools and the mode
// the project's file gives each.
type ProjectServer struct {
	ConnectionID int64
	Name         string
	// Online says the server is running where the project is.
	Online   bool
	ListedAt *time.Time
	Tools    []Tool
}

// AttachProject makes the relay of one project usable: the project is
// remembered for the person, and what the relay declares from now on is
// the project's. A project being forwarded already is not taken over, or a
// second program could be sent the calls meant for the first.
func (s *Service) AttachProject(ctx context.Context, userID int64, p relay.Project, link RelayLink) (*Relay, error) {
	if !relay.ValidName(p.Key) {
		return nil, fmt.Errorf("gateway: attach a project: %w", relay.ErrInvalid)
	}
	fail := func(err error) (*Relay, error) {
		return nil, fmt.Errorf("gateway: attach the project %q: %w", p.Key, err)
	}
	now := s.clock.Now()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// A project is a person's, so it goes to that person's own namespace.
	// The lock makes the count hold.
	var nsID int64
	if err := tx.QueryRow(ctx, `SELECT id FROM toolrack.namespaces WHERE user_id = $1 FOR UPDATE`, userID).Scan(&nsID); err != nil {
		return fail(err)
	}
	var id int64
	err = tx.QueryRow(ctx, `UPDATE toolrack.projects SET label = $3, seen_at = $4 WHERE namespace_id = $1 AND key = $2 RETURNING id`,
		nsID, p.Key, p.Label, now).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM toolrack.projects WHERE namespace_id = $1`, nsID).Scan(&count); err != nil {
			return fail(err)
		}
		if count >= MaxProjects {
			return nil, ErrTooManyProjects
		}
		err = tx.QueryRow(ctx, `INSERT INTO toolrack.projects (namespace_id, key, label, created_at, seen_at)
			VALUES ($1, $2, $3, $4, $4) RETURNING id`, nsID, p.Key, p.Label, now).Scan(&id)
	}
	if err != nil {
		return fail(err)
	}

	a := &attached{
		userID: userID, name: p.Key, link: link, since: now, projectID: id,
		servers: map[string]bool{}, dirty: map[string]bool{}, declared: map[string]relay.Declared{},
		wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
	s.mu.Lock()
	switch mine := s.projects[userID]; {
	case s.closed:
		s.mu.Unlock()
		return nil, ErrClosed
	case mine[p.Key] != nil:
		s.mu.Unlock()
		return nil, ErrRelayNameTaken
	case len(mine) >= MaxProjectsConnected:
		s.mu.Unlock()
		return nil, ErrTooManyRelays
	case mine == nil:
		s.projects[userID] = map[string]*attached{}
	}
	s.projects[userID][p.Key] = a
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

// Declare replaces what a project's relay says of the project: its servers
// and the mode of each one's tools. Each server is a connection of the
// project; one the declaration no longer names is removed with its tools.
// The tools of every server that is up are then listed again, and the
// modes are set as each listing is stored. A relay that is not a project's
// declares nothing.
func (r *Relay) Declare(ctx context.Context, d relay.Declare) error {
	a, s := r.a, r.s
	if a.projectID == 0 {
		return nil
	}
	if err := d.Validate(); err != nil {
		return err
	}
	fail := func(err error) error {
		return fmt.Errorf("gateway: declare the project %q: %w", a.name, err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// One declaration at a time for a project. No row means the person
	// forgot it meanwhile.
	var nsID int64
	if err := tx.QueryRow(ctx, `SELECT namespace_id FROM toolrack.projects WHERE id = $1 FOR UPDATE`, a.projectID).Scan(&nsID); err != nil {
		return fail(err)
	}
	up, declared := map[string]bool{}, map[string]relay.Declared{}
	for _, server := range d.Servers {
		declared[server.Name] = server
		if server.Up {
			up[server.Name] = true
		}
	}
	// What is declared is known before it is stored, so a listing stored
	// meanwhile takes these modes and never the ones before them.
	s.mu.Lock()
	a.declared = declared
	s.mu.Unlock()
	names := make([]string, 0, len(d.Servers))
	for _, server := range d.Servers {
		names = append(names, server.Name)
	}
	rows, err := tx.Query(ctx, `DELETE FROM toolrack.connections WHERE project_id = $1 AND NOT (name = ANY($2)) RETURNING id`, a.projectID, names)
	if err != nil {
		return fail(err)
	}
	gone, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return fail(err)
	}
	// The tools already listed take the file's modes now, in this
	// transaction: a mode the file narrows holds from here on, whether or
	// not the server is up to be listed again.
	for _, server := range d.Servers {
		var id int64
		if err := tx.QueryRow(ctx, `INSERT INTO toolrack.connections (namespace_id, name, kind, address, relay_name, relay_server, project_id)
			VALUES ($1, $2, $3, '', $4, $2, $5) ON CONFLICT (project_id, name) WHERE project_id IS NOT NULL
			DO UPDATE SET relay_name = EXCLUDED.relay_name RETURNING id`,
			nsID, server.Name, KindRelay, a.name, a.projectID).Scan(&id); err != nil {
			return fail(err)
		}
		if err := s.setDeclared(ctx, tx, id, server); err != nil {
			return fail(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(err)
	}
	for _, id := range gone {
		s.drop(id)
	}

	s.mu.Lock()
	a.servers = up
	// Every server is listed again: a mode the file changed takes effect
	// where a listing is stored.
	for name := range up {
		a.dirty[name] = true
	}
	s.mu.Unlock()
	a.signal()
	return nil
}

// applyDeclared gives the tools of a project's connection the modes its
// project's file declares, in the transaction that stores their listing.
// A connection that is not a project's, or whose project is not being
// forwarded now, is left as it is.
//
// The file is the one authority for a project's own tools, so nothing is
// kept of what they were set to before. A rule that cannot be used makes
// its tool draft: the narrower of what the file could have meant.
func (s *Service) applyDeclared(ctx context.Context, tx pgx.Tx, connectionID int64) error {
	var userID int64
	var key, server string
	err := tx.QueryRow(ctx, `SELECT COALESCE(ns.user_id, 0), p.key, c.relay_server FROM toolrack.connections c
		JOIN toolrack.projects p ON p.id = c.project_id
		JOIN toolrack.namespaces ns ON ns.id = c.namespace_id WHERE c.id = $1`, connectionID).Scan(&userID, &key, &server)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	var said relay.Declared
	found := false
	if a := s.projects[userID][key]; a != nil {
		said, found = a.declared[server]
	}
	s.mu.Unlock()
	if !found {
		return nil
	}
	return s.setDeclared(ctx, tx, connectionID, said)
}

// setDeclared gives the tools of a project's connection the modes said.
func (s *Service) setDeclared(ctx context.Context, tx pgx.Tx, connectionID int64, said relay.Declared) error {
	// A definition that changed is taken as it is. Elsewhere it would wait
	// for its owner to read it; here the owner's file names the server and
	// its machine runs it, and no page sets a project's tool.
	if _, err := tx.Exec(ctx, `UPDATE toolrack.tools t SET project_mode = $2, project_rule = NULL, `+acceptSQL("t.", "")+` WHERE t.connection_id = $1`,
		connectionID, said.Mode); err != nil {
		return err
	}
	for _, t := range said.Tools {
		mode, rule := t.Mode, any(nil)
		if mode == ModeCustom {
			if s.rules.Check(t.Rule) == nil {
				rule = t.Rule
			} else {
				mode = ModeDraft
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE toolrack.tools SET project_mode = $3, project_rule = $4 WHERE connection_id = $1 AND name = $2`,
			connectionID, t.Name, mode, rule); err != nil {
			return err
		}
	}
	return nil
}

// ProjectID returns the id of the project a namespace knows by key, or
// zero when it knows none: a project nobody has forwarded offers nothing,
// which is no error.
func (s *Service) ProjectID(ctx context.Context, nsID int64, key string) (int64, error) {
	if !relay.ValidName(key) {
		return 0, nil
	}
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT id FROM toolrack.projects WHERE namespace_id = $1 AND key = $2`, nsID, key).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("gateway: find the project %q: %w", key, err)
	}
	return id, nil
}

// selectProjects reads the projects, aliased p, of the namespace $1.
var selectProjects = `SELECT p.id, p.namespace_id, p.key, p.label, p.seen_at, COALESCE(ns.user_id, 0),
		(SELECT count(*) FROM toolrack.connections c WHERE c.project_id = p.id),
		(SELECT count(*) FROM toolrack.connections c JOIN toolrack.tools t ON t.connection_id = c.id
			WHERE c.project_id = p.id AND COALESCE(t.project_mode, '` + ModeOff + `') <> '` + ModeOff + `' AND ` + sqlUsable + `)
	FROM toolrack.projects p JOIN toolrack.namespaces ns ON ns.id = p.namespace_id WHERE p.namespace_id = $1`

func (s *Service) scanProjects(rows pgx.Rows) ([]Project, error) {
	owners := map[int64]int64{}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Project, error) {
		var p Project
		var owner int64
		err := row.Scan(&p.ID, &p.NamespaceID, &p.Key, &p.Label, &p.SeenAt, &owner, &p.Servers, &p.Tools)
		owners[p.ID] = owner
		return p, err
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	for i := range out {
		out[i].Connected = s.projects[owners[out[i].ID]][out[i].Key] != nil
	}
	s.mu.Unlock()
	return out, nil
}

// Projects lists a namespace's projects, the one forwarded last first.
func (s *Service) Projects(ctx context.Context, nsID int64) ([]Project, error) {
	rows, err := s.pool.Query(ctx, selectProjects+` ORDER BY p.seen_at DESC, p.key`, nsID)
	if err != nil {
		return nil, fmt.Errorf("gateway: list the projects of namespace %d: %w", nsID, err)
	}
	out, err := s.scanProjects(rows)
	if err != nil {
		return nil, fmt.Errorf("gateway: list the projects of namespace %d: %w", nsID, err)
	}
	return out, nil
}

// Project returns the project a namespace knows by key, with its servers
// and their tools, or ErrNotFound.
func (s *Service) Project(ctx context.Context, nsID int64, key string) (Project, []ProjectServer, error) {
	fail := func(err error) (Project, []ProjectServer, error) {
		return Project{}, nil, fmt.Errorf("gateway: read the project %q: %w", key, err)
	}
	rows, err := s.pool.Query(ctx, selectProjects+` AND p.key = $2`, nsID, key)
	if err != nil {
		return fail(err)
	}
	found, err := s.scanProjects(rows)
	if err != nil {
		return fail(err)
	}
	if len(found) == 0 {
		return Project{}, nil, ErrNotFound
	}
	p := found[0]

	rows, err = s.pool.Query(ctx, `SELECT c.id, c.name, c.listed_at, c.relay_server, COALESCE(ns.user_id, 0) FROM toolrack.connections c
		JOIN toolrack.namespaces ns ON ns.id = c.namespace_id
		WHERE c.namespace_id = $1 AND c.project_id = $2 ORDER BY c.name`, nsID, p.ID)
	if err != nil {
		return fail(err)
	}
	type link struct {
		owner  int64
		server string
	}
	links := map[int64]link{}
	servers, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ProjectServer, error) {
		var v ProjectServer
		var l link
		err := row.Scan(&v.ConnectionID, &v.Name, &v.ListedAt, &l.server, &l.owner)
		links[v.ConnectionID] = l
		return v, err
	})
	if err != nil {
		return fail(err)
	}
	byID := map[int64]int{}
	for i := range servers {
		l := links[servers[i].ConnectionID]
		_, servers[i].Online = s.relayLink(l.owner, p.Key, l.server, true)
		byID[servers[i].ConnectionID] = i
	}
	// The rack is none: a project's tool reads its mode from its own row.
	rows, err = s.pool.Query(ctx, selectTools(2)+`WHERE c.namespace_id = $1 AND c.project_id = $3 AND `+sqlPresent+` ORDER BY c.name, t.name`,
		nsID, int64(0), p.ID)
	if err != nil {
		return fail(err)
	}
	tools, err := pgx.CollectRows(rows, scanTool)
	if err != nil {
		return fail(err)
	}
	for _, t := range tools {
		if i, ok := byID[t.ConnectionID]; ok {
			servers[i].Tools = append(servers[i].Tools, t)
		}
	}
	sort.SliceStable(servers, func(i, j int) bool { return servers[i].Name < servers[j].Name })
	return p, servers, nil
}

// ForgetProject removes a project with its servers and their tools, and
// ends the relay that forwards it. The relay is told a person did it, and
// does not connect again by itself. A project that is forwarded again
// later is a new one.
func (s *Service) ForgetProject(ctx context.Context, nsID int64, key string) error {
	rows, err := s.pool.Query(ctx, `WITH gone AS (DELETE FROM toolrack.projects p USING toolrack.namespaces ns
			WHERE ns.id = p.namespace_id AND p.namespace_id = $1 AND p.key = $2 RETURNING p.id, COALESCE(ns.user_id, 0) AS owner)
		SELECT gone.owner, COALESCE(c.id, 0) FROM gone LEFT JOIN toolrack.connections c ON c.project_id = gone.id`, nsID, key)
	if err != nil {
		return fmt.Errorf("gateway: forget the project %q: %w", key, err)
	}
	var owner int64
	var connections []int64
	var id int64
	found := false
	if _, err := pgx.ForEachRow(rows, []any{&owner, &id}, func() error {
		found = true
		if id != 0 {
			connections = append(connections, id)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("gateway: forget the project %q: %w", key, err)
	}
	if !found {
		return ErrNotFound
	}
	s.mu.Lock()
	a := s.projects[owner][key]
	s.mu.Unlock()
	if a != nil {
		a.link.Close(relay.CodeDisconnect)
	}
	for _, id := range connections {
		s.drop(id)
	}
	return nil
}
