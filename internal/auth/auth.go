// Package auth holds toolrack's user accounts and their credentials: who a
// person is and how they sign in. It is an engine of the core library
// (internal/core), which is the only package that calls it and the one that
// says what each way of signing in may do.
//
// The files: auth.go holds accounts and browser sessions, password.go
// passwords, token.go access tokens, clisession.go the sign-in the CLI
// holds, device.go how the CLI starts one and a person approves it, oidc.go
// sign-in through an OpenID Connect provider, and limiter.go the count of
// failed sign-ins.
//
// # Rules this package keeps
//
//   - A secret a client presents (a session cookie, an access token, a CLI
//     sign-in's secret, a device code) is a long random value, and only its SHA-256 is stored.
//     Reading the database does not let anyone act as a user.
//   - A person makes an access token and hands it to a script or an agent;
//     `toolrack login` makes a CLI sign-in, which ends when it goes unused.
//     They are two things in two tables. A token records whether its maker
//     let it manage; what that means is the core's to say.
//   - A person from a provider is the issuer and subject it names, never a
//     username or an email address.
//   - A password is stored only as an Argon2id hash.
//   - A failed sign-in says the same thing whether the username exists or
//     not, and takes about as long.
//   - There is always at least one enabled administrator.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jlrickert/cli-toolkit/clock"
)

// UserError is an error whose text is written for the person using
// toolrack and is safe to show them.
type UserError string

func (e UserError) Error() string { return string(e) }

// Errors a caller can tell apart.
const (
	// ErrInvalidCredentials covers a wrong password, an unknown username, a
	// user without a password, and a disabled user alike.
	ErrInvalidCredentials = UserError("The username or password is not correct.")
	// ErrThrottled means too many failed sign-ins for this username from
	// this address.
	ErrThrottled = UserError("Too many failed attempts. Wait a few minutes and try again.")
	// ErrUsernameTaken means another user has the username.
	ErrUsernameTaken = UserError("That username is already taken.")
	// ErrInvalidUsername means the username does not fit the rule.
	ErrInvalidUsername = UserError("A username is 1 to 63 lower-case letters, digits, dots, hyphens, or underscores, and starts with a letter or digit.")
	// ErrLastAdmin protects the last enabled administrator.
	ErrLastAdmin = UserError("This is the last administrator. Make another user an administrator first.")
	// ErrNotFound means there is no such user or session.
	ErrNotFound = UserError("No such user.")
)

const (
	// SessionLifetime is how long a session lasts without use. Each use
	// extends it.
	SessionLifetime = 14 * 24 * time.Hour
	// sessionMaxAge is how long a session lasts however much it is used.
	// After it the person signs in again, so an account that has since lost
	// its password or its rights does not keep a session alive by using it.
	sessionMaxAge = 30 * 24 * time.Hour
	// oidcSessionMaxAge is the same limit for a session opened through the
	// provider. It is short because the provider is where such a person is
	// removed or loses a role, and toolrack hears of it only at a sign-in.
	// Signing in again takes one click while the provider's own session
	// lasts.
	oidcSessionMaxAge = 24 * time.Hour
	// sessionTouch is how stale last_seen_at may get before a request
	// writes to the session row. It keeps reads from becoming writes.
	sessionTouch = time.Hour

	// MethodPassword and MethodOIDC say how a session was opened.
	MethodPassword = "password"
	MethodOIDC     = "oidc"
)

// User is an account.
type User struct {
	ID int64
	// NamespaceID is the user's personal namespace, which owns what is
	// theirs alone. It is made with the account.
	NamespaceID int64
	Username    string
	DisplayName string
	Email       string
	// IsAdmin is the administrator grant made inside toolrack. OIDCAdmin is
	// the one the identity provider makes. Use Admin to decide access.
	IsAdmin, OIDCAdmin bool
	// HasPassword is false for a user who signs in only through a provider.
	HasPassword        bool
	MustChangePassword bool
	DisabledAt         *time.Time
	CreatedAt          time.Time
	// Theme names the theme the user chose for the interface. Empty is the
	// default one.
	Theme string
	// Shared is the shared namespaces the user is in, by name. It is read
	// with the user, so asking who someone is also says where they may go.
	Shared []Membership
	// Invited is how many invitations to shared namespaces wait for the
	// user's answer. It is read with the user too, so every page can say
	// that one is waiting.
	Invited int
	// Publishing is whether people publish connections on the server, read
	// with the user so that a page can link to what is published.
	Publishing bool
}

