package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The states of a draft.
const (
	// DraftOpen: an agent may change it, and a person may apply it.
	DraftOpen = "open"
	// DraftApplying: a person applied it, and its steps are running.
	DraftApplying = "applying"
	// DraftApplied: its steps ran, as far as they got.
	DraftApplied = "applied"
	// DraftDiscarded: thrown away, by its agent or by a person.
	DraftDiscarded = "discarded"
)

// The states of a step of a draft.
const (
	// StepPending has not run.
	StepPending = "pending"
	// StepSkipped was left out by the person who applied the draft.
	StepSkipped = "skipped"
	// StepOK ran, and StepToolError ran and its server reported an error.
	StepOK        = "ok"
	StepToolError = "tool_error"
	// StepFailed did not run, or its server could not be reached.
	StepFailed = "failed"
	// StepUnknown was sent and no answer was recorded: it may or may not
	// have run.
	StepUnknown = "unknown"
)

// The limits of a draft. Everything in one is written by an agent.
const (
	// MaxDraftSteps is how many steps one draft holds.
	MaxDraftSteps = 100
	// MaxOpenDrafts is how many open drafts one rack holds.
	MaxOpenDrafts = 50
	// MaxDraftTitle, MaxDraftSummary and MaxDraftNote bound a draft's
	// texts, in characters.
	MaxDraftTitle   = 200
	MaxDraftSummary = 4000
	MaxDraftNote    = 4000
	// MaxDraftsListed is the most drafts one page holds.
	MaxDraftsListed = 100
	// maxStepResult bounds the result kept for one step. A larger one ran
	// and is not kept.
	maxStepResult = 256 << 10
	// draftRetention is how long an applied or discarded draft is kept.
	draftRetention = 30 * 24 * time.Hour
)

// What a draft refuses, in words for whoever asked.
const (
	// ErrDraftClosed means the draft was applied or discarded.
	ErrDraftClosed = UserError("This draft is not open any more, so it cannot be changed or applied.")
	// ErrDraftStale means the draft is not the one that was read.
	ErrDraftStale = UserError("The agent changed this draft after you read it. Read it again before you apply it.")
	// ErrDraftFull means the draft holds MaxDraftSteps steps.
	ErrDraftFull = UserError("A draft holds at most 100 steps.")
	// ErrTooManyDrafts means the rack holds MaxOpenDrafts open drafts.
	ErrTooManyDrafts = UserError("This rack already has 50 open drafts. Discard one, or ask a person to apply or discard some.")
	// ErrNoStep means a draft has no step at the position named.
	ErrNoStep = UserError("The draft has no step at that position.")
	// ErrNothingToApply means no step was chosen to run.
	ErrNothingToApply = UserError("Choose at least one step to apply.")
	// ErrDraftTool means a step names a tool the agent is not offered.
	ErrDraftTool = UserError("There is no such tool in this rack. A step names a tool this rack offers, by the name it is listed under.")
)

// Draft is a list of calls an agent wrote for a person to read and apply.
type Draft struct {
	ID          int64
	NamespaceID int64
	RackID      int64
	// Rack is the name of the rack the draft was written in, whose tools
	// its steps call.
	Rack string
	// Title and Summary are the agent's own words.
	Title, Summary string
	// State is one of the Draft constants.
	State string
	// Version counts the changes its agent made. A person applies the
	// version they read.
	Version int
	// Note is what a person said when they sent the draft back.
	Note string
	// Steps counts its steps.
	Steps int
	// Username is who the agent that made it acts for, and Credential the
	// access token or the machine it used, as for a call.
	Username                   string
	Credential, CredentialKind string
	CreatedAt, UpdatedAt       time.Time
	ClosedAt                   *time.Time
}

// Open reports whether the draft can still be changed and applied.
func (d Draft) Open() bool { return d.State == DraftOpen }

