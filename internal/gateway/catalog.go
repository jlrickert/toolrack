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
	ID int64
	// ConnectionID is the connection the tool was read through: one of the
	// namespace's own. For a connection that was added from a published
	// one it is not where the tool's server is: source is.
	ConnectionID int64
	// source is the connection whose server offers the tool, which a call
	// goes through.
	source int64
	// Paused says the tool was read through an added connection while
	// publishing is turned off on the server, so nobody is served it.
	Paused      bool
	Name        string
	Title       string
	Description string
	// Schema is the JSON schema of the tool's arguments.
	Schema json.RawMessage
	// ReadOnly is the server's claim that the tool changes nothing.
	ReadOnly bool
	// Destructive, Idempotent and OpenWorld are the server's other claims
	// about the tool: that it may delete or overwrite, that repeating a
	// call changes nothing more, and that it reaches outside its own
	// system. Destructive and OpenWorld are nil when the server did not
	// say. OutputSchema is the JSON schema of what the tool returns, or
	// nil when the server sent none. They are shown to the tool's owner
	// and are no part of its definition.
	Destructive, OpenWorld *bool
	Idempotent             bool
	OutputSchema           json.RawMessage
	// Hash identifies the definition. While it differs from AcceptedHash the
	// tool is held back, and the Accepted fields are what its owner last saw.
	Hash, AcceptedHash                 string
	AcceptedTitle, AcceptedDescription string
	AcceptedSchema                     json.RawMessage
	// Mode is the mode a call to the tool meets in the rack it was read
	// for. Own is the tool's own setting there, or ModeInherit when it has
	// none and follows its connection's starting mode. Late says the
	// server added the tool after that starting mode was set, so it is off
	// until a person looks.
	Mode, Own string
	Late      bool
	// Rule is the rule of a tool whose mode is ModeCustom: when it is true
	// of a call's arguments the call runs at once. It is the tool's
	// owner's to read, and never an agent's.
	Rule string
	// RuleN is the number of the version Rule is, of those submitted for
	// the tool in the rack, or zero. Versioned says a rule was submitted
	// for it there, whatever its mode is now.
	RuleN     int
	Versioned bool
	// RaisedUntil is when the tool's raise in that rack ends, or nil when
	// it has none. A raise that has ended may still be read; Raised says
	// whether one counts.
	RaisedUntil *time.Time
	// MissingAt is when the server stopped offering the tool, or nil.
	MissingAt *time.Time
	// Connection is the name of the tool's connection, and FullName the
	// name an agent sees: the two joined.
	Connection, FullName string
	// Connector is the connector of a hosted connection's tool, and
	// Feature the part of it the tool was listed under, or empty.
	Connector, Feature string
}

// Changed reports whether the definition differs from the one accepted.
func (t Tool) Changed() bool { return t.Hash != t.AcceptedHash }

// Missing reports whether the server no longer offers the tool.
func (t Tool) Missing() bool { return t.MissingAt != nil }

// agentName is what MCP allows in the name an agent is given.
const agentName = `^[A-Za-z0-9_.-]+$`

var agentNameRE = regexp.MustCompile(agentName)

// Unusable says why the tool cannot be offered to an agent whatever its
// mode, or is empty when it can.
func (t Tool) Unusable() string {
	switch {
	case t.Paused:
		return "Publishing is turned off on this server, so nobody is served the tools of a published connection."
	case !agentNameRE.MatchString(t.FullName) || len(t.FullName) > maxToolName:
		return "Its name has characters an agent cannot use, or is too long."
	case !objectSchema(t.Schema):
		return "It does not describe its arguments as an object."
	}
	return ""
}

// Offered reports whether an agent served the rack the tool was read for
// sees it: the tool is not off there, and is the definition its owner
// accepted.
func (t Tool) Offered() bool {
	return shown(t.Mode) && !t.Changed() && !t.Missing() && t.Unusable() == ""
}

// shown reports whether mode is one in which agents see a tool.
func shown(mode string) bool {
	return mode == ModeDirect || mode == ModeDraft || mode == ModeCustom
}