// Admin reports whether the user is an administrator, by either grant.
func (u User) Admin() bool { return u.IsAdmin || u.OIDCAdmin }

// Disabled reports whether the user has been disabled.
func (u User) Disabled() bool { return u.DisabledAt != nil }

// Name is what to call the user on a page.
func (u User) Name() string {
	if u.DisplayName != "" {
		return u.DisplayName
	}
	return u.Username
}

// Session is a signed-in browser.
type Session struct {
	// idHash identifies the row.
	idHash    string
	UserID    int64
	CSRFToken string
	Method    string
	CreatedAt time.Time
	LastSeen  time.Time
	ExpiresAt time.Time
}

// Options configures a Service.
type Options struct {
	// Clock tells the time. Nil means the system clock.
	Clock clock.Clock
	// Logger receives security events. Nil discards them.
	Logger *slog.Logger
	// Hash are the cost settings for new password hashes. The zero value
	// means DefaultHashParams.
	Hash HashParams
	// DeviceInterval is how often the CLI may poll while a sign-in waits
	// for approval. Zero means DefaultDeviceInterval.
	DeviceInterval time.Duration
}

// Service is the entry point to accounts and sessions.
type Service struct {
	pool    *pgxpool.Pool
	clock   clock.Clock
	log     *slog.Logger
	hash    HashParams
	limiter *limiter
	// hashSlots bounds how many password hashes are computed at once. Each
	// takes the memory the cost settings name, so without a bound a burst of
	// sign-in attempts would take that much memory each.
	hashSlots chan struct{}
	// deviceInterval is the least time between a CLI's polls.
	deviceInterval time.Duration
	// dummyHash is verified against when a username is unknown, so that an
	// unknown user costs a sign-in attempt as much as a wrong password.
	dummyHash string
}

// New returns a Service backed by pool.
func New(pool *pgxpool.Pool, opts Options) (*Service, error) {
	s := &Service{pool: pool, clock: clock.OrDefault(opts.Clock), log: opts.Logger, hash: opts.Hash}
	s.hashSlots = make(chan struct{}, max(2, runtime.GOMAXPROCS(0)))
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.hash == (HashParams{}) {
		s.hash = DefaultHashParams
	}
	s.limiter = newLimiter(s.clock)
	s.deviceInterval = opts.DeviceInterval
	if s.deviceInterval <= 0 {
		s.deviceInterval = DefaultDeviceInterval
	}
	dummy, err := hashPassword("not a real password", s.hash)
	if err != nil {
		return nil, err
	}
	s.dummyHash = dummy
	return s, nil
}

