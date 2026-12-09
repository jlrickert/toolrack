package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/jlrickert/toolrack/internal/netguard"
)

// Tool is one entry of the catalog: a tool a connection's server offered
// when it was last listed. Its name, title, description, and schema are the
// server's own text.
type Tool struct {
	ID           int64
	ConnectionID int64
	Name         string
	Title        string
	Description  string
	// Schema is the JSON schema of the tool's arguments.
	Schema json.RawMessage
	// ReadOnly is the server's claim that the tool changes nothing.
	ReadOnly bool
	// Hash identifies the definition. While it differs from AcceptedHash the
	// tool is held back, and the Accepted fields are what its owner last saw.
	Hash, AcceptedHash                 string
	AcceptedTitle, AcceptedDescription string
	AcceptedSchema                     json.RawMessage
	Mode                               string
	FirstSeenAt                        time.Time
	// MissingAt is when the server stopped offering the tool, or nil.
	MissingAt *time.Time
	// FullName is the name an agent sees.
	FullName string
}

// Changed reports whether the definition differs from the one accepted.
func (t Tool) Changed() bool { return t.Hash != t.AcceptedHash }

// Missing reports whether the server no longer offers the tool.
func (t Tool) Missing() bool { return t.MissingAt != nil }

// toolName is what MCP allows in a tool's name.
var toolName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// Unusable says why the tool cannot be offered to an agent whatever its
// mode, or is empty when it can.
func (t Tool) Unusable() string {
	switch {
	case !toolName.MatchString(t.FullName) || len(t.FullName) > maxToolName:
		return "Its name has characters an agent cannot use, or is too long."
	case !objectSchema(t.Schema):
		return "It does not describe its arguments as an object."
	}
	return ""
}

// Offered reports whether an agent sees the tool.
func (t Tool) Offered() bool {
	return t.Mode == ModeDirect && !t.Changed() && !t.Missing() && t.Unusable() == ""
}

// sqlOffered is Offered as a condition on toolrack.tools aliased t joined
// to toolrack.connections aliased c. A test holds the two to each other.
const sqlOffered = `t.mode = 'direct' AND t.hash = t.accepted_hash AND t.missing_at IS NULL
	AND (c.name || '` + Separator + `' || t.name) ~ '^[A-Za-z0-9_.-]{1,128}$'
	AND jsonb_typeof(t.input_schema) = 'object' AND t.input_schema->>'type' = 'object'`

// objectSchema reports whether schema is a JSON object whose type is
// "object", which is what a tool's arguments must be.
func objectSchema(schema json.RawMessage) bool {
	var s struct {
		Type any `json:"type"`
	}
	if !bytes.HasPrefix(bytes.TrimSpace(schema), []byte("{")) || json.Unmarshal(schema, &s) != nil {
		return false
	}
	return s.Type == "object"
}