// DraftStep is one call of a draft.
type DraftStep struct {
	ID int64
	// Position is its place in the draft, from 1.
	Position int
	// Connection and Tool are the names the agent gave, and FullName the
	// two as an agent sees them.
	Connection, Tool, FullName string
	// Hash is the definition the tool had when the step was written.
	Hash      string
	Arguments json.RawMessage
	// State is one of the Step constants.
	State string
	// Result is the server's answer, for a step that ran and whose answer
	// was small enough to keep. Detail says, in toolrack's words, why a
	// step did not run or what is not known about it.
	Result json.RawMessage
	Detail string
	RanAt  *time.Time
	// Mode is the tool's mode in the draft's rack now, and Problem says why
	// the step would not run if the draft were applied now, or is empty.
	Mode, Problem string
	// connectionID is the connection the step was written for, or zero
	// when it is gone, and project whether that is a project's.
	connectionID int64
	project      bool
}

const selectDrafts = `SELECT d.id, d.namespace_id, d.rack_id, r.name, d.title, d.summary, d.state, d.version, d.note,
		(SELECT count(*) FROM toolrack.draft_steps s WHERE s.draft_id = d.id),
		COALESCE(u.username, ''), COALESCE(k.name, cs.name, ''),
		CASE WHEN k.id IS NOT NULL THEN 'token' WHEN cs.id IS NOT NULL THEN 'cli' ELSE '' END,
		d.created_at, d.updated_at, d.closed_at
	FROM toolrack.drafts d
	JOIN toolrack.racks r ON r.id = d.rack_id
	LEFT JOIN toolrack.users u ON u.id = d.user_id
	LEFT JOIN toolrack.tokens k ON k.id = d.token_id
	LEFT JOIN toolrack.cli_sessions cs ON cs.id = d.cli_session_id `

func scanDraft(row pgx.CollectableRow) (Draft, error) {
	var d Draft
	err := row.Scan(&d.ID, &d.NamespaceID, &d.RackID, &d.Rack, &d.Title, &d.Summary, &d.State, &d.Version, &d.Note,
		&d.Steps, &d.Username, &d.Credential, &d.CredentialKind, &d.CreatedAt, &d.UpdatedAt, &d.ClosedAt)
	return d, err
}

// rackOf is the id of the rack of the namespace $1 that the parameter n
// names: the rack with that id, or the default rack when it is zero.
func rackOf(n string) string {
	return `(SELECT r.id FROM toolrack.racks r WHERE r.namespace_id = $1
		AND CASE WHEN ` + n + `::bigint = 0 THEN r.name = '` + DefaultRack + `' ELSE r.id = ` + n + `::bigint END)`
}

// DraftFilter narrows and pages a list of drafts.
type DraftFilter struct {
	// State is one of the Draft constants, or empty for all.
	State string
	// Query matches part of a title.
	Query         string
	Limit, Offset int
}

// Drafts lists a namespace's drafts and how many match: those a person can
// still decide about first, then the newest.
func (s *Service) Drafts(ctx context.Context, nsID int64, f DraftFilter) ([]Draft, int, error) {
	return s.drafts(ctx, `d.namespace_id = $1`, []any{nsID}, f)
}

// RackDrafts lists the drafts of one rack, which is what an agent served
// that rack sees. rackID zero is the default rack.
func (s *Service) RackDrafts(ctx context.Context, nsID, rackID int64, f DraftFilter) ([]Draft, int, error) {
	return s.drafts(ctx, `d.namespace_id = $1 AND d.rack_id = `+rackOf("$2"), []any{nsID, rackID}, f)
}