// hashNew hashes a new password, waiting for a free slot.
func (s *Service) hashNew(ctx context.Context, password string) (string, error) {
	select {
	case s.hashSlots <- struct{}{}:
		defer func() { <-s.hashSlots }()
		return hashPassword(password, s.hash)
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// verify checks password against a stored hash, waiting for a free slot. It
// reports whether they match and whether the hash should be replaced.
func (s *Service) verify(ctx context.Context, encoded, password string) (ok, stale bool, err error) {
	select {
	case s.hashSlots <- struct{}{}:
		defer func() { <-s.hashSlots }()
		ok, stale = verifyPassword(encoded, password, s.hash)
		return ok, stale, nil
	case <-ctx.Done():
		return false, false, ctx.Err()
	}
}

// maxSessionAge is how long a session opened by method may last.
func maxSessionAge(method string) time.Duration {
	if method == MethodOIDC {
		return oidcSessionMaxAge
	}
	return sessionMaxAge
}

var usernameRule = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// NormalizeUsername lower-cases and trims a username, and reports whether
// the result fits the rule.
func NormalizeUsername(name string) (string, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	return name, usernameRule.MatchString(name)
}

// newSecret returns n random bytes in hex.
func newSecret(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// formatID prints a row id for a log line or a limiter key.
func formatID(id int64) string { return strconv.FormatInt(id, 10) }

// digest is how a presented secret is stored and looked up.
func digest(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// userColumns reads a user from toolrack.users, which the query must not
// alias: the personal namespace is found by the table's name.
var userColumns = `id, username, display_name, email, is_admin, oidc_admin,
	password_hash IS NOT NULL, must_change_password, disabled_at, created_at,
	COALESCE((SELECT n.id FROM toolrack.namespaces n WHERE n.user_id = users.id), 0), theme, ` + memberships("users.id")

// insertNamespace makes the personal namespace of a user just created, in
// the transaction that created them, and the rack every namespace starts
// with. The namespace carries their username, so a name another namespace
// holds cannot become a username.
const insertNamespace = `WITH made AS (
		INSERT INTO toolrack.namespaces (name, kind, user_id) VALUES ($1, 'personal', $2) RETURNING id)
	INSERT INTO toolrack.racks (namespace_id, name) SELECT id, '` + DefaultRack + `' FROM made`

// DefaultRack is the name of the rack every namespace starts with.
const DefaultRack = "default"

// joinedUserColumns is userColumns for a query that joins toolrack.users
// as u.
var joinedUserColumns = `u.id, u.username, u.display_name, u.email, u.is_admin, u.oidc_admin,
	u.password_hash IS NOT NULL, u.must_change_password, u.disabled_at, u.created_at,
	COALESCE((SELECT n.id FROM toolrack.namespaces n WHERE n.user_id = u.id), 0), u.theme, ` + memberships("u.id")

// userDest is where a row of userColumns or joinedUserColumns is scanned.
func userDest(u *User) []any {
	return []any{
		&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.IsAdmin, &u.OIDCAdmin,
		&u.HasPassword, &u.MustChangePassword, &u.DisabledAt, &u.CreatedAt, &u.NamespaceID,
		&u.Theme, &u.Shared, &u.Invited, &u.Publishing,
	}
}

func scanUser(row pgx.Row) (User, error) {
	var u User
	err := row.Scan(userDest(&u)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

// NewUser describes an account to create.
type NewUser struct {
	Username    string
	DisplayName string
	Email       string
	// Password may be empty for a user who will sign in only through a
	// provider.
	Password string
	Admin    bool
	// MustChangePassword makes the user choose a new password at the first
	// sign-in.
	MustChangePassword bool
}

// CreateUser adds an account.
func (s *Service) CreateUser(ctx context.Context, n NewUser) (User, error) {
	return s.createUser(ctx, n, false)
}

func (s *Service) createUser(ctx context.Context, n NewUser, onlyIfNone bool) (User, error) {
	username, ok := NormalizeUsername(n.Username)
	if !ok {
		return User{}, ErrInvalidUsername
	}
	var hash *string
	if n.Password != "" {
		if err := checkPassword(username, n.Password); err != nil {
			return User{}, err
		}
		h, err := s.hashNew(ctx, n.Password)
		if err != nil {
			return User{}, err
		}
		hash = &h
	}
	// One statement, so two servers starting together cannot both create
	// the first user.
	query := `INSERT INTO toolrack.users (username, display_name, email, password_hash, is_admin, must_change_password)
		SELECT $1, $2, $3, $4, $5, $6`
	if onlyIfNone {
		query += ` WHERE NOT EXISTS (SELECT 1 FROM toolrack.users)`
	}
	query += ` RETURNING id`
	taken := func(err error) bool {
		var pgErr *pgconn.PgError
		return errors.As(err, &pgErr) && pgErr.Code == "23505"
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return User{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id int64
	err = tx.QueryRow(ctx, query,
		username, strings.TrimSpace(n.DisplayName), strings.TrimSpace(n.Email), hash, n.Admin, n.MustChangePassword).Scan(&id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return User{}, ErrNotFound
	case taken(err):
		return User{}, ErrUsernameTaken
	case err != nil:
		return User{}, err
	}
	// The namespace's name is the username: one pool of names.
	if _, err := tx.Exec(ctx, insertNamespace, username, id); taken(err) {
		return User{}, ErrUsernameTaken
	} else if err != nil {
		return User{}, err
	}
	u, err := scanUser(tx.QueryRow(ctx, `SELECT `+userColumns+` FROM toolrack.users WHERE id = $1`, id))
	if err != nil {
		return User{}, err
	}
	return u, tx.Commit(ctx)
}

// Bootstrap creates the first administrator when no user exists yet, and
// reports whether it did. The account must choose a new password at its
// first sign-in, so the password it was created with stops working.
func (s *Service) Bootstrap(ctx context.Context, username, password string) (bool, error) {
	if password == "" {
		return false, errors.New("auth: the first administrator needs a password")
	}
	u, err := s.createUser(ctx, NewUser{Username: username, Password: password, Admin: true, MustChangePassword: true}, true)
	if errors.Is(err, ErrNotFound) {
		// The guarded insert returned no row: a user already exists.
		return false, nil
	}
	if err != nil {
		return false, err
	}
	s.log.Info("created the first administrator", "username", u.Username)
	return true, nil
}

// HasUsers reports whether any account exists.
func (s *Service) HasUsers(ctx context.Context) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM toolrack.users)`).Scan(&exists)
	return exists, err
}

// Users lists every account, by username.
func (s *Service) Users(ctx context.Context) ([]User, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+userColumns+` FROM toolrack.users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// UserFilter narrows a page of FindUsers.
type UserFilter struct {
	// Query matches any part of a username or display name. Empty matches
	// everyone.
	Query string
	// Role is RoleAdmin, RoleUser, or empty for both.
	Role string
	// Limit is the page size, and Offset how many accounts come before it.
	// A Limit of zero, or more than MaxUsersListed, means MaxUsersListed.
	Limit, Offset int
}

// MaxUsersListed is the most accounts one page holds.
const MaxUsersListed = 200

// The values of UserFilter.Role.
const (
	RoleAdmin = "admin"
	RoleUser  = "user"
)

// FindUsers returns one page of the accounts that match f, by username, and
// how many match in all.
func (s *Service) FindUsers(ctx context.Context, f UserFilter) ([]User, int, error) {
	// A query is a plain substring: LIKE's own wildcards are escaped.
	pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(strings.TrimSpace(f.Query))) + "%"
	const where = ` FROM toolrack.users
		WHERE (username LIKE $1 OR lower(display_name) LIKE $1)
		  AND ($2 = '' OR ($2 = 'admin') = (is_admin OR oidc_admin))`

	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*)`+where, pattern, f.Role).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := f.Limit
	if limit <= 0 || limit > MaxUsersListed {
		limit = MaxUsersListed
	}
	rows, err := s.pool.Query(ctx, `SELECT `+userColumns+where+` ORDER BY username LIMIT $3 OFFSET $4`,
		pattern, f.Role, limit, max(f.Offset, 0))
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var users []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, 0, err
		}
		users = append(users, u)
	}
	return users, total, rows.Err()
}

// UserByID returns one account, or ErrNotFound.
func (s *Service) UserByID(ctx context.Context, id int64) (User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userColumns+` FROM toolrack.users WHERE id = $1`, id))
}

// UserByUsername returns one account, or ErrNotFound.
func (s *Service) UserByUsername(ctx context.Context, username string) (User, error) {
	username, _ = NormalizeUsername(username)
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userColumns+` FROM toolrack.users WHERE username = $1`, username))
}

// otherAdminExists is the condition that keeps one enabled administrator:
// some enabled administrator other than user $1.
const otherAdminExists = `EXISTS (SELECT 1 FROM toolrack.users o
	WHERE o.id <> $1 AND (o.is_admin OR o.oidc_admin) AND o.disabled_at IS NULL)`

// guarded runs an UPDATE on one user that must not remove the last enabled
// administrator. The statement's WHERE clause carries the guard; when it
// changes nothing, this works out whether the user is missing or protected.
func (s *Service) guarded(ctx context.Context, id int64, query string, args ...any) error {
	tag, err := s.pool.Exec(ctx, query, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	if _, err := s.UserByID(ctx, id); err != nil {
		return err
	}
	return ErrLastAdmin
}

// SetDisabled disables or enables an account. Disabling signs the user out
// everywhere.
func (s *Service) SetDisabled(ctx context.Context, id int64, disabled bool) error {
	if !disabled {
		tag, err := s.pool.Exec(ctx, `UPDATE toolrack.users SET disabled_at = NULL, updated_at = now() WHERE id = $1`, id)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	}
	err := s.guarded(ctx, id, `UPDATE toolrack.users u SET disabled_at = $2, updated_at = now()
		WHERE u.id = $1 AND (NOT (u.is_admin OR u.oidc_admin) OR `+otherAdminExists+`)`, id, s.clock.Now())
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `DELETE FROM toolrack.sessions WHERE user_id = $1`, id)
	return err
}

// SetAdmin grants or removes the administrator grant made inside toolrack.
func (s *Service) SetAdmin(ctx context.Context, id int64, admin bool) error {
	if admin {
		tag, err := s.pool.Exec(ctx, `UPDATE toolrack.users SET is_admin = true, updated_at = now() WHERE id = $1`, id)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	}
	// Removing the grant from someone the provider also makes an
	// administrator leaves them one, so it cannot strand the instance.
	return s.guarded(ctx, id, `UPDATE toolrack.users u SET is_admin = false, updated_at = now()
		WHERE u.id = $1 AND (u.oidc_admin OR u.disabled_at IS NOT NULL OR `+otherAdminExists+`)`, id)
}

// SetPassword gives an account a new password, signs it out everywhere, and
// revokes its access tokens: a reset is what an administrator reaches for
// when an account may be in the wrong hands, and a token made by those hands
// must not outlive it. mustChange makes the user choose their own password
// at the next sign-in.
func (s *Service) SetPassword(ctx context.Context, id int64, password string, mustChange bool) error {
	u, err := s.UserByID(ctx, id)
	if err != nil {
		return err
	}
	if err := checkPassword(u.Username, password); err != nil {
		return err
	}
	hash, err := s.hashNew(ctx, password)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE toolrack.users SET password_hash = $2, must_change_password = $3, updated_at = now() WHERE id = $1`,
			id, hash, mustChange); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM toolrack.sessions WHERE user_id = $1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, closeCLISessions, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, revokeTokens, id, s.clock.Now())
		return err
	})
}

// ChangePassword lets a signed-in user choose a new password. It needs the
// current one, and it ends every other session of the user; keep is the
// session making the change.
func (s *Service) ChangePassword(ctx context.Context, userID int64, current, next string, keep *Session) error {
	var (
		username string
		stored   *string
	)
	err := s.pool.QueryRow(ctx, `SELECT username, password_hash FROM toolrack.users WHERE id = $1 AND disabled_at IS NULL`, userID).
		Scan(&username, &stored)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	// A user without a password (provider sign-in only) may set a first one
	// without proving an old one; the session already proves who they are.
	if stored != nil {
		ok, _, err := s.verify(ctx, *stored, current)
		if err != nil {
			return err
		}
		if !ok {
			return &PasswordError{"The current password is not correct."}
		}
		if current == next {
			return &PasswordError{"The new password must differ from the current one."}
		}
	}
	if err := checkPassword(username, next); err != nil {
		return err
	}
	hash, err := s.hashNew(ctx, next)
	if err != nil {
		return err
	}
	keepHash := ""
	if keep != nil {
		keepHash = keep.idHash
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE toolrack.users SET password_hash = $2, must_change_password = false, updated_at = now() WHERE id = $1`,
			userID, hash); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM toolrack.sessions WHERE user_id = $1 AND id_hash <> $2`, userID, keepHash)
		return err
	})
}