// A connection that was added from a published one has no tools of its
// own: it names its source, and the tools are the source's. These are the
// only words that follow one to the other.
//
// toolsOf joins a tool, aliased t, to the connections, aliased c, it is
// read through: its own, and every one added from it. sourceOf is the
// connection whose server offers the tools of the connection aliased
// alias, and sourceID the same for a connection given by its id.
const toolsOf = `t.connection_id = COALESCE(c.source_id, c.id)`

func sourceOf(alias string) string { return `COALESCE(` + alias + `.source_id, ` + alias + `.id)` }

func sourceID(id string) string {
	return `(SELECT COALESCE(x.source_id, x.id) FROM toolrack.connections x WHERE x.id = ` + id + `)`
}

// sqlPaused holds for a connection, aliased c, that was added from a
// published one while publishing is turned off on the server.
const sqlPaused = `(c.source_id IS NOT NULL AND NOT (SELECT p.people_may_publish FROM toolrack.publishing p))`

// The rules above as conditions on toolrack.tools aliased t, joined to
// toolrack.connections aliased c, to the tool's own row in one rack,
// aliased rt, and to the row that includes its connection in that rack,
// aliased rc (inRack). They are written once, here; a test holds sqlOffered
// and Offered to each other. The 128 in it is maxToolName.
var (
	sqlPresent = `t.missing_at IS NULL`
	sqlChanged = `t.hash <> t.accepted_hash AND ` + sqlPresent
	// sqlMode is the mode a call to a tool meets in the rack.
	sqlMode = orProject(modeSQL("rt", "rc"))
	// sqlLate holds for a tool its server added after its connection's
	// starting mode was set, and that has no setting of its own.
	sqlLate = `(rc.rack_id IS NOT NULL AND rt.mode IS NULL AND t.first_seen_at > rc.set_at)`
	// sqlUsable holds for a tool an agent can be given, whatever its mode.
	sqlUsable = `t.hash = t.accepted_hash AND ` + sqlPresent + `
		AND (c.name || '` + separator + `' || t.name) ~ '` + agentName + `'
		AND length(c.name || '` + separator + `' || t.name) <= 128
		AND jsonb_typeof(t.input_schema) = 'object' AND t.input_schema->>'type' = 'object'
		AND NOT ` + sqlPaused
	sqlOffered = sqlMode + ` IN ('` + ModeDirect + `', '` + ModeDraft + `', '` + ModeCustom + `') AND ` + sqlUsable
)

// modeSQL is the mode a call to a tool, aliased t, meets in a rack, given
// the tool's own row there aliased rt and the row that includes its
// connection aliased rc, either of which may be absent. In order: nothing
// when the connection is not in the rack; the tool's own setting; the
// connection's starting mode, for a tool that was there when it was set;
// and off for a tool the server added later, which nobody has looked at.
func modeSQL(rt, rc string) string {
	return `(CASE WHEN ` + rc + `.rack_id IS NULL THEN '` + ModeOff + `'
		WHEN ` + rt + `.mode IS NOT NULL THEN ` + rt + `.mode
		WHEN t.first_seen_at <= ` + rc + `.set_at THEN ` + rc + `.mode
		ELSE '` + ModeOff + `' END)`
}

// orProject is the mode of a tool, aliased t, of a connection aliased c:
// the mode its project's file gave it when the connection is a project's,
// and mode, the SQL for the mode it has in a rack, when it is not. A
// project's tool is in no rack, and no rack's row changes it.
func orProject(mode string) string {
	return `(CASE WHEN c.directory THEN COALESCE(t.declared_mode, '` + ModeOff + `') ELSE ` + mode + ` END)`
}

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

// definitionColumns pairs each column of a tool's definition with the
// column that keeps the accepted one.
var definitionColumns = [][2]string{
	{"hash", "accepted_hash"}, {"title", "accepted_title"},
	{"description", "accepted_description"}, {"input_schema", "accepted_schema"},
}