func (s *Service) drafts(ctx context.Context, where string, args []any, f DraftFilter) ([]Draft, int, error) {
	switch f.State {
	case DraftOpen, DraftApplying, DraftApplied, DraftDiscarded:
		args = append(args, f.State)
		where += fmt.Sprintf(` AND d.state = $%d`, len(args))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		args = append(args, "%"+likeEscape(q)+"%")
		where += fmt.Sprintf(` AND d.title ILIKE $%d`, len(args))
	}
	if f.Limit <= 0 || f.Limit > MaxDraftsListed {
		f.Limit = MaxDraftsListed
	}
	fail := func(err error) ([]Draft, int, error) {
		return nil, 0, fmt.Errorf("gateway: list drafts: %w", err)
	}
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM toolrack.drafts d WHERE `+where, args...).Scan(&total); err != nil {
		return fail(err)
	}
	args = append(args, f.Limit, max(f.Offset, 0))
	rows, err := s.pool.Query(ctx, selectDrafts+`WHERE `+where+fmt.Sprintf(`
		ORDER BY d.state NOT IN ('`+DraftOpen+`', '`+DraftApplying+`'), d.id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return fail(err)
	}
	out, err := pgx.CollectRows(rows, scanDraft)
	if err != nil {
		return fail(err)
	}
	return out, total, nil
}

// Draft returns one of a namespace's drafts with its steps.
func (s *Service) Draft(ctx context.Context, nsID, id int64) (Draft, []DraftStep, error) {
	return s.draft(ctx, s.pool, `d.namespace_id = $1 AND d.id = $2`, nsID, id)
}

// RackDraft returns one draft of a rack with its steps. A draft of another
// rack is ErrNotFound: an agent sees the drafts of the rack it is served.
func (s *Service) RackDraft(ctx context.Context, nsID, rackID, id int64) (Draft, []DraftStep, error) {
	return s.draft(ctx, s.pool, `d.namespace_id = $1 AND d.id = $2 AND d.rack_id = `+rackOf("$3"), nsID, id, rackID)
}

// querier is a pool or a transaction.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (s *Service) draft(ctx context.Context, q querier, where string, args ...any) (Draft, []DraftStep, error) {
	fail := func(err error) (Draft, []DraftStep, error) {
		return Draft{}, nil, fmt.Errorf("gateway: read a draft: %w", err)
	}
	rows, err := q.Query(ctx, selectDrafts+`WHERE `+where, args...)
	if err != nil {
		return fail(err)
	}
	d, err := pgx.CollectExactlyOneRow(rows, scanDraft)
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, nil, ErrNotFound
	}
	if err != nil {
		return fail(err)
	}
	// Each step is read with what its tool is now, in the draft's rack.
	rows, err = q.Query(ctx, `SELECT p.id, p.position, p.connection, p.tool, p.tool_hash, p.arguments, p.state, p.result, p.detail, p.ran_at,
			t.id IS NOT NULL, COALESCE(t.hash, ''), COALESCE(t.accepted_hash, ''), COALESCE(t.missing_at IS NOT NULL, false), `+orProject(modeSQL("rt", "rc"))+`,
			COALESCE(p.connection_id, 0), COALESCE(c.project_id IS NOT NULL, false)
		FROM toolrack.draft_steps p
		LEFT JOIN toolrack.connections c ON c.id = p.connection_id
		LEFT JOIN toolrack.tools t ON t.connection_id = c.id AND t.name = p.tool
		LEFT JOIN toolrack.rack_tools rt ON rt.tool_id = t.id AND rt.rack_id = $2
		LEFT JOIN toolrack.rack_connections rc ON rc.connection_id = c.id AND rc.rack_id = $2
		WHERE p.draft_id = $1 ORDER BY p.position`, d.ID, d.RackID)
	if err != nil {
		return fail(err)
	}
	steps, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (DraftStep, error) {
		var p DraftStep
		var found, missing bool
		var hash, accepted string
		err := row.Scan(&p.ID, &p.Position, &p.Connection, &p.Tool, &p.Hash, &p.Arguments, &p.State, &p.Result, &p.Detail, &p.RanAt,
			&found, &hash, &accepted, &missing, &p.Mode, &p.connectionID, &p.project)
		p.FullName = p.Connection + separator + p.Tool
		if p.State == StepPending && d.State == DraftOpen {
			p.Problem = stepProblem(found, missing, hash, accepted, p.Hash, p.Mode)
		}
		return p, err
	})
	if err != nil {
		return fail(err)
	}
	return d, steps, nil
}