// definition is what a hash covers: what an agent is shown.
type definition struct {
	Name        string          `json:"name"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
}

func (d definition) hash() string {
	b, _ := json.Marshal(d)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// listed is one tool from a listing, checked and ready to store.
type listed struct {
	definition
	readOnly bool
}

// readListing turns what a server sent into entries to store. A tool whose
// name or size is out of bounds is left out, and counted.
func readListing(tools []*mcp.Tool) (out []listed, skipped int) {
	seen := map[string]bool{}
	for _, t := range tools {
		if t == nil || !storableName(t.Name) || seen[t.Name] ||
			len(t.Description) > maxDescription || len(t.Title) > 1024 ||
			!utf8.ValidString(t.Description) || !utf8.ValidString(t.Title) {
			skipped++
			continue
		}
		// Marshalling a decoded value writes object keys in order, so the
		// same schema always gives the same bytes.
		schema, err := json.Marshal(t.InputSchema)
		if err != nil || len(schema) > maxSchema {
			skipped++
			continue
		}
		seen[t.Name] = true
		l := listed{definition: definition{
			Name: t.Name, Title: clean(t.Title), Description: clean(t.Description), Schema: schema,
		}}
		if t.Annotations != nil {
			l.readOnly = t.Annotations.ReadOnlyHint
		}
		out = append(out, l)
	}
	return out, skipped
}

// storableName reports whether a tool's name can be kept: printable text of
// a sane length. Whether an agent can use it is a separate question.
func storableName(name string) bool {
	if name == "" || len(name) > 256 || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// clean removes NUL, which the database does not store.
func clean(s string) string { return strings.ReplaceAll(s, "\x00", "") }

// Refreshed says what a listing found.
type Refreshed struct {
	// Tools is how many the server offers now; New, how many it had not
	// offered before; Changed, how many now wait to be accepted; Missing,
	// how many it stopped offering; Skipped, how many could not be kept.
	Tools, New, Changed, Missing, Skipped int
}

// Errors from a listing, in words for the connection's owner. The cause goes
// to the log: it may carry the server's own text.
const (
	errRefusedAddress = UserError("That address is not one this server may reach. Its administrator decides which private addresses are allowed.")
	errUnreachable    = UserError("The server could not be reached, or did not answer as an MCP server. Check the address and the credential.")
	// errUnreadableCredential is for a stored credential that did not open.
	errUnreadableCredential = UserError("This connection's credential can no longer be read. Enter it again.")
)

// Refresh lists a connection's tools again and brings the catalog up to
// date. It always opens a new session, so it also recovers from a server
// that restarted.
func (s *Service) Refresh(ctx context.Context, userID, connectionID int64) (Refreshed, error) {
	if _, err := s.Connection(ctx, userID, connectionID); err != nil {
		return Refreshed{}, err
	}
	return s.refresh(ctx, connectionID)
}

// noticeGap is the least time between two listings a server asked for by
// saying its tools changed.
const noticeGap = 5 * time.Second

// noticed is called when a connection's server says its tools changed.
// Nobody is waiting for the answer, and the server may say so as often as
// it likes: one listing runs at a time for a connection, one more is
// remembered while it does, and the rest are dropped.
func (s *Service) noticed(connectionID int64) {
	s.mu.Lock()
	if _, running := s.relisting[connectionID]; running {
		s.relisting[connectionID] = true
		s.mu.Unlock()
		return
	}
	s.relisting[connectionID] = false
	s.mu.Unlock()

	started := s.spawn(func() {
		for {
			s.relist(connectionID)
			s.mu.Lock()
			again := s.relisting[connectionID]
			if again {
				s.relisting[connectionID] = false
			} else {
				delete(s.relisting, connectionID)
			}
			s.mu.Unlock()
			if !again {
				return
			}
			select {
			case <-s.ctx.Done():
				s.mu.Lock()
				delete(s.relisting, connectionID)
				s.mu.Unlock()
				return
			case <-time.After(noticeGap):
			}
		}
	})
	if !started {
		s.mu.Lock()
		delete(s.relisting, connectionID)
		s.mu.Unlock()
	}
}

// relist lists a connection's tools over the session that carried the
// notice, which stays open.
func (s *Service) relist(connectionID int64) {
	ctx, cancel := context.WithTimeout(s.ctx, 2*s.listTimeout)
	defer cancel()
	_, err := s.list(ctx, connectionID, false)
	// No row means the connection was removed meanwhile.
	if err != nil && !errors.Is(err, pgx.ErrNoRows) && s.ctx.Err() == nil {
		s.log.Warn("gateway: listing tools after a change notice failed", "connection", connectionID, "error", err)
	}
}

// refresh lists a connection's tools over a new session. When the server
// or the stored credential is what failed, the connection is marked and
// the error is in words for its owner. Any other failure is toolrackd's
// own and is returned as it is.
func (s *Service) refresh(ctx context.Context, connectionID int64) (Refreshed, error) {
	r, err := s.list(ctx, connectionID, true)
	if err == nil {
		return r, nil
	}
	if !unusable(err) {
		return Refreshed{}, fmt.Errorf("gateway: list the tools of connection %d: %w", connectionID, err)
	}
	s.log.Warn("gateway: listing tools failed", "connection", connectionID, "error", err)
	// The caller's context may be what ran out; the mark is still owed.
	mark, cancel := context.WithTimeout(context.WithoutCancel(ctx), markTimeout)
	defer cancel()
	if _, dbErr := s.pool.Exec(mark, `UPDATE toolrack.connections SET listed_at = $2, list_failed = true WHERE id = $1`,
		connectionID, s.clock.Now()); dbErr != nil {
		return Refreshed{}, fmt.Errorf("gateway: mark connection %d as unreachable: %w", connectionID, dbErr)
	}
	switch {
	case errors.Is(err, errCredential):
		return Refreshed{}, errUnreadableCredential
	case errors.Is(err, netguard.ErrRefused):
		return Refreshed{}, errRefusedAddress
	}
	return Refreshed{}, errUnreachable
}

// markTimeout bounds a write made after the caller's own time has run out.
const markTimeout = 10 * time.Second

// list asks the server for its tools and stores them.
func (s *Service) list(ctx context.Context, connectionID int64, fresh bool) (Refreshed, error) {
	if fresh {
		s.drop(connectionID)
	}
	ctx, cancel := context.WithTimeout(ctx, s.listTimeout)
	defer cancel()
	conn, err := s.connect(ctx, connectionID)
	if err != nil {
		return Refreshed{}, err
	}
	tools, err := conn.ListTools(ctx)
	if err != nil {
		s.drop(connectionID)
		return Refreshed{}, fromUpstream(err)
	}
	entries, skipped := readListing(tools)
	r, err := s.store(ctx, connectionID, entries)
	r.Skipped = skipped
	return r, err
}

// store writes a listing into the catalog.
//
//   - A tool not seen before is added hidden, its definition accepted as it
//     is: its owner reads it when they turn it on.
//   - A hidden tool takes a new definition the same way.
//   - A tool agents can call keeps its accepted definition when the server
//     changes it, and so is held back until its owner accepts the new one.
//   - A tool the server no longer lists is kept and marked missing.
func (s *Service) store(ctx context.Context, connectionID int64, entries []listed) (Refreshed, error) {
	r := Refreshed{Tools: len(entries)}
	now := s.clock.Now()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return r, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// One listing at a time for a connection. No row means it was removed.
	var one int
	if err := tx.QueryRow(ctx, `SELECT 1 FROM toolrack.connections WHERE id = $1 FOR UPDATE`, connectionID).Scan(&one); err != nil {
		return r, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name)
		h := e.hash()
		var isNew, changed bool
		err := tx.QueryRow(ctx, `
			INSERT INTO toolrack.tools AS t (connection_id, name, title, description, input_schema, read_only,
				hash, accepted_hash, accepted_title, accepted_description, accepted_schema, first_seen_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $7, $3, $4, $5, $8)
			ON CONFLICT (connection_id, name) DO UPDATE SET
				title = EXCLUDED.title, description = EXCLUDED.description,
				input_schema = EXCLUDED.input_schema, read_only = EXCLUDED.read_only,
				hash = EXCLUDED.hash, missing_at = NULL,
				accepted_hash = CASE WHEN t.mode = 'hidden' THEN EXCLUDED.hash ELSE t.accepted_hash END,
				accepted_title = CASE WHEN t.mode = 'hidden' THEN EXCLUDED.title ELSE t.accepted_title END,
				accepted_description = CASE WHEN t.mode = 'hidden' THEN EXCLUDED.description ELSE t.accepted_description END,
				accepted_schema = CASE WHEN t.mode = 'hidden' THEN EXCLUDED.input_schema ELSE t.accepted_schema END
			RETURNING (xmax = 0), hash <> accepted_hash`,
			connectionID, e.Name, e.Title, e.Description, []byte(e.Schema), e.readOnly, h, now).Scan(&isNew, &changed)
		if err != nil {
			return r, err
		}
		if isNew {
			r.New++
		}
		if changed {
			r.Changed++
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE toolrack.tools SET missing_at = $2
		WHERE connection_id = $1 AND missing_at IS NULL AND NOT (name = ANY($3))`, connectionID, now, names)
	if err != nil {
		return r, err
	}
	r.Missing = int(tag.RowsAffected())
	if _, err := tx.Exec(ctx, `UPDATE toolrack.connections SET listed_at = $2, list_failed = false WHERE id = $1`, connectionID, now); err != nil {
		return r, err
	}
	return r, tx.Commit(ctx)
}

