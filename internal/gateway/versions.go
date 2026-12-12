package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jlrickert/toolrack/internal/shape"
)

// The rule of a custom tool has versions. A person writes a rule in a
// working copy, which is theirs and is kept as they type; submitting it
// makes it the tool's next version in the rack; and the tool is set to
// custom with one of its versions. A call reads the rule on the tool's own
// row, so none of this is on a call's path.

// MaxRuleVersions is how many versions of a rule a tool keeps in a rack.
// The oldest that no call reads is dropped for a new one.
const MaxRuleVersions = 50

// errNoVersion is for a version of a rule that is not there.
const errNoVersion = UserError("That version of the rule is not there. Open the rule again and choose one that is.")

// RuleVersion is one rule a person submitted for a tool in a rack.
type RuleVersion struct {
	// N is its number, counted from 1 for the tool in the rack.
	N    int
	Rule string
	// MadeBy is the username of who submitted it, or empty when that
	// person is gone or it was there before versions were kept.
	MadeBy string
	MadeAt time.Time
	// Live says a call to the tool reads this version now.
	Live bool
}

// RuleView is a tool's rule in a rack as its person works on it.
type RuleView struct {
	// Tool is the tool, with its mode in the rack.
	Tool Tool
	// Versions are the rules submitted for it, newest first.
	Versions []RuleVersion
	// Edit is the reader's working copy, or empty when they have none, and
	// Edited when they last changed it.
	Edit   string
	Edited time.Time
	// Problem says in words why Edit cannot be submitted as it is, or is
	// empty. Unlisted names the arguments Edit reads that the tool does
	// not list.
	Problem  string
	Unlisted []string
}

// RuleCheck is how a rule being written stands.
type RuleCheck struct {
	// Problem says in words why it cannot be submitted as it is, or is
	// empty.
	Problem string
	// Unlisted names the arguments it reads that the tool's own schema
	// does not list. They are a warning: the schema is the server's claim,
	// and a rule on an argument that is never sent is a rule that never
	// lets a call through.
	Unlisted []string
	// Tidy is the rule in the standard layout, or empty when it has a
	// problem or cannot be tidied.
	Tidy string
}

// unlisted returns the arguments a rule reads that a tool's schema does
// not list. A schema that lists none says nothing, and none are returned.
func (s *Service) unlisted(rule string, schema []byte) []string {
	var listed struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(schema, &listed) != nil || len(listed.Properties) == 0 {
		return nil
	}
	var out []string
	for _, name := range s.rules.Reads(rule) {
		if _, ok := listed.Properties[name]; !ok {
			out = append(out, name)
		}
	}
	return out
}

// check says how a rule being written for a tool with that schema stands.
func (s *Service) check(rule string, schema []byte) (RuleCheck, error) {
	problem, err := s.problemOf(rule)
	if err != nil {
		return RuleCheck{}, err
	}
	c := RuleCheck{Problem: problem}
	if problem == "" {
		c.Unlisted = s.unlisted(rule, schema)
		// A rule that cannot be tidied, for a comment in it, is still a rule.
		c.Tidy, _ = s.rules.Tidy(rule)
	}
	return c, nil
}

// TidyRule returns a rule in the standard layout. A rule that cannot be
// tidied comes back as a UserError that says why.
func (s *Service) TidyRule(rule string) (string, error) {
	out, err := s.rules.Tidy(rule)
	var problem shape.Problem
	if errors.As(err, &problem) {
		return "", UserError(problem)
	}
	return out, err
}

// problemOf says in words why a rule cannot be used, or nothing.
func (s *Service) problemOf(rule string) (string, error) {
	err := s.rules.Check(rule)
	var problem shape.Problem
	switch {
	case err == nil:
		return "", nil
	case errors.As(err, &problem):
		return string(problem), nil
	}
	return "", fmt.Errorf("gateway: check a rule: %w", err)
}