// stepProblem says why a step would not run now, or is empty: found and
// missing are whether its tool is there and whether its server still lists
// it, hash and accepted the tool's definition and the one its owner
// accepted, drafted the definition the step was written against, and mode
// the tool's mode in the draft's rack.
func stepProblem(found, missing bool, hash, accepted, drafted, mode string) string {
	switch {
	case !found:
		return "The tool or its connection was removed."
	case missing:
		return "The server no longer offers this tool."
	case hash != accepted:
		return "The tool's definition changed and waits to be accepted."
	case hash != drafted:
		return "The tool's definition is not the one this step was written against. The agent has to write the step again."
	case !shown(mode):
		return "The tool is off in this rack."
	}
	return ""
}

// text returns what an agent or a person wrote as one bounded string: no
// more than limit characters, trimmed, and valid.
func text(s string, limit int, what string) (string, error) {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if utf8.RuneCountInString(s) > limit {
		return "", UserError(fmt.Sprintf("%s is at most %d characters.", what, limit))
	}
	return s, nil
}

// OpenDraft makes an empty draft in a rack for the agent that asked.
// rackID zero is the default rack.
func (s *Service) OpenDraft(ctx context.Context, nsID, rackID int64, by Caller, title, summary string) (Draft, error) {
	title, err := text(title, MaxDraftTitle, "A draft's title")
	if err != nil {
		return Draft{}, err
	}
	if title == "" {
		return Draft{}, UserError("A draft needs a title that says what it is for.")
	}
	if summary, err = text(summary, MaxDraftSummary, "A draft's summary"); err != nil {
		return Draft{}, err
	}
	var id int64
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The rack's row is locked so that two agents cannot both take the
		// last place.
		var rack int64
		err := tx.QueryRow(ctx, `SELECT r.id FROM toolrack.racks r WHERE r.id = `+rackOf("$2")+` FOR UPDATE`, nsID, rackID).Scan(&rack)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var open int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM toolrack.drafts WHERE rack_id = $1 AND state = '`+DraftOpen+`'`, rack).Scan(&open); err != nil {
			return err
		}
		if open >= MaxOpenDrafts {
			return ErrTooManyDrafts
		}
		now := s.clock.Now()
		return tx.QueryRow(ctx, `INSERT INTO toolrack.drafts (namespace_id, rack_id, user_id, token_id, cli_session_id, title, summary, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8) RETURNING id`,
			nsID, rack, by.UserID, nullID(by.TokenID), nullID(by.CLISessionID), title, summary, now).Scan(&id)
	})
	var ue UserError
	if errors.As(err, &ue) {
		return Draft{}, ue
	}
	if err != nil {
		return Draft{}, fmt.Errorf("gateway: open a draft: %w", err)
	}
	d, _, err := s.Draft(ctx, nsID, id)
	return d, err
}

// nullID is an id for a column that holds none as NULL.
// nullText is text for a column that is NULL when there is none.
func nullText(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func nullID(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

// revise changes an open draft of a rack in one transaction, and counts
// the change in the draft's version. do is given the draft's id locked and
// how many steps it has.
func (s *Service) revise(ctx context.Context, nsID, rackID, id int64, do func(tx pgx.Tx, steps int) error) (Draft, []DraftStep, error) {
	var d Draft
	var steps []DraftStep
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var state string
		err := tx.QueryRow(ctx, `SELECT d.state FROM toolrack.drafts d
			WHERE d.namespace_id = $1 AND d.id = $2 AND d.rack_id = `+rackOf("$3")+` FOR UPDATE`, nsID, id, rackID).Scan(&state)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if state != DraftOpen {
			return ErrDraftClosed
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM toolrack.draft_steps WHERE draft_id = $1`, id).Scan(&n); err != nil {
			return err
		}
		if err := do(tx, n); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE toolrack.drafts SET version = version + 1, updated_at = $2 WHERE id = $1`, id, s.clock.Now()); err != nil {
			return err
		}
		d, steps, err = s.draft(ctx, tx, `d.id = $1`, id)
		return err
	})
	var ue UserError
	if errors.As(err, &ue) {
		return Draft{}, nil, ue
	}
	if err != nil {
		return Draft{}, nil, fmt.Errorf("gateway: change draft %d: %w", id, err)
	}
	return d, steps, nil
}

// stepTool finds the tool a step names and cleans its arguments. The tool
// is one the agent is offered in the rack, direct or draft: a step cannot
// reach what a call could not name.
func (s *Service) stepTool(ctx context.Context, nsID, rackID int64, by Caller, fullName string, args json.RawMessage) (Tool, json.RawMessage, error) {
	args, err := cleanArguments(args)
	if err != nil {
		return Tool{}, nil, err
	}
	t, err := s.offeredTool(ctx, nsID, rackID, by, fullName)
	if errors.Is(err, ErrNoSuchTool) {
		return Tool{}, nil, ErrDraftTool
	}
	return t, args, err
}

// AddStep puts a call into a draft at position, counted from 1, moving the
// steps from there on down by one. Position zero is the end.
func (s *Service) AddStep(ctx context.Context, nsID, rackID int64, by Caller, id int64, position int, fullName string, args json.RawMessage) (Draft, []DraftStep, error) {
	t, args, err := s.stepTool(ctx, nsID, rackID, by, fullName, args)
	if err != nil {
		return Draft{}, nil, err
	}
	return s.revise(ctx, nsID, rackID, id, func(tx pgx.Tx, steps int) error {
		if steps >= MaxDraftSteps {
			return ErrDraftFull
		}
		if position == 0 {
			position = steps + 1
		}
		if position < 1 || position > steps+1 {
			return ErrNoStep
		}
		if _, err := tx.Exec(ctx, `UPDATE toolrack.draft_steps SET position = position + 1 WHERE draft_id = $1 AND position >= $2`, id, position); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO toolrack.draft_steps (draft_id, position, connection_id, connection, tool, tool_hash, arguments)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, position, t.ConnectionID, t.Connection, t.Name, t.Hash, args)
		return err
	})
}

// ReplaceStep writes the step at position again: another call in its place.
func (s *Service) ReplaceStep(ctx context.Context, nsID, rackID int64, by Caller, id int64, position int, fullName string, args json.RawMessage) (Draft, []DraftStep, error) {
	t, args, err := s.stepTool(ctx, nsID, rackID, by, fullName, args)
	if err != nil {
		return Draft{}, nil, err
	}
	return s.revise(ctx, nsID, rackID, id, func(tx pgx.Tx, _ int) error {
		tag, err := tx.Exec(ctx, `UPDATE toolrack.draft_steps SET connection_id = $3, connection = $4, tool = $5, tool_hash = $6, arguments = $7
			WHERE draft_id = $1 AND position = $2`, id, position, t.ConnectionID, t.Connection, t.Name, t.Hash, args)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNoStep
		}
		return err
	})
}

// RemoveStep takes the step at position out of a draft, moving the steps
// after it up by one.
func (s *Service) RemoveStep(ctx context.Context, nsID, rackID, id int64, position int) (Draft, []DraftStep, error) {
	return s.revise(ctx, nsID, rackID, id, func(tx pgx.Tx, _ int) error {
		tag, err := tx.Exec(ctx, `DELETE FROM toolrack.draft_steps WHERE draft_id = $1 AND position = $2`, id, position)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNoStep
		}
		_, err = tx.Exec(ctx, `UPDATE toolrack.draft_steps SET position = position - 1 WHERE draft_id = $1 AND position > $2`, id, position)
		return err
	})
}

// MoveStep moves the step at position from to position to.
func (s *Service) MoveStep(ctx context.Context, nsID, rackID, id int64, from, to int) (Draft, []DraftStep, error) {
	return s.revise(ctx, nsID, rackID, id, func(tx pgx.Tx, steps int) error {
		if from < 1 || from > steps || to < 1 || to > steps {
			return ErrNoStep
		}
		// Every step between the two places moves one towards where the
		// step came from. Positions are checked when the transaction ends.
		_, err := tx.Exec(ctx, `UPDATE toolrack.draft_steps SET position = CASE
				WHEN position = $2 THEN $3
				WHEN $2 < $3 THEN position - 1
				ELSE position + 1 END
			WHERE draft_id = $1 AND position BETWEEN LEAST($2::int, $3::int) AND GREATEST($2::int, $3::int)`, id, from, to)
		return err
	})
}

// discard ends an open draft that matches where, for the person userID,
// or for its agent when that is zero.
func (s *Service) discard(ctx context.Context, userID int64, where string, args ...any) error {
	args = append(args, s.clock.Now(), nullID(userID))
	var state string
	err := s.pool.QueryRow(ctx, fmt.Sprintf(`WITH found AS (SELECT d.id, d.state FROM toolrack.drafts d WHERE `+where+` FOR UPDATE),
			closed AS (UPDATE toolrack.drafts d SET state = '`+DraftDiscarded+`', closed_at = $%d, updated_at = $%d, closed_by = $%d
				FROM found WHERE d.id = found.id AND found.state = '`+DraftOpen+`')
		SELECT state FROM found`, len(args)-1, len(args)-1, len(args)), args...).Scan(&state)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return fmt.Errorf("gateway: discard a draft: %w", err)
	case state != DraftOpen:
		return ErrDraftClosed
	}
	return nil
}

// DiscardRackDraft throws away an open draft of a rack, for its agent.
func (s *Service) DiscardRackDraft(ctx context.Context, nsID, rackID, id int64) error {
	return s.discard(ctx, 0, `d.namespace_id = $1 AND d.id = $2 AND d.rack_id = `+rackOf("$3"), nsID, id, rackID)
}

// DiscardDraft throws away an open draft, for the person userID.
func (s *Service) DiscardDraft(ctx context.Context, nsID, id, userID int64) error {
	return s.discard(ctx, userID, `d.namespace_id = $1 AND d.id = $2`, nsID, id)
}

// NoteDraft sends an open draft back to its agent with what a person has to
// say about it. The agent reads the note with the draft. An empty note
// takes the last one away.
func (s *Service) NoteDraft(ctx context.Context, nsID, id int64, note string) error {
	note, err := text(note, MaxDraftNote, "A note")
	if err != nil {
		return err
	}
	var state string
	err = s.pool.QueryRow(ctx, `WITH found AS (SELECT d.id, d.state FROM toolrack.drafts d WHERE d.namespace_id = $1 AND d.id = $2 FOR UPDATE),
			noted AS (UPDATE toolrack.drafts d SET note = $3, updated_at = $4 FROM found WHERE d.id = found.id AND found.state = '`+DraftOpen+`')
		SELECT state FROM found`, nsID, id, note, s.clock.Now()).Scan(&state)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return fmt.Errorf("gateway: note draft %d: %w", id, err)
	case state != DraftOpen:
		return ErrDraftClosed
	}
	return nil
}

// ApplyDraft starts running an open draft's steps for the person who read
// it. version is the version they read: a draft its agent changed since is
// ErrDraftStale, and nothing runs. run names the steps to run, by id; the
// others are skipped.
//
// The steps run in the background, in order, and stop at the first that
// does not succeed. Each is checked again just before it runs. Draft and
// its steps say how far it got.
func (s *Service) ApplyDraft(ctx context.Context, nsID, id int64, by Caller, version int, run []int64) error {
	// No steps named is an empty list, which skips every step, and not no
	// list, which the database would read as "unknown".
	if run == nil {
		run = []int64{}
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var state string
		var current int
		err := tx.QueryRow(ctx, `SELECT d.state, d.version FROM toolrack.drafts d WHERE d.namespace_id = $1 AND d.id = $2 FOR UPDATE`, nsID, id).Scan(&state, &current)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return err
		case state != DraftOpen:
			return ErrDraftClosed
		case current != version:
			return ErrDraftStale
		}
		tag, err := tx.Exec(ctx, `UPDATE toolrack.draft_steps SET state = '`+StepSkipped+`' WHERE draft_id = $1 AND NOT (id = ANY($2))`, id, run)
		if err != nil {
			return err
		}
		var steps int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM toolrack.draft_steps WHERE draft_id = $1`, id).Scan(&steps); err != nil {
			return err
		}
		if int64(steps) == tag.RowsAffected() {
			return ErrNothingToApply
		}
		_, err = tx.Exec(ctx, `UPDATE toolrack.drafts SET state = '`+DraftApplying+`', updated_at = $2, closed_by = $3 WHERE id = $1`, id, s.clock.Now(), by.UserID)
		return err
	})
	var ue UserError
	if errors.As(err, &ue) {
		return ue
	}
	if err != nil {
		return fmt.Errorf("gateway: apply draft %d: %w", id, err)
	}
	// A service that is closing runs nothing more: the draft is finished,
	// with every step not run, the next time one starts.
	s.spawn(func() { s.runDraft(nsID, id, by) })
	return nil
}