const toolColumns = `t.id, t.connection_id, t.name, t.title, t.description, t.input_schema, t.read_only,
	t.hash, t.accepted_hash, t.accepted_title, t.accepted_description, t.accepted_schema,
	t.mode, t.first_seen_at, t.missing_at, c.name`

func scanTool(row pgx.Row) (Tool, error) {
	var t Tool
	var connection string
	var schema, accepted []byte
	err := row.Scan(&t.ID, &t.ConnectionID, &t.Name, &t.Title, &t.Description, &schema, &t.ReadOnly,
		&t.Hash, &t.AcceptedHash, &t.AcceptedTitle, &t.AcceptedDescription, &accepted,
		&t.Mode, &t.FirstSeenAt, &t.MissingAt, &connection)
	if errors.Is(err, pgx.ErrNoRows) {
		return Tool{}, ErrNotFound
	}
	t.Schema, t.AcceptedSchema = schema, accepted
	t.FullName = connection + Separator + t.Name
	return t, err
}

// The states a list of tools can be narrowed to.
const (
	StateAny     = ""
	StateDirect  = "direct"
	StateHidden  = "hidden"
	StateChanged = "changed"
	StateMissing = "missing"
)

// ToolFilter narrows and pages a connection's tools.
type ToolFilter struct {
	// Query matches part of a name, title, or description.
	Query string
	// State is one of the State constants.
	State         string
	Limit, Offset int
}