// acceptSQL is the SET clauses that make a tool's accepted definition the
// one in source: "t." for the tool's own row, "EXCLUDED." for the row an
// upsert is writing. With when, a condition, the definition is accepted
// only where it holds. All three arguments are constants of this package.
func acceptSQL(source, when string) string {
	var set []string
	for _, c := range definitionColumns {
		value := source + c[0]
		if when != "" {
			value = `CASE WHEN ` + when + ` THEN ` + value + ` ELSE t.` + c[1] + ` END`
		}
		set = append(set, c[1]+` = `+value)
	}
	return strings.Join(set, ", ")
}

// listed is one tool from a listing, checked and ready to store.
type listed struct {
	definition
	readOnly bool
	// destructive, idempotent, openWorld and output are the rest of what
	// the server says about the tool. An agent is shown none of them, so
	// the hash covers none.
	destructive, openWorld *bool
	idempotent             bool
	output                 json.RawMessage
	// feature is the part of a connector the tool belongs to, or empty.
	feature string
}

// readListing turns what a server sent into entries to store. A tool whose
// name or size is out of bounds is left out, and counted.
func readListing(tools []*mcp.Tool) (out []listed, skipped int) {
	seen := map[string]bool{}
	for _, t := range tools {
		if t == nil || !storableName(t.Name) || seen[t.Name] ||
			len(t.Description) > maxDescription || len(t.Title) > maxTitle ||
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
		if a := t.Annotations; a != nil {
			l.readOnly, l.idempotent = a.ReadOnlyHint, a.IdempotentHint
			l.destructive, l.openWorld = a.DestructiveHint, a.OpenWorldHint
		}
		l.output = outputSchema(t.OutputSchema)
		out = append(out, l)
	}
	return out, skipped
}

// outputSchema is the schema of what a tool returns as it is stored, or nil
// when the server sent none or sent one that cannot be kept. It is only
// shown, so a tool is not left out for it.
func outputSchema(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	// The database stores no NUL, however it is written.
	if err != nil || len(b) > maxSchema || bytes.Contains(b, []byte(`\u0000`)) || bytes.Equal(b, []byte("null")) {
		return nil
	}
	return b
}

// storableName reports whether a tool's name can be kept: printable text of
// a sane length. Whether an agent can use it is a separate question.
func storableName(name string) bool {
	if name == "" || len(name) > maxStoredName || !utf8.ValidString(name) {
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
//
// When the server or the stored credential is what failed, the connection
// is marked and the error is in words for its owner. Any other failure is
// toolrackd's own and is returned as it is.
func (s *Service) Refresh(ctx context.Context, nsID, connectionID int64) (Refreshed, error) {
	c, err := s.Connection(ctx, nsID, connectionID)
	if err != nil {
		return Refreshed{}, err
	}
	if c.Shared() {
		return Refreshed{}, errPublishers
	}
	r, err := s.list(ctx, connectionID, true)
	if err == nil {
		return r, nil
	}
	if !unusable(err) {
		return Refreshed{}, fmt.Errorf("gateway: list the tools of connection %d: %w", connectionID, err)
	}
	if offline(err) {
		// Nothing is wrong with the connection: its owner's machine is off,
		// or the relay there is not running. It is not marked as failed.
		return Refreshed{}, errRelayOffline
	}
	s.log.Warn("gateway: listing tools failed", "connection", connectionID, "error", err)
	if dbErr := s.markFailed(ctx, connectionID); dbErr != nil {
		return Refreshed{}, dbErr
	}
	switch {
	case errors.Is(err, errCredential):
		return Refreshed{}, errUnreadableCredential
	case errors.Is(err, netguard.ErrRefused):
		return Refreshed{}, errRefusedAddress
	}
	return Refreshed{}, errUnreachable
}

// markFailed records that listing a connection's tools did not work, which
// is what its owner is shown until a listing does.
func (s *Service) markFailed(ctx context.Context, connectionID int64) error {
	// The caller's context may be what ran out; the mark is still owed.
	owed, cancel := context.WithTimeout(context.WithoutCancel(ctx), owedTimeout)
	defer cancel()
	if _, err := s.pool.Exec(owed, `UPDATE toolrack.connections SET listed_at = $2, list_failed = true WHERE id = $1`,
		connectionID, s.clock.Now()); err != nil {
		return fmt.Errorf("gateway: mark connection %d as failed: %w", connectionID, err)
	}
	return nil
}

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

	if !s.spawn(func() { s.relist(connectionID) }) {
		s.mu.Lock()
		delete(s.relisting, connectionID)
		s.mu.Unlock()
	}
}

// relist lists a connection's tools for as long as its server keeps saying
// they changed, one listing at a time and noticeGap apart.
func (s *Service) relist(connectionID int64) {
	for {
		ctx, cancel := context.WithTimeout(s.ctx, 2*s.listTimeout)
		// The session that carried the notice stays open.
		_, err := s.list(ctx, connectionID, false)
		cancel()
		// No row means the connection was removed meanwhile.
		if err != nil && !errors.Is(err, pgx.ErrNoRows) && !offline(err) && s.ctx.Err() == nil {
			s.log.Warn("gateway: listing tools after a change notice failed", "connection", connectionID, "error", err)
			if unusable(err) {
				// Nobody asked for this listing, so nobody is told it
				// failed: the mark is how the connection's owner learns.
				if err := s.markFailed(s.ctx, connectionID); err != nil {
					s.log.Error("gateway: marking a connection failed", "connection", connectionID, "error", err)
				}
			}
		}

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
		case <-time.After(s.noticeGap):
		}
	}
}

