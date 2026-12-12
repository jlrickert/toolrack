package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"
)

// Sign-in through an OpenID Connect provider is optional and additional:
// passwords keep working beside it.
//
// # Rules this file keeps
//
//   - A person at the provider is identified by issuer and subject, nothing
//     else. A sign-in is never attached to an existing account because a
//     username or an email matches.
//   - The state that travels through the provider is stored hashed, works
//     once, expires, and is tied to the browser that started the sign-in.
//   - The ID token's signature, issuer, audience, expiry, and nonce are all
//     checked before anything in it is believed.
//   - A person seen for the first time chooses their username. Until they
//     have, there is no user, no namespace and no session for them: only a
//     row that expires, which the browser that signed in holds the key to.

const (
	// OIDCCallbackPath is where the provider sends the browser back. The
	// provider's client must list the base URL followed by this path as a
	// redirect address.
	OIDCCallbackPath = "/auth/oidc/callback"
	// OIDCLoginPath starts a sign-in through the provider.
	OIDCLoginPath = "/auth/oidc/login"
	// OIDCUsernamePath is where a person seen for the first time chooses
	// their username.
	OIDCUsernamePath = "/auth/oidc/username"

	// oidcStateLifetime is how long a person has to sign in at the provider.
	oidcStateLifetime = 10 * time.Minute
	// oidcTimeout bounds each conversation with the provider.
	oidcTimeout = 10 * time.Second
	// oidcSignUpLifetime is how long a person seen for the first time has
	// to choose a username.
	oidcSignUpLifetime = 10 * time.Minute
)

// Errors a sign-in through the provider can end in.
const (
	// ErrOIDCUnavailable means the provider could not be reached.
	ErrOIDCUnavailable = UserError("The sign-in provider cannot be reached right now. Try again later, or sign in with a password.")
	// ErrOIDCFailed covers every way the round trip can go wrong: an
	// unknown, used, or expired state, another browser, a refused code, a
	// token that does not verify.
	ErrOIDCFailed = UserError("Signing in through the provider did not complete. Try again.")
	// ErrOIDCNotAllowed means the provider vouched for the person, and
	// toolrack still refuses them: a missing role, or a disabled account.
	ErrOIDCNotAllowed = UserError("Your account is not allowed to use this toolrack. Ask an administrator.")
)

// OIDCOptions configures sign-in through a provider.
type OIDCOptions struct {
	// Issuer is the provider's issuer URL, where its discovery document is.
	Issuer string
	// ClientID and ClientSecret identify toolrack to the provider. The
	// secret is empty for a public client.
	ClientID, ClientSecret string
	// BaseURL is toolrack's public address. The provider sends the browser
	// back to BaseURL + OIDCCallbackPath.
	BaseURL string
	// RolesClaim names the ID token claim that lists the person's roles. A
	// dot reaches into an object: "realm_access.roles". Empty means "roles".
	RolesClaim string
	// AdminRole makes its holders administrators. Empty means the provider
	// makes nobody an administrator.
	AdminRole string
	// RequiredRole is needed to sign in at all. Empty means anyone the
	// provider lets through.
	RequiredRole string
	// HTTP talks to the provider. Nil means a client with a timeout.
	HTTP *http.Client
}

// OIDC signs people in through one OpenID Connect provider.
type OIDC struct {
	svc  *Service
	opts OIDCOptions
	http *http.Client

	// mu guards the provider's configuration, which is fetched on first
	// use. toolrackd therefore starts while the provider is down, and a
	// failed fetch is tried again by the next sign-in.
	mu       sync.Mutex
	provider *oidc.Provider
	verifier *oidc.IDTokenVerifier
	logout   string
}

// NewOIDC returns sign-in through the provider described by opts. It does
// not contact the provider.
func NewOIDC(svc *Service, opts OIDCOptions) (*OIDC, error) {
	for name, value := range map[string]string{"issuer": opts.Issuer, "base URL": opts.BaseURL} {
		u, err := url.Parse(value)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, fmt.Errorf("auth: the OIDC %s %q is not an http or https URL", name, value)
		}
	}
	if opts.ClientID == "" {
		return nil, errors.New("auth: OIDC needs a client id")
	}
	if opts.RolesClaim == "" {
		opts.RolesClaim = "roles"
	}
	opts.BaseURL = strings.TrimRight(opts.BaseURL, "/")
	o := &OIDC{svc: svc, opts: opts, http: opts.HTTP}
	if o.http == nil {
		o.http = &http.Client{Timeout: oidcTimeout}
	}
	return o, nil
}