// Rule returns the rule of one tool of a connection in a rack of the
// namespace nsID, with its versions and the working copy of userID. rackID
// zero is the default rack.
func (s *Service) Rule(ctx context.Context, nsID, connectionID, rackID, toolID, userID int64) (RuleView, error) {
	t, err := s.oneTool(ctx, selectTools(4)+`WHERE `+canUse+` AND c.id = $2 AND t.id = $3`, nsID, connectionID, toolID, rackID)
	if err != nil {
		return RuleView{}, err
	}
	v := RuleView{Tool: t}
	fail := func(err error) (RuleView, error) {
		return RuleView{}, fmt.Errorf("gateway: read the rule of tool %d: %w", toolID, err)
	}
	// One statement reads the versions and the working copy: the copy is
	// the row numbered zero.
	rows, err := s.pool.Query(ctx, `SELECT v.n, v.rule, COALESCE(u.username, ''), v.made_at, COALESCE(v.n = rt.rule_n, false)
		FROM toolrack.tools t JOIN toolrack.connections c ON c.id = t.connection_id
		JOIN toolrack.rule_versions v ON v.tool_id = t.id AND v.rack_id = `+rackSQL(4)+`
		LEFT JOIN toolrack.rack_tools rt ON rt.rack_id = v.rack_id AND rt.tool_id = v.tool_id
		LEFT JOIN toolrack.users u ON u.id = v.made_by
		WHERE `+canUse+` AND c.id = $2 AND t.id = $3
		UNION ALL
		SELECT 0, e.rule, '', e.updated_at, false
		FROM toolrack.tools t JOIN toolrack.connections c ON c.id = t.connection_id
		JOIN toolrack.rule_edits e ON e.tool_id = t.id AND e.rack_id = `+rackSQL(4)+` AND e.user_id = $5
		WHERE `+canUse+` AND c.id = $2 AND t.id = $3
		ORDER BY 1 DESC`, nsID, connectionID, toolID, rackID, userID)
	if err != nil {
		return fail(err)
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (RuleVersion, error) {
		var r RuleVersion
		err := row.Scan(&r.N, &r.Rule, &r.MadeBy, &r.MadeAt, &r.Live)
		return r, err
	})
	if err != nil {
		return fail(err)
	}
	for _, r := range all {
		if r.N == 0 {
			v.Edit, v.Edited = r.Rule, r.MadeAt
			continue
		}
		v.Versions = append(v.Versions, r)
	}
	if v.Edit != "" {
		c, err := s.check(v.Edit, t.Schema)
		if err != nil {
			return RuleView{}, err
		}
		v.Problem, v.Unlisted = c.Problem, c.Unlisted
	}
	return v, nil
}

// EditRule keeps text as the working copy userID has of a tool's rule in a
// rack, and says in words why it cannot be submitted as it is, or nothing.
// Text that is empty takes the working copy away. Nothing a call reads
// changes.
func (s *Service) EditRule(ctx context.Context, nsID, connectionID, rackID, toolID, userID int64, text string) (RuleCheck, error) {
	text = strings.TrimSpace(text)
	if len([]rune(text)) > MaxRule {
		return RuleCheck{}, UserError(fmt.Sprintf("A rule is at most %d characters.", MaxRule))
	}
	fail := func(err error) (RuleCheck, error) {
		return RuleCheck{}, fmt.Errorf("gateway: keep the rule being written for tool %d: %w", toolID, err)
	}
	if text == "" {
		// Taking away what is not there is done: only a tool that is not
		// theirs is not found.
		tag, err := s.pool.Exec(ctx, `WITH mine AS (SELECT t.id, `+rackSQL(4)+` AS rack_id
				FROM toolrack.tools t JOIN toolrack.connections c ON c.id = t.connection_id
				WHERE `+canUse+` AND c.id = $2 AND t.id = $3),
			gone AS (DELETE FROM toolrack.rule_edits e USING mine WHERE e.tool_id = mine.id AND e.rack_id = mine.rack_id AND e.user_id = $5)
			SELECT 1 FROM mine WHERE rack_id IS NOT NULL`, nsID, connectionID, toolID, rackID, userID)
		if err != nil {
			return fail(err)
		}
		if tag.RowsAffected() == 0 {
			return RuleCheck{}, ErrNotFound
		}
		return RuleCheck{}, nil
	}
	// The tool's schema comes back with the row that was written, to say
	// which arguments the rule reads that the tool does not list.
	var schema []byte
	err := s.pool.QueryRow(ctx, `INSERT INTO toolrack.rule_edits (rack_id, tool_id, user_id, rule, updated_at)
		SELECT mine.rack_id, mine.id, $5, $6, $7 FROM (SELECT t.id, `+rackSQL(4)+` AS rack_id
			FROM toolrack.tools t JOIN toolrack.connections c ON c.id = t.connection_id
			WHERE `+canUse+` AND c.id = $2 AND t.id = $3) mine WHERE mine.rack_id IS NOT NULL
		ON CONFLICT (rack_id, tool_id, user_id) DO UPDATE SET rule = EXCLUDED.rule, updated_at = EXCLUDED.updated_at
		RETURNING (SELECT t.input_schema FROM toolrack.tools t WHERE t.id = $3)`,
		nsID, connectionID, toolID, rackID, userID, text, s.clock.Now()).Scan(&schema)
	if errors.Is(err, pgx.ErrNoRows) {
		return RuleCheck{}, ErrNotFound
	}
	if err != nil {
		return fail(err)
	}
	return s.check(text, schema)
}