// list asks the server for its tools and stores them. With fresh, it opens
// a new session first.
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
		s.dropFailed(connectionID, conn)
		return Refreshed{}, fromUpstream(err)
	}
	entries, skipped := readListing(tools)
	if f, ok := conn.(featured); ok {
		// Which feature a tool belongs to is asked with the listing, so a
		// tool is never stored without the switch it is behind.
		features, err := f.features(ctx)
		if err != nil {
			s.dropFailed(connectionID, conn)
			return Refreshed{}, fromUpstream(err)
		}
		for i := range entries {
			entries[i].feature = features[entries[i].Name]
		}
	}
	r, err := s.store(ctx, connectionID, entries)
	r.Skipped = skipped
	return r, err
}

// sqlInNoRack holds for a tool, aliased t, that is off in every rack.
// Nobody is shown such a tool, so it takes a new definition as it comes.
//
// The racks are those of the tool's own namespace and of every namespace
// that added its connection once it was published: a tool somebody else
// is shown waits for its owner like any other.
var sqlInNoRack = `NOT EXISTS (SELECT 1 FROM toolrack.rack_connections xc
		JOIN toolrack.connections xn ON xn.id = xc.connection_id
		LEFT JOIN toolrack.rack_tools xt ON xt.rack_id = xc.rack_id AND xt.tool_id = t.id
		WHERE ` + sourceOf("xn") + ` = t.connection_id AND ` + modeSQL("xt", "xc") + ` <> '` + ModeOff + `')`

// settleTools accepts the definition of every tool of the connection $1
// that changed and is now off in every rack. It runs after anything that
// can turn a tool off.
var settleTools = `UPDATE toolrack.tools t SET ` + acceptSQL("t.", "") + `
	WHERE t.connection_id = ` + sourceID("$1") + ` AND t.hash <> t.accepted_hash AND ` + sqlInNoRack

// upsertTool writes one listed tool. A tool not seen before is added with
// its definition accepted; one already there takes the new definition, and
// accepts it only while it is off in every rack.
var upsertTool = `INSERT INTO toolrack.tools AS t (connection_id, name, title, description, input_schema, read_only,
		hash, accepted_hash, accepted_title, accepted_description, accepted_schema, first_seen_at, feature,
		destructive, idempotent, open_world, output_schema)
	VALUES ($1, $2, $3, $4, $5, $6, $7, $7, $3, $4, $5, $8, $9, $10, $11, $12, $13)
	ON CONFLICT (connection_id, name) DO UPDATE SET
		title = EXCLUDED.title, description = EXCLUDED.description,
		input_schema = EXCLUDED.input_schema, read_only = EXCLUDED.read_only, feature = EXCLUDED.feature,
		destructive = EXCLUDED.destructive, idempotent = EXCLUDED.idempotent,
		open_world = EXCLUDED.open_world, output_schema = EXCLUDED.output_schema,
		hash = EXCLUDED.hash, missing_at = NULL,
		` + acceptSQL("EXCLUDED.", sqlInNoRack) + `
	RETURNING (xmax = 0), hash <> accepted_hash`