// discover returns the provider's configuration, fetching it when it is not
// known yet.
func (o *OIDC) discover(ctx context.Context) (*oidc.Provider, *oidc.IDTokenVerifier, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.provider != nil {
		return o.provider, o.verifier, nil
	}
	ctx, cancel := context.WithTimeout(oidc.ClientContext(ctx, o.http), oidcTimeout)
	defer cancel()
	p, err := oidc.NewProvider(ctx, o.opts.Issuer)
	if err != nil {
		o.svc.log.Warn("OIDC discovery failed", "issuer", o.opts.Issuer, "error", err)
		return nil, nil, ErrOIDCUnavailable
	}
	var meta struct {
		EndSession string `json:"end_session_endpoint"`
	}
	_ = p.Claims(&meta)
	o.provider, o.verifier, o.logout = p, p.Verifier(&oidc.Config{ClientID: o.opts.ClientID}), meta.EndSession
	return o.provider, o.verifier, nil
}

func (o *OIDC) config(p *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     o.opts.ClientID,
		ClientSecret: o.opts.ClientSecret,
		Endpoint:     p.Endpoint(),
		RedirectURL:  o.opts.BaseURL + OIDCCallbackPath,
		Scopes:       []string{oidc.ScopeOpenID, "profile", "email"},
	}
}

