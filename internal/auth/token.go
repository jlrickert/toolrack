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
	// TokenPrefix starts every access token, so one is recognizable in a
	// file or a log and secret scanners can find it.
	TokenPrefix = "trk_"
	// tokenPrefixLen is how much of a token is kept readable.
	tokenPrefixLen = len(TokenPrefix) + 8
	// tokenTouch is how stale last_used_at may get before a request writes.
	tokenTouch = 5 * time.Minute
	// maxTokenName bounds a token's name.
	maxTokenName = 100
	// maxTokensPerUser bounds how many live tokens one user holds.
	maxTokensPerUser = 100
)

// Errors about tokens.
const (
	// ErrInvalidToken covers an unknown, revoked, or expired token or CLI
	// sign-in, and one whose owner is disabled.
	ErrInvalidToken = UserError("The access token or sign-in is not valid.")
	// ErrTokenName means a token has no usable name.
	ErrTokenName = UserError("A token needs a name of at most 100 characters.")
	// ErrTooManyTokens means the user is at the limit.
	ErrTooManyTokens = UserError("You have too many access tokens. Revoke one first.")
)

// Token describes an access token: what a person makes on their account
// page for a script or an agent. The token itself is not kept.
type Token struct {
	ID     int64
	UserID int64
	Name   string
	// Prefix is the token's first characters.
	Prefix    string
	CreatedAt time.Time
	ExpiresAt *time.Time
	LastUsed  *time.Time
	// Manage is true when its maker let it change what a namespace holds.
	// Without it a token reads and calls.
	Manage bool
	// RackID and Rack are the rack the token was made for, and RackNamespace
	// the namespace that rack is in. An agent that presents the token is
	// served that rack and no other.
	RackID              int64
	Rack, RackNamespace string
}

// tokenColumns reads a token from toolrack.tokens, unaliased, with the rack
// it was made for.
//
//nolint:gosec // column names, not a credential
const tokenColumns = `id, user_id, name, prefix, created_at, expires_at, last_used_at, manage, COALESCE(rack_id, 0),
	COALESCE((SELECT r.name FROM toolrack.racks r WHERE r.id = tokens.rack_id), ''),
	COALESCE((SELECT n.name FROM toolrack.racks r JOIN toolrack.namespaces n ON n.id = r.namespace_id WHERE r.id = tokens.rack_id), '')`

func scanToken(row pgx.Row) (Token, error) {
	var t Token
	err := row.Scan(&t.ID, &t.UserID, &t.Name, &t.Prefix, &t.CreatedAt, &t.ExpiresAt, &t.LastUsed, &t.Manage,
		&t.RackID, &t.Rack, &t.RackNamespace)
	if errors.Is(err, pgx.ErrNoRows) {
		return Token{}, ErrNotFound
	}
	return t, err
}

// NewToken describes an access token to make.
type NewToken struct {
	Name string
	// Lifetime is how long it lasts. Zero means it does not expire.
	Lifetime time.Duration
	// Manage lets it change what a namespace holds.
	Manage bool
	// RackID is the rack it is for. Zero means the default rack of its
	// maker's own namespace. The caller has settled that its maker may use
	// the rack.
	RackID int64
}

// CreateToken makes an access token for a user that reads and calls, and
// returns the token, which is shown once and cannot be read back. lifetime
// zero means it does not expire.
func (s *Service) CreateToken(ctx context.Context, userID int64, name string, lifetime time.Duration) (string, Token, error) {
	return s.MakeToken(ctx, userID, NewToken{Name: name, Lifetime: lifetime})
}

// MakeToken makes an access token for a user and returns the token, which
// is shown once and cannot be read back.
func (s *Service) MakeToken(ctx context.Context, userID int64, n NewToken) (string, Token, error) {
	name, lifetime := strings.TrimSpace(n.Name), n.Lifetime
	if name == "" || len(name) > maxTokenName {
		return "", Token{}, ErrTokenName
	}
	secret, err := newSecret(32)
	if err != nil {
		return "", Token{}, err
	}
	plain := TokenPrefix + secret
	now := s.clock.Now()
	var expires *time.Time
	if lifetime > 0 {
		at := now.Add(lifetime)
		expires = &at
	}
	// The count and the insert are one statement, so the limit holds under
	// concurrent requests.
	tok, err := scanToken(s.pool.QueryRow(ctx, `INSERT INTO toolrack.tokens (user_id, name, token_hash, prefix, created_at, expires_at, manage, rack_id)
		SELECT $1, $2, $3, $4, $5, $6, $8, COALESCE(NULLIF($9::bigint, 0),
			(SELECT r.id FROM toolrack.racks r JOIN toolrack.namespaces n ON n.id = r.namespace_id
				WHERE n.user_id = $1 AND r.name = '`+DefaultRack+`'))
		WHERE (SELECT count(*) FROM toolrack.tokens
			WHERE user_id = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > $5)) < $7
		RETURNING `+tokenColumns,
		userID, name, digest(plain), plain[:tokenPrefixLen], now, expires, maxTokensPerUser, n.Manage, n.RackID))
	if errors.Is(err, ErrNotFound) {
		return "", Token{}, ErrTooManyTokens
	}
	if err != nil {
		return "", Token{}, err
	}
	s.log.Info("access token created", "user_id", userID, "prefix", tok.Prefix, "manage", tok.Manage, "rack_id", tok.RackID)
	return plain, tok, nil
}

