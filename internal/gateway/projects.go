package gateway

import (
	"context"
	"errors"
	"fmt"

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

type (
	// ProjectName is how a relay names the project it forwards.
	ProjectName = relay.Project
	// Declaration is what a project's relay says of its servers.
	Declaration = relay.Declare
)

// Declare replaces what a project's relay says of the project: its servers
// and the mode of each one's tools. Each server is a connection of the
// project; one the declaration no longer names is removed with its tools.
// The tools of every server that is up are then listed again, and the
// modes are set as each listing is stored. A relay that is not a project's
// declares nothing.
func (r *Relay) Declare(ctx context.Context, d relay.Declare) error {
	a, s := r.a, r.s
	if !a.directory {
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
	if err := tx.QueryRow(ctx, `SELECT namespace_id FROM toolrack.relays WHERE id = $1 FOR UPDATE`, a.relayID).Scan(&nsID); err != nil {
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
	rows, err := tx.Query(ctx, `DELETE FROM toolrack.connections WHERE relay_id = $1 AND NOT (name = ANY($2)) RETURNING id`, a.relayID, names)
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
		if err := tx.QueryRow(ctx, `INSERT INTO toolrack.connections (namespace_id, name, kind, address, relay_server, relay_id, directory)
			VALUES ($1, $2, $3, '', $2, $4, true) ON CONFLICT (relay_id, name) WHERE directory
			DO UPDATE SET relay_server = EXCLUDED.relay_server RETURNING id`,
			nsID, server.Name, KindRelay, a.relayID).Scan(&id); err != nil {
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
	var relayID int64
	var server string
	err := tx.QueryRow(ctx, `SELECT c.relay_id, c.relay_server FROM toolrack.connections c WHERE c.id = $1 AND c.directory`, connectionID).Scan(&relayID, &server)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	var said relay.Declared
	found := false
	if a := s.relays[relayID]; a != nil {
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
	if _, err := tx.Exec(ctx, `UPDATE toolrack.tools t SET declared_mode = $2, declared_rule = NULL, `+acceptSQL("t.", "")+` WHERE t.connection_id = $1`,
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
		if _, err := tx.Exec(ctx, `UPDATE toolrack.tools SET declared_mode = $3, declared_rule = $4 WHERE connection_id = $1 AND name = $2`,
			connectionID, t.Name, mode, rule); err != nil {
			return err
		}
	}
	return nil
}

// ProjectID returns the id of the relay of the project a namespace knows by key, or
// zero when it knows none: a project nobody has forwarded offers nothing,
// which is no error.
func (s *Service) ProjectID(ctx context.Context, nsID int64, key string) (int64, error) {
	if !relay.ValidName(key) {
		return 0, nil
	}
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT id FROM toolrack.relays WHERE namespace_id = $1 AND name = $2 AND directory`, nsID, key).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("gateway: find the project %q: %w", key, err)
	}
	return id, nil
}