// Tools lists one connection's tools by name, and how many match in all.
func (s *Service) Tools(ctx context.Context, userID, connectionID int64, f ToolFilter) ([]Tool, int, error) {
	where := canUse + ` AND c.id = $2`
	args := []any{userID, connectionID}
	if q := strings.TrimSpace(f.Query); q != "" {
		args = append(args, "%"+likeEscape(q)+"%")
		where += ` AND (t.name ILIKE $3 OR t.title ILIKE $3 OR t.description ILIKE $3)`
	}
	switch f.State {
	case StateDirect:
		where += ` AND t.mode = 'direct' AND t.missing_at IS NULL`
	case StateHidden:
		where += ` AND t.mode = 'hidden' AND t.missing_at IS NULL`
	case StateChanged:
		where += ` AND t.hash <> t.accepted_hash AND t.missing_at IS NULL`
	case StateMissing:
		where += ` AND t.missing_at IS NOT NULL`
	}
	from := ` FROM toolrack.tools t JOIN toolrack.connections c ON c.id = t.connection_id WHERE ` + where

	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*)`+from, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := f.Limit
	if limit <= 0 || limit > maxToolsListed {
		limit = maxToolsListed
	}
	args = append(args, limit, max(f.Offset, 0))
	// Tools waiting to be accepted come first: they need their owner.
	rows, err := s.pool.Query(ctx, `SELECT `+toolColumns+from+
		` ORDER BY (t.hash <> t.accepted_hash AND t.missing_at IS NULL) DESC, t.name LIMIT $`+
		itoa(len(args)-1)+` OFFSET $`+itoa(len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Tool
	for rows.Next() {
		t, err := scanTool(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, t)
	}
	return out, total, rows.Err()
}

// OfferedTools lists every tool an agent acting for the user sees.
func (s *Service) OfferedTools(ctx context.Context, userID int64) ([]Tool, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+toolColumns+`
		FROM toolrack.tools t JOIN toolrack.connections c ON c.id = t.connection_id
		WHERE `+canUse+` AND `+sqlOffered+`
		ORDER BY c.name, t.name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Tool
	for rows.Next() {
		t, err := scanTool(rows)
		if err != nil {
			return nil, err
		}
		if t.Offered() {
			out = append(out, t)
		}
	}
	return out, rows.Err()
}