// store writes a listing into the catalog. It trusts connectionID: callers
// have checked the namespace.
//
//   - A tool not seen before is added with its definition accepted as it
//     is: its owner reads it when they turn it on.
//   - A tool that is off in every rack takes a new definition the same way.
//   - A tool some rack offers keeps its accepted definition when the server
//     changes it, and so is held back in every rack until its owner accepts
//     the new one.
//   - A tool the server no longer lists is kept and marked missing.
func (s *Service) store(ctx context.Context, connectionID int64, entries []listed) (Refreshed, error) {
	r := Refreshed{Tools: len(entries)}
	fail := func(err error) (Refreshed, error) {
		return Refreshed{}, fmt.Errorf("gateway: store the tools of connection %d: %w", connectionID, err)
	}
	now := s.clock.Now()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// One listing at a time for a connection. No row means it was removed.
	var project bool
	if err := tx.QueryRow(ctx, `SELECT directory FROM toolrack.connections WHERE id = $1 FOR UPDATE`, connectionID).Scan(&project); err != nil {
		return fail(err)
	}
	// Every tool goes in one trip to the database, however many a server
	// lists.
	names := make([]string, 0, len(entries))
	batch := &pgx.Batch{}
	for _, e := range entries {
		names = append(names, e.Name)
		batch.Queue(upsertTool, connectionID, e.Name, e.Title, e.Description, []byte(e.Schema), e.readOnly, e.hash(), now, e.feature,
			e.destructive, e.idempotent, e.openWorld, e.output)
	}
	if len(entries) > 0 {
		results := tx.SendBatch(ctx, batch)
		for range entries {
			var isNew, changed bool
			if err := results.QueryRow().Scan(&isNew, &changed); err != nil {
				_ = results.Close()
				return fail(err)
			}
			if isNew {
				r.New++
			}
			if changed {
				r.Changed++
			}
		}
		if err := results.Close(); err != nil {
			return fail(err)
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE toolrack.tools SET missing_at = $2
		WHERE connection_id = $1 AND missing_at IS NULL AND NOT (name = ANY($3))`, connectionID, now, names)
	if err != nil {
		return fail(err)
	}
	r.Missing = int(tag.RowsAffected())
	// A project's tools take the modes its file gives, with the listing
	// they came in.
	if project {
		if err := s.applyDeclared(ctx, tx, connectionID); err != nil {
			return fail(err)
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE toolrack.connections SET listed_at = $2, list_failed = false WHERE id = $1`, connectionID, now); err != nil {
		return fail(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(err)
	}
	return r, nil
}

// rackSQL is the rack a statement is about, as the SQL for its id: the
// rack whose id is parameter n, or the default rack when that is zero. It
// is always a rack of the namespace of the connection aliased c, so an id
// from anywhere else names nothing and every tool reads as off.
func rackSQL(n int) string {
	p := "$" + strconv.Itoa(n) + "::bigint"
	return `(SELECT r.id FROM toolrack.racks r WHERE r.namespace_id = c.namespace_id
		AND CASE WHEN ` + p + ` = 0 THEN r.name = '` + DefaultRack + `' ELSE r.id = ` + p + ` END)`
}

// selectTools reads tools, aliased t, with the connection each belongs to,
// aliased c, and each tool's mode in the rack whose id is parameter rack.
func selectTools(rack int) string {
	return `SELECT t.id, c.id, t.connection_id, ` + sqlPaused + `, t.name, t.title, t.description, t.input_schema, t.read_only,
		t.hash, t.accepted_hash, t.accepted_title, t.accepted_description, t.accepted_schema,
		` + sqlMode + `, COALESCE(rt.mode, '` + ModeInherit + `'), ` + sqlLate + `, COALESCE(rt.rule, t.declared_rule, ''),
		t.missing_at, c.name, c.connector, t.feature, ra.until, COALESCE(rt.rule_n, 0),
		EXISTS (SELECT 1 FROM toolrack.rule_versions rv WHERE rv.tool_id = t.id AND rv.rack_id = ` + rackSQL(rack) + `),
		t.destructive, t.idempotent, t.open_world, t.output_schema` + fromTools(rack) + raiseIn(rackSQL(rack))
}

// raiseIn joins a tool, aliased t, to its raise in a rack, aliased ra. Only
// selectTools reads it: a raise changes what a call does and nothing else.
func raiseIn(rack string) string {
	return ` LEFT JOIN toolrack.raises ra ON ra.tool_id = t.id AND ra.rack_id = ` + rack + ` `
}

// fromTools is the tables selectTools reads from, but for a tool's raise.
func fromTools(rack int) string {
	return ` FROM toolrack.tools t JOIN toolrack.connections c ON ` + toolsOf + inRack(rackSQL(rack))
}

// inRack joins a tool, aliased t, of a connection aliased c to its own row
// in a rack, aliased rt, and to the row that includes its connection
// there, aliased rc. rack is the SQL for the rack's id.
func inRack(rack string) string {
	return ownRow(rack) + ` LEFT JOIN toolrack.rack_connections rc ON rc.connection_id = c.id AND rc.rack_id = ` + rack + ` `
}

// ownRow joins a tool, aliased t, to its own row in a rack, aliased rt.
func ownRow(rack string) string {
	return ` LEFT JOIN toolrack.rack_tools rt ON rt.tool_id = t.id AND rt.rack_id = ` + rack + ` `
}

func scanTool(row pgx.CollectableRow) (Tool, error) {
	var t Tool
	var schema, accepted, output []byte
	err := row.Scan(&t.ID, &t.ConnectionID, &t.source, &t.Paused, &t.Name, &t.Title, &t.Description, &schema, &t.ReadOnly,
		&t.Hash, &t.AcceptedHash, &t.AcceptedTitle, &t.AcceptedDescription, &accepted,
		&t.Mode, &t.Own, &t.Late, &t.Rule, &t.MissingAt, &t.Connection, &t.Connector, &t.Feature, &t.RaisedUntil, &t.RuleN, &t.Versioned,
		&t.Destructive, &t.Idempotent, &t.OpenWorld, &output)
	t.Schema, t.AcceptedSchema, t.OutputSchema = schema, accepted, output
	t.FullName = t.Connection + separator + t.Name
	return t, err
}

// oneTool returns the tool a query selects, or ErrNotFound.
func (s *Service) oneTool(ctx context.Context, sql string, args ...any) (Tool, error) {
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return Tool{}, fmt.Errorf("gateway: read a tool: %w", err)
	}
	t, err := pgx.CollectExactlyOneRow(rows, scanTool)
	if errors.Is(err, pgx.ErrNoRows) {
		return Tool{}, ErrNotFound
	}
	if err != nil {
		return Tool{}, fmt.Errorf("gateway: read a tool: %w", err)
	}
	return t, nil
}

// Tool returns one tool of a connection of the namespace nsID, with its
// mode in a rack. rackID zero is the default rack.
func (s *Service) Tool(ctx context.Context, nsID, connectionID, rackID, toolID int64) (Tool, error) {
	t, err := s.oneTool(ctx, selectTools(4)+`WHERE `+canUse+` AND c.id = $2 AND t.id = $3`, nsID, connectionID, toolID, rackID)
	if err != nil {
		return Tool{}, err
	}
	// A person is shown a raise only while it counts.
	if !t.Raised(s.clock.Now()) {
		t.RaisedUntil = nil
	}
	return t, nil
}

// The states a list of tools can be narrowed to.
const (
	StateDirect  = "direct"
	StateDraft   = "draft"
	StateCustom  = "custom"
	StateOff     = "off"
	StateLate    = "late"
	StateChanged = "changed"
	StateMissing = "missing"
)

// stateSQL is each state as a condition on a tool.
var stateSQL = map[string]string{
	StateDirect:  sqlMode + ` = '` + ModeDirect + `' AND ` + sqlPresent,
	StateDraft:   sqlMode + ` = '` + ModeDraft + `' AND ` + sqlPresent,
	StateCustom:  sqlMode + ` = '` + ModeCustom + `' AND ` + sqlPresent,
	StateOff:     sqlMode + ` = '` + ModeOff + `' AND ` + sqlPresent,
	StateLate:    sqlLate + ` AND ` + sqlPresent,
	StateChanged: sqlChanged,
	StateMissing: `t.missing_at IS NOT NULL`,
}

// ToolFilter narrows and pages a connection's tools.
type ToolFilter struct {
	// Query matches part of a name, title, or description.
	Query string
	// State is one of the State constants, or empty for every tool.
	State         string
	Limit, Offset int
}

// Tools lists one connection's tools by name, each with its mode in a
// rack, and how many match in all. rackID zero is the default rack.
func (s *Service) Tools(ctx context.Context, nsID, connectionID, rackID int64, f ToolFilter) ([]Tool, int, error) {
	// $3 is the pattern to match, or empty for none, and $4 the rack.
	where := `WHERE ` + canUse + ` AND c.id = $2
		AND ($3 = '' OR t.name ILIKE $3 OR t.title ILIKE $3 OR t.description ILIKE $3)`
	if state, ok := stateSQL[f.State]; ok {
		where += ` AND ` + state
	}
	pattern := ""
	if q := strings.TrimSpace(f.Query); q != "" {
		pattern = "%" + likeEscape(q) + "%"
	}
	fail := func(err error) ([]Tool, int, error) {
		return nil, 0, fmt.Errorf("gateway: list the tools of connection %d: %w", connectionID, err)
	}

	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*)`+fromTools(4)+where, nsID, connectionID, pattern, rackID).Scan(&total); err != nil {
		return fail(err)
	}
	limit := f.Limit
	if limit <= 0 || limit > maxToolsListed {
		limit = maxToolsListed
	}
	// Tools waiting to be accepted come first: they need their owner.
	rows, err := s.pool.Query(ctx, selectTools(4)+where+` ORDER BY (`+sqlChanged+`) DESC, t.name LIMIT $5 OFFSET $6`,
		nsID, connectionID, pattern, rackID, limit, max(f.Offset, 0))
	if err != nil {
		return fail(err)
	}
	out, err := pgx.CollectRows(rows, scanTool)
	if err != nil {
		return fail(err)
	}
	// A person is shown a raise only while it counts.
	now := s.clock.Now()
	for i := range out {
		if !out[i].Raised(now) {
			out[i].RaisedUntil = nil
		}
	}
	return out, total, nil
}

// OfferedTools lists every tool an agent served a rack sees, when it acts
// for the person userID. rackID zero is the namespace's default rack. A
// connector's tool is among them only while that person is allowed it.
func (s *Service) OfferedTools(ctx context.Context, nsID, rackID, userID int64) ([]Tool, error) {
	return s.OfferedIn(ctx, nsID, rackID, 0, userID)
}

// OfferedIn is OfferedTools for an agent that works in the project
// projectID: the tools of that project's servers are among them too, with
// the modes its file gives. Zero is no project.
func (s *Service) OfferedIn(ctx context.Context, nsID, rackID, projectID, userID int64) ([]Tool, error) {
	rows, err := s.pool.Query(ctx, selectTools(2)+`WHERE `+canServe(3)+` AND `+sqlOffered+` ORDER BY c.name, t.name`, nsID, rackID, projectID)
	if err != nil {
		return nil, fmt.Errorf("gateway: list offered tools: %w", err)
	}
	out, err := pgx.CollectRows(rows, scanTool)
	if err != nil {
		return nil, fmt.Errorf("gateway: list offered tools: %w", err)
	}
	return s.permitted(ctx, userID, out)
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
