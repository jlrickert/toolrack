package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	// CLISecretPrefix starts the secret of every CLI sign-in. It differs
	// from TokenPrefix, so a secret says which of the two it is.
	CLISecretPrefix = "trc_"
	// cliPrefixLen is how much of a secret is kept readable.
	cliPrefixLen = len(CLISecretPrefix) + 8
	// cliSessionLifetime is how long a CLI sign-in lasts without being
	// used. Each use extends it, and there is no limit beyond that.
	cliSessionLifetime = 14 * 24 * time.Hour
	// cliSessionTouch is how stale last_used_at may get before a use
	// writes.
	cliSessionTouch = time.Hour
	// maxCLISessionsPerUser bounds how many machines one user is signed in
	// on.
	maxCLISessionsPerUser = 25
	// maxCLISessionName bounds a sign-in's name.
	maxCLISessionName = 100
)

// ErrTooManyCLISessions means the user is signed in on as many machines as
// one person may be.
const ErrTooManyCLISessions = UserError("You are signed in on too many machines. Sign one out first.")

// CLISession is the sign-in `toolrack login` leaves on a machine. It acts as
// its owner under TokenPathPrefix, as an access token does, and it is the
// one credential that may run a relay. Its secret is not kept.
type CLISession struct {
	ID     int64
	UserID int64
	// Name is what the CLI called the machine. It proves nothing.
	Name string
	// Prefix is the secret's first characters.
	Prefix    string
	CreatedAt time.Time
	LastUsed  time.Time
	// ExpiresAt is when it ends if it is not used again.
	ExpiresAt time.Time
}

const cliSessionColumns = `id, user_id, name, prefix, created_at, last_used_at, expires_at`

func scanCLISession(row pgx.Row) (CLISession, error) {
	var c CLISession
	err := row.Scan(&c.ID, &c.UserID, &c.Name, &c.Prefix, &c.CreatedAt, &c.LastUsed, &c.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return CLISession{}, ErrNotFound
	}
	return c, err
}

// openCLISession signs a machine in for a user and returns the secret, which
// is given to the CLI once and cannot be read back.
func (s *Service) openCLISession(ctx context.Context, tx pgx.Tx, userID int64, name string) (string, CLISession, error) {
	name = strings.TrimSpace(name)
	if len(name) > maxCLISessionName {
		name = name[:maxCLISessionName]
	}
	secret, err := newSecret(32)
	if err != nil {
		return "", CLISession{}, err
	}
	plain := CLISecretPrefix + secret
	now := s.clock.Now()
	// Those that ended are in nobody's list; drop them while here.
	if _, err := tx.Exec(ctx, `DELETE FROM toolrack.cli_sessions WHERE expires_at <= $1`, now); err != nil {
		return "", CLISession{}, err
	}
	// The count and the insert are one statement, so the limit holds under
	// concurrent requests.
	c, err := scanCLISession(tx.QueryRow(ctx, `INSERT INTO toolrack.cli_sessions (user_id, name, secret_hash, prefix, created_at, last_used_at, expires_at)
		SELECT $1, $2, $3, $4, $5, $5, $6
		WHERE (SELECT count(*) FROM toolrack.cli_sessions WHERE user_id = $1) < $7
		RETURNING `+cliSessionColumns,
		userID, name, digest(plain), plain[:cliPrefixLen], now, now.Add(cliSessionLifetime), maxCLISessionsPerUser))
	if errors.Is(err, ErrNotFound) {
		return "", CLISession{}, ErrTooManyCLISessions
	}
	if err != nil {
		return "", CLISession{}, err
	}
	s.log.Info("CLI signed in", "user_id", userID, "prefix", c.Prefix)
	return plain, c, nil
}

// CLISessions lists the machines a user is signed in on, the most recently
// used first.
func (s *Service) CLISessions(ctx context.Context, userID int64) ([]CLISession, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+cliSessionColumns+` FROM toolrack.cli_sessions
		WHERE user_id = $1 AND expires_at > $2
		ORDER BY last_used_at DESC, id DESC`, userID, s.clock.Now())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (CLISession, error) { return scanCLISession(row) })
}

// CloseCLISession signs one of a user's machines out. One of another user is
// ErrNotFound, the same as one that does not exist.
func (s *Service) CloseCLISession(ctx context.Context, userID, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM toolrack.cli_sessions WHERE id = $2 AND user_id = $1`, userID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	s.log.Info("CLI signed out", "user_id", userID, "cli_session_id", id)
	return nil
}

// closeCLISessions signs out every machine of user $1.
const closeCLISessions = `DELETE FROM toolrack.cli_sessions WHERE user_id = $1`

// TouchCLISession reports whether a CLI sign-in still works, and counts as a
// use of it. Something that holds a connection open for one, as a relay
// does, asks this from time to time: the answer ends the connection when
// the sign-in is gone, and the asking keeps a sign-in that is in use from
// ending.
func (s *Service) TouchCLISession(ctx context.Context, id int64) (bool, error) {
	now := s.clock.Now()
	var used time.Time
	err := s.pool.QueryRow(ctx, `SELECT c.last_used_at
		FROM toolrack.cli_sessions c JOIN toolrack.users u ON u.id = c.user_id
		WHERE c.id = $1 AND c.expires_at > $2 AND u.disabled_at IS NULL`, id, now).Scan(&used)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("auth: check CLI sign-in %d: %w", id, err)
	}
	s.touchCLISession(ctx, id, used, now)
	return true, nil
}

// touchCLISession records a use at now, when the last recorded one is old
// enough to be worth a write. A write that fails costs nothing but
// freshness.
func (s *Service) touchCLISession(ctx context.Context, id int64, used, now time.Time) bool {
	if now.Sub(used) <= cliSessionTouch {
		return false
	}
	_, _ = s.pool.Exec(ctx, `UPDATE toolrack.cli_sessions SET last_used_at = $2, expires_at = $3 WHERE id = $1`,
		id, now, now.Add(cliSessionLifetime))
	return true
}

// authenticateCLISession returns the sign-in and its owner for a presented
// secret, or ErrInvalidToken.
func (s *Service) authenticateCLISession(ctx context.Context, plain string) (CLISession, User, error) {
	now := s.clock.Now()
	var (
		c CLISession
		u User
	)
	err := s.pool.QueryRow(ctx, `SELECT c.id, c.user_id, c.name, c.prefix, c.created_at, c.last_used_at, c.expires_at,
			u.id, u.username, u.display_name, u.email, u.is_admin, u.oidc_admin,
			u.password_hash IS NOT NULL, u.must_change_password, u.disabled_at, u.created_at
		FROM toolrack.cli_sessions c JOIN toolrack.users u ON u.id = c.user_id
		WHERE c.secret_hash = $1 AND c.expires_at > $2 AND u.disabled_at IS NULL`, digest(plain), now).
		Scan(&c.ID, &c.UserID, &c.Name, &c.Prefix, &c.CreatedAt, &c.LastUsed, &c.ExpiresAt,
			&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.IsAdmin, &u.OIDCAdmin,
			&u.HasPassword, &u.MustChangePassword, &u.DisabledAt, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return CLISession{}, User{}, ErrInvalidToken
	}
	if err != nil {
		return CLISession{}, User{}, err
	}
	if s.touchCLISession(ctx, c.ID, c.LastUsed, now) {
		c.LastUsed, c.ExpiresAt = now, now.Add(cliSessionLifetime)
	}
	return c, u, nil
}