// Seen names a tool and the definition its owner was looking at when they
// decided something about it.
type Seen struct {
	ToolID int64
	Hash   string
	// Mode is the mode to set. SetModes reads it; Accept does not.
	Mode string
}

// SetModes sets the mode of several of one connection's tools. A tool whose
// definition is no longer the one its owner was looking at is left as it
// was; stale counts those.
func (s *Service) SetModes(ctx context.Context, userID, connectionID int64, seen []Seen) (changed, stale int, err error) {
	for _, m := range seen {
		if m.Mode != ModeHidden && m.Mode != ModeDirect {
			return 0, 0, UserError("Choose a mode for each tool.")
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, m := range seen {
		var current, mode string
		err := tx.QueryRow(ctx, `SELECT t.hash, t.mode FROM toolrack.tools t
			JOIN toolrack.connections c ON c.id = t.connection_id
			WHERE `+canUse+` AND c.id = $2 AND t.id = $3 FOR UPDATE OF t`, userID, connectionID, m.ToolID).Scan(&current, &mode)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, 0, ErrNotFound
		}
		if err != nil {
			return 0, 0, err
		}
		switch {
		case mode == m.Mode:
		case current != m.Hash:
			stale++
		default:
			// Hiding a tool also settles its definition: a hidden tool takes
			// a new one as it comes.
			if _, err := tx.Exec(ctx, `UPDATE toolrack.tools SET mode = $2,
					accepted_hash = CASE WHEN $2 = 'hidden' THEN hash ELSE accepted_hash END,
					accepted_title = CASE WHEN $2 = 'hidden' THEN title ELSE accepted_title END,
					accepted_description = CASE WHEN $2 = 'hidden' THEN description ELSE accepted_description END,
					accepted_schema = CASE WHEN $2 = 'hidden' THEN input_schema ELSE accepted_schema END
				WHERE id = $1`, m.ToolID, m.Mode); err != nil {
				return 0, 0, err
			}
			changed++
		}
	}
	return changed, stale, tx.Commit(ctx)
}

// errStale is for a decision about a definition that has changed since.
const errStale = UserError("The tool changed again while you were looking. Read it once more.")

// Accept records that a tool's owner has seen its current definition, so it
// is offered again. seen is the hash of the definition they were shown.
func (s *Service) Accept(ctx context.Context, userID, connectionID int64, seen Seen) error {
	tag, err := s.pool.Exec(ctx, `UPDATE toolrack.tools t SET accepted_hash = t.hash, accepted_title = t.title,
			accepted_description = t.description, accepted_schema = t.input_schema
		FROM toolrack.connections c
		WHERE c.id = t.connection_id AND `+canUse+` AND c.id = $2 AND t.id = $3 AND t.hash = $4`,
		userID, connectionID, seen.ToolID, seen.Hash)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		if _, err := s.tool(ctx, userID, connectionID, seen.ToolID); err != nil {
			return err
		}
		return errStale
	}
	return nil
}

func (s *Service) tool(ctx context.Context, userID, connectionID, toolID int64) (Tool, error) {
	return scanTool(s.pool.QueryRow(ctx, `SELECT `+toolColumns+`
		FROM toolrack.tools t JOIN toolrack.connections c ON c.id = t.connection_id
		WHERE `+canUse+` AND c.id = $2 AND t.id = $3`, userID, connectionID, toolID))
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func itoa(n int) string { return strconv.Itoa(n) }