// Tokens lists a user's live tokens, newest first.
func (s *Service) Tokens(ctx context.Context, userID int64) ([]Token, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+tokenColumns+` FROM toolrack.tokens
		WHERE user_id = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > $2)
		ORDER BY created_at DESC, id DESC`, userID, s.clock.Now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Token
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeToken ends one of a user's tokens. A token of another user is
// ErrNotFound, the same as one that does not exist.
func (s *Service) RevokeToken(ctx context.Context, userID, tokenID int64) error {
	tag, err := s.pool.Exec(ctx, `UPDATE toolrack.tokens SET revoked_at = $3
		WHERE id = $2 AND user_id = $1 AND revoked_at IS NULL`, userID, tokenID, s.clock.Now())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	s.log.Info("access token revoked", "user_id", userID, "token_id", tokenID)
	return nil
}

// RevokeTokens ends every access token of a user and signs out every machine
// their CLI is signed in on, and reports how many of both it ended. Their
// browsers stay signed in. An administrator uses it when what a user's
// programs hold may have leaked.
func (s *Service) RevokeTokens(ctx context.Context, userID int64) (int64, error) {
	var count int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, revokeTokens, userID, s.clock.Now())
		if err != nil {
			return err
		}
		count = tag.RowsAffected()
		if tag, err = tx.Exec(ctx, closeCLISessions, userID); err != nil {
			return err
		}
		count += tag.RowsAffected()
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.log.Info("access tokens revoked and CLI signed out", "user_id", userID, "count", count)
	return count, nil
}

// revokeTokens ends every live token of user $1 at time $2.
//
//nolint:gosec // a statement, not a credential
const revokeTokens = `UPDATE toolrack.tokens SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`

// TouchToken reports whether an access token still works and still manages,
// and counts as a use of it. Something that holds a connection open for
// one, as a relay does, asks this from time to time: the answer ends the
// connection when the token is revoked or has expired.
func (s *Service) TouchToken(ctx context.Context, id int64) (bool, error) {
	now := s.clock.Now()
	var used *time.Time
	err := s.pool.QueryRow(ctx, `SELECT t.last_used_at
		FROM toolrack.tokens t JOIN toolrack.users u ON u.id = t.user_id
		WHERE t.id = $1 AND t.manage AND t.revoked_at IS NULL AND (t.expires_at IS NULL OR t.expires_at > $2)
			AND u.disabled_at IS NULL`, id, now).Scan(&used)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("auth: check token %d: %w", id, err)
	}
	if used == nil || now.Sub(*used) > tokenTouch {
		_, _ = s.pool.Exec(ctx, `UPDATE toolrack.tokens SET last_used_at = $2 WHERE id = $1`, id, now)
	}
	return true, nil
}

// AuthenticateToken returns the token and its owner for a presented token,
// or ErrInvalidToken.
func (s *Service) AuthenticateToken(ctx context.Context, plain string) (Token, User, error) {
	if !strings.HasPrefix(plain, TokenPrefix) {
		return Token{}, User{}, ErrInvalidToken
	}
	now := s.clock.Now()
	var (
		t Token
		u User
	)
	// The rack comes with the token, in the one statement, so serving an
	// agent its rack costs no more than knowing who it is.
	err := s.pool.QueryRow(ctx, `SELECT t.id, t.user_id, t.name, t.prefix, t.created_at, t.expires_at, t.last_used_at, t.manage,
			COALESCE(r.id, 0), COALESCE(r.name, ''), COALESCE(rn.name, ''),
			`+joinedUserColumns+`
		FROM toolrack.tokens t JOIN toolrack.users u ON u.id = t.user_id
		LEFT JOIN toolrack.racks r ON r.id = t.rack_id
		LEFT JOIN toolrack.namespaces rn ON rn.id = r.namespace_id
		WHERE t.token_hash = $1 AND t.revoked_at IS NULL AND (t.expires_at IS NULL OR t.expires_at > $2)
			AND u.disabled_at IS NULL`, digest(plain), now).
		Scan(append([]any{&t.ID, &t.UserID, &t.Name, &t.Prefix, &t.CreatedAt, &t.ExpiresAt, &t.LastUsed, &t.Manage,
			&t.RackID, &t.Rack, &t.RackNamespace}, userDest(&u)...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Token{}, User{}, ErrInvalidToken
	}
	if err != nil {
		return Token{}, User{}, err
	}
	if t.LastUsed == nil || now.Sub(*t.LastUsed) > tokenTouch {
		t.LastUsed = &now
		_, _ = s.pool.Exec(ctx, `UPDATE toolrack.tokens SET last_used_at = $2 WHERE id = $1`, t.ID, now)
	}
	return t, u, nil
}