// runDraft runs the pending steps of a draft that is being applied, in
// order, until one does not succeed, and then closes the draft.
func (s *Service) runDraft(nsID, id int64, by Caller) {
	ctx := s.ctx
	d, steps, err := s.Draft(ctx, nsID, id)
	if err != nil {
		s.log.Error("gateway: reading a draft to apply failed", "draft", id, "error", err)
		return
	}
	for _, p := range steps {
		if p.State != StepPending {
			continue
		}
		if !s.runStep(ctx, d, p, by) {
			break
		}
	}
	// The draft is closed whatever happened, on time of its own: the
	// service may be closing.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), owedTimeout)
	defer cancel()
	if _, err := s.pool.Exec(ctx, `UPDATE toolrack.drafts SET state = '`+DraftApplied+`', closed_at = $2, updated_at = $2
		WHERE id = $1 AND state = '`+DraftApplying+`'`, id, s.clock.Now()); err != nil {
		s.log.Error("gateway: closing an applied draft failed", "draft", id, "error", err)
	}
}

// runStep runs one step and records how it went. It reports whether the
// step succeeded, which is whether the next one may run.
func (s *Service) runStep(ctx context.Context, d Draft, p DraftStep, by Caller) bool {
	// What is written about a step is owed even when the service closes.
	set := func(state, detail string, result json.RawMessage, ran *time.Time) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), owedTimeout)
		defer cancel()
		if _, err := s.pool.Exec(ctx, `UPDATE toolrack.draft_steps SET state = $2, detail = $3, result = $4, ran_at = COALESCE($5, ran_at) WHERE id = $1`,
			p.ID, state, detail, result, ran); err != nil {
			s.log.Error("gateway: recording a draft's step failed", "draft", d.ID, "step", p.ID, "error", err)
		}
	}

	// The step is checked against what is true now, not when it was
	// written or read: the tool is there, is the definition its owner
	// accepted and the one the step was written against, is not off in the
	// draft's rack, and is the person's to use.
	//
	// A step for a project's tool names the connection it was written for:
	// a project's connection has a name only within its project.
	where, args := canUse+` AND c.name = $2 AND t.name = $3`, []any{d.NamespaceID, p.Connection, p.Tool, d.RackID}
	if p.project {
		where, args = `c.namespace_id = $1 AND c.id = $5 AND c.name = $2 AND t.name = $3`, append(args, p.connectionID)
	}
	t, err := s.oneTool(ctx, selectTools(4)+`WHERE `+where, args...)
	problem := ""
	switch {
	case errors.Is(err, ErrNotFound):
		problem = stepProblem(false, false, "", "", "", "")
	case err != nil:
		s.log.Error("gateway: reading a draft's step's tool failed", "draft", d.ID, "step", p.ID, "error", err)
		set(StepFailed, "toolrack could not run this step. It did not run.", nil, nil)
		return false
	default:
		problem = stepProblem(true, t.Missing(), t.Hash, t.AcceptedHash, p.Hash, t.Mode)
		if problem == "" {
			problem = t.Unusable()
		}
	}
	if problem == "" {
		allowed, err := s.permitted(ctx, by.UserID, []Tool{t})
		if err != nil {
			s.log.Error("gateway: asking whether a draft's step is allowed failed", "draft", d.ID, "step", p.ID, "error", err)
			set(StepFailed, "toolrack could not run this step. It did not run.", nil, nil)
			return false
		}
		if len(allowed) == 0 {
			problem = "This tool's connector is not turned on for you."
		}
	}
	if problem != "" {
		set(StepFailed, problem+" The step did not run.", nil, nil)
		return false
	}

	// Before the call is sent the step is marked as one whose answer is not
	// known, so that a step cut short reads as what it is.
	start := s.clock.Now()
	set(StepUnknown, "This step was sent to its server and no answer was recorded. It may or may not have run.", nil, &start)
	result, outcome, err := s.run(ctx, t, p.Arguments)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("gateway: running a draft's step failed", "draft", d.ID, "step", p.ID, "error", err)
		}
		// Only a failure from before the call was sent says it did not
		// run. Any other leaves the step as it was marked: not known.
		var before unsent
		if errors.As(err, &before) {
			set(StepFailed, "toolrack could not run this step. It did not run.", nil, nil)
		}
		return false
	}
	s.record(ctx, d.NamespaceID, d.RackID, by, t, p.Arguments, outcome, s.clock.Now().Sub(start), start, d.ID, false)

	kept, detail := json.RawMessage(nil), ""
	if raw, err := json.Marshal(result); err == nil && len(raw) <= maxStepResult {
		kept = raw
	} else {
		detail = "The result was too large to keep."
	}
	switch outcome {
	case outcomeOK:
		set(StepOK, detail, kept, nil)
		return true
	case outcomeToolError:
		set(StepToolError, detail, kept, nil)
	default:
		// The words are toolrack's own, about a server that did not answer.
		state := StepFailed
		if len(result.Content) > 0 {
			if said, ok := result.Content[0].(*mcp.TextContent); ok {
				detail = said.Text
			}
		}
		if detail == timedOutText || detail == lostText {
			state = StepUnknown
		}
		set(state, detail, nil, nil)
	}
	return false
}