// Login checks a username and password and opens a session. It returns the
// value for the session cookie. remoteAddr identifies the client for
// throttling.
func (s *Service) Login(ctx context.Context, username, password, remoteAddr string) (string, error) {
	username, _ = NormalizeUsername(username)
	key := username + "|" + remoteAddr
	if !s.limiter.allow(key) {
		s.log.Warn("sign-in throttled", "username", username, "remote", remoteAddr)
		return "", ErrThrottled
	}

	var (
		id       int64
		stored   *string
		disabled *time.Time
	)
	err := s.pool.QueryRow(ctx, `SELECT id, password_hash, disabled_at FROM toolrack.users WHERE username = $1`, username).
		Scan(&id, &stored, &disabled)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	hash := s.dummyHash
	usable := err == nil && stored != nil && disabled == nil
	if usable {
		hash = *stored
	}
	// Always verify something, so an unknown user takes as long as a wrong
	// password.
	ok, stale, err := s.verify(ctx, hash, password)
	if err != nil {
		return "", err
	}
	if !usable || !ok {
		s.limiter.fail(key)
		s.log.Warn("sign-in failed", "username", username, "remote", remoteAddr)
		return "", ErrInvalidCredentials
	}
	s.limiter.reset(key)

	if stale {
		// The cost settings were raised since this hash was made.
		if fresh, err := s.hashNew(ctx, password); err == nil {
			_, _ = s.pool.Exec(ctx, `UPDATE toolrack.users SET password_hash = $2 WHERE id = $1`, id, fresh)
		}
	}
	return s.OpenSession(ctx, id, MethodPassword)
}

