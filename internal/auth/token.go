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

	// KindPersonal and KindCLI say how a token was made.
	KindPersonal = "personal"
	KindCLI      = "cli"
)

// Errors about tokens.
const (
	// ErrInvalidToken covers an unknown, revoked, or expired token and one
	// whose owner is disabled.
	ErrInvalidToken = UserError("The access token is not valid.")
	// ErrTokenName means a token has no usable name.
	ErrTokenName = UserError("A token needs a name of at most 100 characters.")
	// ErrTooManyTokens means the user is at the limit.
	ErrTooManyTokens = UserError("You have too many access tokens. Revoke one first.")
)

// Token describes an access token. The token itself is not kept.
type Token struct {
	ID     int64
	UserID int64
	Name   string
	Kind   string
	// Prefix is the token's first characters.
	Prefix    string
	CreatedAt time.Time
	ExpiresAt *time.Time
	LastUsed  *time.Time
}

//nolint:gosec // column names, not a credential
const tokenColumns = `id, user_id, name, kind, prefix, created_at, expires_at, last_used_at`

func scanToken(row pgx.Row) (Token, error) {
	var t Token
	err := row.Scan(&t.ID, &t.UserID, &t.Name, &t.Kind, &t.Prefix, &t.CreatedAt, &t.ExpiresAt, &t.LastUsed)
	if errors.Is(err, pgx.ErrNoRows) {
		return Token{}, ErrNotFound
	}
	return t, err
}

// querier is what CreateToken needs from a pool or a transaction.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// CreateToken makes an access token for a user and returns the token, which
// is shown once and cannot be read back. lifetime zero means it does not
// expire.
func (s *Service) CreateToken(ctx context.Context, userID int64, name, kind string, lifetime time.Duration) (string, Token, error) {
	return s.createToken(ctx, s.pool, userID, name, kind, lifetime)
}

func (s *Service) createToken(ctx context.Context, q querier, userID int64, name, kind string, lifetime time.Duration) (string, Token, error) {
	name = strings.TrimSpace(name)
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
	tok, err := scanToken(q.QueryRow(ctx, `INSERT INTO toolrack.tokens (user_id, name, kind, token_hash, prefix, created_at, expires_at)
		SELECT $1, $2, $3, $4, $5, $6, $7
		WHERE (SELECT count(*) FROM toolrack.tokens
			WHERE user_id = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > $6)) < $8
		RETURNING `+tokenColumns,
		userID, name, kind, digest(plain), plain[:tokenPrefixLen], now, expires, maxTokensPerUser))
	if errors.Is(err, ErrNotFound) {
		return "", Token{}, ErrTooManyTokens
	}
	if err != nil {
		return "", Token{}, err
	}
	s.log.Info("access token created", "user_id", userID, "kind", kind, "prefix", tok.Prefix)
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

// RevokeTokens ends every token of a user, and reports how many it ended.
// An administrator uses it when a user's tokens may have leaked.
func (s *Service) RevokeTokens(ctx context.Context, userID int64) (int64, error) {
	tag, err := s.pool.Exec(ctx, revokeTokens, userID, s.clock.Now())
	if err != nil {
		return 0, err
	}
	s.log.Info("access tokens revoked", "user_id", userID, "count", tag.RowsAffected())
	return tag.RowsAffected(), nil
}

// revokeTokens ends every live token of user $1 at time $2.
//
//nolint:gosec // a statement, not a credential
const revokeTokens = `UPDATE toolrack.tokens SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`

// TokenLive reports whether a token still works: it is not revoked or
// expired, and its owner's account is not disabled. Something that holds a
// connection open for a token asks this from time to time.
func (s *Service) TokenLive(ctx context.Context, tokenID int64) (bool, error) {
	var live bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1
		FROM toolrack.tokens t JOIN toolrack.users u ON u.id = t.user_id
		WHERE t.id = $1 AND t.revoked_at IS NULL AND (t.expires_at IS NULL OR t.expires_at > $2)
			AND u.disabled_at IS NULL)`, tokenID, s.clock.Now()).Scan(&live)
	if err != nil {
		return false, fmt.Errorf("auth: check token %d: %w", tokenID, err)
	}
	return live, nil
}

// authenticateToken returns the token and its owner for a presented token,
// or ErrInvalidToken.
func (s *Service) authenticateToken(ctx context.Context, plain string) (Token, User, error) {
	if !strings.HasPrefix(plain, TokenPrefix) {
		return Token{}, User{}, ErrInvalidToken
	}
	now := s.clock.Now()
	var (
		t Token
		u User
	)
	err := s.pool.QueryRow(ctx, `SELECT t.id, t.user_id, t.name, t.kind, t.prefix, t.created_at, t.expires_at, t.last_used_at,
			u.id, u.username, u.display_name, u.email, u.is_admin, u.oidc_admin,
			u.password_hash IS NOT NULL, u.must_change_password, u.disabled_at, u.created_at
		FROM toolrack.tokens t JOIN toolrack.users u ON u.id = t.user_id
		WHERE t.token_hash = $1 AND t.revoked_at IS NULL AND (t.expires_at IS NULL OR t.expires_at > $2)
			AND u.disabled_at IS NULL`, digest(plain), now).
		Scan(&t.ID, &t.UserID, &t.Name, &t.Kind, &t.Prefix, &t.CreatedAt, &t.ExpiresAt, &t.LastUsed,
			&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.IsAdmin, &u.OIDCAdmin,
			&u.HasPassword, &u.MustChangePassword, &u.DisabledAt, &u.CreatedAt)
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