// Begin starts a sign-in. It returns the provider's address to send the
// browser to, and a value to give that browser in a cookie: Finish needs it
// back, so only the browser that started the sign-in can finish it. next is
// where the person goes afterwards.
func (o *OIDC) Begin(ctx context.Context, next string) (authURL, browser string, err error) {
	p, _, err := o.discover(ctx)
	if err != nil {
		return "", "", err
	}
	state, err := newSecret(32)
	if err != nil {
		return "", "", err
	}
	nonce, err := newSecret(32)
	if err != nil {
		return "", "", err
	}
	browser, err = newSecret(32)
	if err != nil {
		return "", "", err
	}
	verifier := oauth2.GenerateVerifier()
	now := o.svc.clock.Now()
	if _, err := o.svc.pool.Exec(ctx, `DELETE FROM toolrack.oidc_states WHERE expires_at < $1`, now); err != nil {
		return "", "", err
	}
	_, err = o.svc.pool.Exec(ctx, `INSERT INTO toolrack.oidc_states (state_hash, browser_hash, verifier, nonce, next, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		digest(state), digest(browser), verifier, nonce, SafeNext(next), now, now.Add(oidcStateLifetime))
	if err != nil {
		return "", "", err
	}
	return o.config(p).AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), browser, nil
}

// claims is what toolrack reads from an ID token.
type claims struct {
	Subject  string
	Username string
	Name     string
	Email    string
	Roles    []string
}

// Finished is how a sign-in the provider sent back ended.
type Finished struct {
	// Session is the value for the session cookie, and Next where to send
	// the person. Session is empty for a person seen for the first time.
	Session, Next string
	// SignUp is set instead for a person seen for the first time: the value
	// their browser keeps until Choose is given it with a username.
	SignUp string
}

// Finish completes a sign-in the provider sent back: state and code are
// from the callback's address, browser from the cookie Begin's value was
// put in. A person toolrack has seen before is signed in. One it has not
// is kept until they choose a username.
func (o *OIDC) Finish(ctx context.Context, state, code, browser string) (Finished, error) {
	session, next, signUp, err := o.finish(ctx, state, code, browser)
	return Finished{Session: session, Next: next, SignUp: signUp}, err
}

func (o *OIDC) finish(ctx context.Context, state, code, browser string) (session, next, signUp string, err error) {
	if state == "" || code == "" || browser == "" {
		return "", "", "", ErrOIDCFailed
	}
	// Deleting is how the state is read, so it works exactly once.
	var browserHash, verifier, nonce string
	err = o.svc.pool.QueryRow(ctx, `DELETE FROM toolrack.oidc_states WHERE state_hash = $1 AND expires_at > $2
		RETURNING browser_hash, verifier, nonce, next`, digest(state), o.svc.clock.Now()).
		Scan(&browserHash, &verifier, &nonce, &next)
	if errors.Is(err, pgx.ErrNoRows) {
		o.svc.log.Warn("OIDC sign-in refused: unknown, used, or expired state")
		return "", "", "", ErrOIDCFailed
	}
	if err != nil {
		return "", "", "", err
	}
	if subtle.ConstantTimeCompare([]byte(browserHash), []byte(digest(browser))) != 1 {
		o.svc.log.Warn("OIDC sign-in refused: finished by another browser than started it")
		return "", "", "", ErrOIDCFailed
	}

	p, idVerifier, err := o.discover(ctx)
	if err != nil {
		return "", "", "", err
	}
	ctx, cancel := context.WithTimeout(oidc.ClientContext(ctx, o.http), oidcTimeout)
	defer cancel()
	token, err := o.config(p).Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		o.svc.log.Warn("OIDC sign-in refused: the code exchange failed", "error", err)
		return "", "", "", ErrOIDCFailed
	}
	raw, _ := token.Extra("id_token").(string)
	if raw == "" {
		o.svc.log.Warn("OIDC sign-in refused: the provider sent no ID token")
		return "", "", "", ErrOIDCFailed
	}
	idToken, err := idVerifier.Verify(ctx, raw)
	if err != nil {
		o.svc.log.Warn("OIDC sign-in refused: the ID token does not verify", "error", err)
		return "", "", "", ErrOIDCFailed
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(nonce)) != 1 {
		o.svc.log.Warn("OIDC sign-in refused: the ID token's nonce is not the one sent")
		return "", "", "", ErrOIDCFailed
	}
	var all map[string]any
	if err := idToken.Claims(&all); err != nil || idToken.Subject == "" {
		o.svc.log.Warn("OIDC sign-in refused: the ID token's claims cannot be read")
		return "", "", "", ErrOIDCFailed
	}
	text := func(name string) string { s, _ := all[name].(string); return s }
	c := claims{
		Subject:  idToken.Subject,
		Username: text("preferred_username"),
		Name:     text("name"),
		Email:    text("email"),
		Roles:    rolesAt(all, o.opts.RolesClaim),
	}

	if o.opts.RequiredRole != "" && !slices.Contains(c.Roles, o.opts.RequiredRole) {
		o.svc.log.Warn("OIDC sign-in refused: the required role is missing", "subject", c.Subject)
		return "", "", "", ErrOIDCNotAllowed
	}
	admin := o.opts.AdminRole != "" && slices.Contains(c.Roles, o.opts.AdminRole)
	next = SafeNext(next)
	userID, err := o.svc.oidcUser(ctx, idToken.Issuer, c, admin)
	if errors.Is(err, errNoIdentity) {
		signUp, err = o.svc.keepSignUp(ctx, idToken.Issuer, c, admin, next)
		return "", next, signUp, err
	}
	if err != nil {
		return "", "", "", err
	}
	session, err = o.svc.OpenSession(ctx, userID, MethodOIDC)
	if err != nil {
		return "", "", "", err
	}
	return session, next, "", nil
}

// rolesAt returns the strings at a claim that holds a list. A dot in path
// reaches into an object.
func rolesAt(all map[string]any, path string) []string {
	var at any = all
	for _, key := range strings.Split(path, ".") {
		obj, ok := at.(map[string]any)
		if !ok {
			return nil
		}
		at = obj[key]
	}
	list, _ := at.([]any)
	var roles []string
	for _, v := range list {
		if s, ok := v.(string); ok {
			roles = append(roles, s)
		}
	}
	return roles
}

// errNoIdentity means the provider's account is linked to no user yet.
var errNoIdentity = errors.New("auth: no user is linked to this provider account")

// oidcUser returns the id of the user linked to a provider account, with
// what the provider says of them now. It refuses a disabled user, and
// answers errNoIdentity for a person seen for the first time. admin is
// whether the provider makes them an administrator now.
func (s *Service) oidcUser(ctx context.Context, issuer string, c claims, admin bool) (int64, error) {
	var userID int64
	now := s.clock.Now()
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var disabled *time.Time
		err := tx.QueryRow(ctx, `SELECT u.id, u.disabled_at FROM toolrack.identities i JOIN toolrack.users u ON u.id = i.user_id
			WHERE i.issuer = $1 AND i.subject = $2 FOR UPDATE OF u`, issuer, c.Subject).Scan(&userID, &disabled)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return errNoIdentity
		case err != nil:
			return err
		case disabled != nil:
			return ErrOIDCNotAllowed
		}
		if _, err := tx.Exec(ctx, `UPDATE toolrack.identities SET last_login_at = $3 WHERE issuer = $1 AND subject = $2`,
			issuer, c.Subject, now); err != nil {
			return err
		}
		return said(ctx, tx, userID, admin, c.Name, c.Email)
	})
	return userID, err
}

// said records what the provider says of a user now. Its word on the
// administrator role replaces its last one, except where taking it away
// would leave no administrator.
func said(ctx context.Context, tx pgx.Tx, userID int64, admin bool, name, email string) error {
	_, err := tx.Exec(ctx, `UPDATE toolrack.users u SET
			oidc_admin = $2 OR (u.oidc_admin AND NOT u.is_admin AND NOT `+otherAdminExists+`),
			display_name = CASE WHEN $3 <> '' THEN $3 ELSE u.display_name END,
			email = CASE WHEN $4 <> '' THEN $4 ELSE u.email END,
			updated_at = now()
		WHERE u.id = $1`, userID, admin, strings.TrimSpace(name), strings.TrimSpace(email))
	return err
}

// keepSignUp keeps a person seen for the first time until they choose a
// username, and returns the value their browser holds meanwhile.
func (s *Service) keepSignUp(ctx context.Context, issuer string, c claims, admin bool, next string) (string, error) {
	secret, err := newSecret(32)
	if err != nil {
		return "", err
	}
	now := s.clock.Now()
	if _, err := s.pool.Exec(ctx, `DELETE FROM toolrack.oidc_signups WHERE expires_at < $1`, now); err != nil {
		return "", err
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO toolrack.oidc_signups
			(secret_hash, issuer, subject, username, display_name, email, admin, next, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		digest(secret), issuer, c.Subject, c.Username, strings.TrimSpace(c.Name), strings.TrimSpace(c.Email), admin, next,
		now, now.Add(oidcSignUpLifetime))
	return secret, err
}

// SignUp returns the username to start from for a person who is choosing
// one: the provider's, made to fit the rule, or none. signUp is the value
// Finish gave their browser.
func (o *OIDC) SignUp(ctx context.Context, signUp string) (suggested string, err error) {
	if signUp == "" {
		return "", ErrOIDCFailed
	}
	var provided string
	err = o.svc.pool.QueryRow(ctx, `SELECT username FROM toolrack.oidc_signups WHERE secret_hash = $1 AND expires_at > $2`,
		digest(signUp), o.svc.clock.Now()).Scan(&provided)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrOIDCFailed
	}
	return usernameFrom(provided), err
}

// Choose makes the user a person seen for the first time asked to be, with
// their namespace, links it to their account at the provider, and signs
// them in. A username that does not fit the rule, or that a user or a
// namespace already has, is refused, and they may choose again.
func (o *OIDC) Choose(ctx context.Context, signUp, username string) (session, next string, err error) {
	if signUp == "" {
		return "", "", ErrOIDCFailed
	}
	username, ok := NormalizeUsername(username)
	if !ok {
		return "", "", ErrInvalidUsername
	}
	s := o.svc
	now := s.clock.Now()
	var userID int64
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var issuer, subject, name, email string
		var admin bool
		err := tx.QueryRow(ctx, `SELECT issuer, subject, display_name, email, admin, next FROM toolrack.oidc_signups
			WHERE secret_hash = $1 AND expires_at > $2 FOR UPDATE`, digest(signUp), now).
			Scan(&issuer, &subject, &name, &email, &admin, &next)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrOIDCFailed
		}
		if err != nil {
			return err
		}
		// A name a namespace holds is taken too: names are one pool.
		err = tx.QueryRow(ctx, `INSERT INTO toolrack.users (username, display_name, email)
			SELECT $1, $2, $3 WHERE NOT EXISTS (SELECT 1 FROM toolrack.namespaces WHERE name = $1)
			ON CONFLICT (username) DO NOTHING RETURNING id`, username, name, email).Scan(&userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUsernameTaken
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, insertNamespace, username, userID); err != nil {
			return err
		}
		// The link is unique: a person who chose in another window already
		// is refused here, and signs in again as who they then became.
		tag, err := tx.Exec(ctx, `INSERT INTO toolrack.identities (user_id, issuer, subject, created_at, last_login_at)
			VALUES ($1, $2, $3, $4, $4) ON CONFLICT (issuer, subject) DO NOTHING`, userID, issuer, subject, now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrOIDCFailed
		}
		if _, err := tx.Exec(ctx, `DELETE FROM toolrack.oidc_signups WHERE secret_hash = $1`, digest(signUp)); err != nil {
			return err
		}
		return said(ctx, tx, userID, admin, name, email)
	})
	if err != nil {
		return "", "", err
	}
	s.log.Info("created a user at their first sign-in through the provider", "user_id", userID)
	session, err = s.OpenSession(ctx, userID, MethodOIDC)
	if err != nil {
		return "", "", err
	}
	return session, SafeNext(next), nil
}

// usernameFrom turns a provider's username into one that fits toolrack's
// rule, to start from: characters outside the rule become hyphens. It is
// empty when nothing of the provider's name is left.
func usernameFrom(provided string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(provided)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	name := strings.Trim(b.String(), "._-")
	if len(name) > 63 {
		name = name[:63]
	}
	if name, ok := NormalizeUsername(name); ok {
		return name
	}
	return ""
}

// LogoutURL returns the provider's address for ending its own session, set
// to come back to toolrack's sign-in page. It is "" when the provider has
// none or cannot be reached.
func (o *OIDC) LogoutURL(ctx context.Context) string {
	if _, _, err := o.discover(ctx); err != nil {
		return ""
	}
	o.mu.Lock()
	logout := o.logout
	o.mu.Unlock()
	u, err := url.Parse(logout)
	if err != nil || u.Host == "" {
		return ""
	}
	q := u.Query()
	q.Set("client_id", o.opts.ClientID)
	q.Set("post_logout_redirect_uri", o.opts.BaseURL+LoginPath)
	u.RawQuery = q.Encode()
	return u.String()
}