// OpenSession opens a session for a user who has already proved who they
// are, and returns the value for the session cookie.
func (s *Service) OpenSession(ctx context.Context, userID int64, method string) (string, error) {
	id, err := newSecret(32)
	if err != nil {
		return "", err
	}
	csrf, err := newSecret(32)
	if err != nil {
		return "", err
	}
	now := s.clock.Now()
	_, err = s.pool.Exec(ctx, `INSERT INTO toolrack.sessions (id_hash, user_id, csrf_token, method, created_at, last_seen_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $5, $6)`, digest(id), userID, csrf, method, now, now.Add(min(SessionLifetime, maxSessionAge(method))))
	if err != nil {
		return "", err
	}
	// Old rows are cleared here, where a write is already happening.
	_, _ = s.pool.Exec(ctx, `DELETE FROM toolrack.sessions WHERE expires_at < $1`, now)
	return id, nil
}

// SessionByCookie returns the session and user for a cookie value, or ErrNotFound
// when the session does not exist, has expired, is older than a session may
// get, or belongs to a disabled user.
func (s *Service) SessionByCookie(ctx context.Context, cookie string) (Session, User, error) {
	if cookie == "" {
		return Session{}, User{}, ErrNotFound
	}
	now := s.clock.Now()
	sess := Session{idHash: digest(cookie)}
	var u User
	err := s.pool.QueryRow(ctx, `SELECT s.user_id, s.csrf_token, s.method, s.created_at, s.last_seen_at, s.expires_at,
			`+joinedUserColumns+`
		FROM toolrack.sessions s JOIN toolrack.users u ON u.id = s.user_id
		WHERE s.id_hash = $1 AND s.expires_at > $2 AND u.disabled_at IS NULL`, sess.idHash, now).
		Scan(append([]any{&sess.UserID, &sess.CSRFToken, &sess.Method, &sess.CreatedAt, &sess.LastSeen, &sess.ExpiresAt}, userDest(&u)...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, User{}, ErrNotFound
	}
	if err != nil {
		return Session{}, User{}, err
	}
	oldest := sess.CreatedAt.Add(maxSessionAge(sess.Method))
	if !now.Before(oldest) {
		_, _ = s.pool.Exec(ctx, `DELETE FROM toolrack.sessions WHERE id_hash = $1`, sess.idHash)
		return Session{}, User{}, ErrNotFound
	}
	if now.Sub(sess.LastSeen) > sessionTouch {
		sess.LastSeen = now
		if sess.ExpiresAt = now.Add(SessionLifetime); sess.ExpiresAt.After(oldest) {
			sess.ExpiresAt = oldest
		}
		_, _ = s.pool.Exec(ctx, `UPDATE toolrack.sessions SET last_seen_at = $2, expires_at = $3 WHERE id_hash = $1`,
			sess.idHash, sess.LastSeen, sess.ExpiresAt)
	}
	return sess, u, nil
}

// CloseSession ends one session.
func (s *Service) CloseSession(ctx context.Context, sess Session) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM toolrack.sessions WHERE id_hash = $1`, sess.idHash)
	return err
}

// SessionInfo describes one of a user's sessions for the account page.
type SessionInfo struct {
	Method    string
	CreatedAt time.Time
	LastSeen  time.Time
	// Current marks the session the request came from.
	Current bool
}

// Sessions lists a user's live sessions, newest first.
func (s *Service) Sessions(ctx context.Context, userID int64, current *Session) ([]SessionInfo, error) {
	rows, err := s.pool.Query(ctx, `SELECT id_hash, method, created_at, last_seen_at FROM toolrack.sessions
		WHERE user_id = $1 AND expires_at > $2 ORDER BY created_at DESC`, userID, s.clock.Now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionInfo
	for rows.Next() {
		var (
			hash string
			info SessionInfo
		)
		if err := rows.Scan(&hash, &info.Method, &info.CreatedAt, &info.LastSeen); err != nil {
			return nil, err
		}
		info.Current = current != nil && hash == current.idHash
		out = append(out, info)
	}
	return out, rows.Err()
}

// SetTheme records the theme a user chose for the interface. The caller
// has checked that it names one.
func (s *Service) SetTheme(ctx context.Context, userID int64, theme string) error {
	_, err := s.pool.Exec(ctx, `UPDATE toolrack.users SET theme = $2 WHERE id = $1`, userID, theme)
	return err
}

// CloseOtherSessions ends every session of the user except keep.
func (s *Service) CloseOtherSessions(ctx context.Context, userID int64, keep Session) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM toolrack.sessions WHERE user_id = $1 AND id_hash <> $2`, userID, keep.idHash)
	return err
}