// SubmitRule makes text the next version of a tool's rule in a rack and
// takes away the working copy of userID, who submitted it. A rule that
// cannot be used is refused in words and nothing changes. Text that is the
// newest version already is that version. No call reads the version until
// the tool is set to it.
func (s *Service) SubmitRule(ctx context.Context, nsID, connectionID, rackID, toolID, userID int64, text string) (RuleVersion, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return RuleVersion{}, UserError(`Write a rule: an expression that is true when the call may run at once, such as args.environment == "devel".`)
	}
	problem, err := s.problemOf(text)
	if err != nil {
		return RuleVersion{}, err
	}
	if problem != "" {
		return RuleVersion{}, UserError(problem)
	}
	fail := func(err error) (RuleVersion, error) {
		return RuleVersion{}, fmt.Errorf("gateway: submit a rule for tool %d: %w", toolID, err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var rack *int64
	err = tx.QueryRow(ctx, `SELECT `+rackSQL(4)+` FROM toolrack.tools t JOIN toolrack.connections c ON c.id = t.connection_id
		WHERE `+canUse+` AND c.id = $2 AND t.id = $3 FOR UPDATE OF t`, nsID, connectionID, toolID, rackID).Scan(&rack)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && rack == nil) {
		return RuleVersion{}, ErrNotFound
	}
	if err != nil {
		return fail(err)
	}
	now := s.clock.Now()
	n, err := versionOf(ctx, tx, *rack, toolID, userID, text, 0, now)
	if err != nil {
		return fail(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM toolrack.rule_edits WHERE rack_id = $1 AND tool_id = $2 AND user_id = $3`, *rack, toolID, userID); err != nil {
		return fail(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(err)
	}
	return RuleVersion{N: n, Rule: text, MadeAt: now}, nil
}

// versionOf returns the number of the version of a tool's rule in a rack
// that a row is to name: n when it is given, else the newest version when
// it holds rule, else a new one, made by userID. The tool's row is locked
// by the caller, so two requests do not take one number. Making a version
// drops the oldest beyond MaxRuleVersions that no call reads.
func versionOf(ctx context.Context, tx pgx.Tx, rackID, toolID, userID int64, rule string, n int, now time.Time) (int, error) {
	if n > 0 {
		return n, nil
	}
	var newest int
	var held string
	err := tx.QueryRow(ctx, `SELECT n, rule FROM toolrack.rule_versions WHERE rack_id = $1 AND tool_id = $2 ORDER BY n DESC LIMIT 1`, rackID, toolID).Scan(&newest, &held)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	if newest > 0 && held == rule {
		return newest, nil
	}
	var by any
	if userID != 0 {
		by = userID
	}
	// The row is made and the oldest are dropped in one statement.
	_, err = tx.Exec(ctx, `WITH made AS (INSERT INTO toolrack.rule_versions (rack_id, tool_id, n, rule, made_by, made_at) VALUES ($1, $2, $3, $4, $5, $6))
		DELETE FROM toolrack.rule_versions v WHERE v.rack_id = $1 AND v.tool_id = $2 AND v.n <= $3 - $7
			AND NOT EXISTS (SELECT 1 FROM toolrack.rack_tools rt WHERE rt.rack_id = v.rack_id AND rt.tool_id = v.tool_id AND rt.rule_n = v.n)`,
		rackID, toolID, newest+1, rule, by, now, MaxRuleVersions)
	if err != nil {
		return 0, err
	}
	return newest + 1, nil
}