// finishDrafts closes, once at start, every draft that was being applied
// when toolrackd last stopped. A step that had been sent keeps saying that
// it may or may not have run, and the steps after it did not run.
//
// One toolrackd applies drafts: a second one started beside it would close
// what the first is running.
func (s *Service) finishDrafts() {
	ctx, cancel := context.WithTimeout(s.ctx, owedTimeout)
	defer cancel()
	tag, err := s.pool.Exec(ctx, `UPDATE toolrack.drafts SET state = '`+DraftApplied+`', closed_at = $1, updated_at = $1
		WHERE state = '`+DraftApplying+`'`, s.clock.Now())
	switch {
	case err != nil && s.ctx.Err() == nil:
		s.log.Warn("gateway: closing the drafts that were being applied failed", "error", err)
	case err == nil && tag.RowsAffected() > 0:
		s.log.Warn("gateway: drafts were being applied when the server stopped, and were closed as they stood", "drafts", tag.RowsAffected())
	}
}

// pruneDrafts removes the drafts that were applied or discarded longer ago
// than draftRetention, with their steps, and returns how many it removed.
func (s *Service) pruneDrafts(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, pruneTimeout)
	defer cancel()
	tag, err := s.pool.Exec(ctx, `DELETE FROM toolrack.drafts WHERE closed_at < $1`, s.clock.Now().Add(-draftRetention))
	if err != nil {
		return 0, fmt.Errorf("gateway: remove old drafts: %w", err)
	}
	return tag.RowsAffected(), nil
}
