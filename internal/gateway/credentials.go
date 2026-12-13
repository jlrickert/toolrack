package gateway

import (
	"context"
	"fmt"
	"net/netip"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/jlrickert/toolrack/internal/netguard"
	"github.com/jlrickert/toolrack/internal/secretbox"
)

// Credential is how a connection signs in to its server. The zero value
// means the server needs no credential.
type Credential struct {
	// Kind is AuthNone, AuthBearer, or AuthHeader.
	Kind string
	// Header is the header the value goes in, when Kind is AuthHeader.
	Header string
	// Value is the secret. It is sealed before it is stored, and nothing
	// returns it.
	Value string
}

var headerName = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// reservedHeaders are headers a credential may not be sent in, because
// toolrackd or the protocol sets them.
var reservedHeaders = map[string]bool{
	"host": true, "content-length": true, "content-type": true, "transfer-encoding": true,
	"connection": true, "accept": true, "mcp-session-id": true, "mcp-protocol-version": true,
	"last-event-id": true, "upgrade": true, "te": true, "trailer": true,
}

// check reports whether the credential is well-formed, and returns it as it
// is stored: the kind named, the header trimmed, or empty where the kind
// has none.
func (c Credential) check() (Credential, error) {
	if c == (Credential{}) {
		c.Kind = AuthNone
	}
	if len(c.Value) > maxCredentialLen {
		return Credential{}, UserError("The credential is too long.")
	}
	if strings.ContainsAny(c.Value, "\r\n") {
		return Credential{}, UserError("The credential must be a single line.")
	}
	switch c.Kind {
	case AuthNone:
		if c.Value != "" {
			return Credential{}, UserError("Choose how the credential is sent, or leave it empty.")
		}
		return Credential{Kind: AuthNone}, nil
	case AuthBearer:
		if c.Value == "" {
			return Credential{}, UserError("Enter the token to send.")
		}
		return Credential{Kind: AuthBearer, Value: c.Value}, nil
	case AuthHeader:
		header := strings.TrimSpace(c.Header)
		if !headerName.MatchString(header) || reservedHeaders[strings.ToLower(header)] {
			return Credential{}, UserError("Enter the name of the header the credential goes in, such as X-Api-Key.")
		}
		if c.Value == "" {
			return Credential{}, UserError("Enter the value to send in the header.")
		}
		return Credential{Kind: AuthHeader, Header: header, Value: c.Value}, nil
	}
	return Credential{}, UserError("Choose how the credential is sent.")
}

const errPlainCredential = UserError("A credential is sent only over https. Use an https address, or leave the credential out.")

// checkCredential reports whether c can be stored for a connection to
// address, and returns it as it is stored.
func (s *Service) checkCredential(c Credential, address string) (Credential, error) {
	c, err := c.check()
	if err != nil || c.Value == "" {
		return c, err
	}
	if !s.mayCarryCredential(address) {
		return Credential{}, errPlainCredential
	}
	if !s.box.HasKey() {
		return Credential{}, ErrNoKey
	}
	return c, nil
}

// mayCarryCredential reports whether a credential may be sent to address:
// over https, or over http to a literal address the administrator allowed,
// which is how a server on the same machine or network is reached.
func (s *Service) mayCarryCredential(address string) bool {
	u, err := netguard.CheckURL(address)
	if err != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	host := u.Hostname()
	if host == "localhost" {
		host = "127.0.0.1"
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && s.guard.Listed(addr)
}

// binding names the row a sealed credential belongs to: the connection and
// the namespace that owns it.
func binding(nsID, connectionID int64) string {
	return fmt.Sprintf("connection:%d:namespace:%d", connectionID, nsID)
}

// CanStoreCredentials reports whether the server has a key to seal a
// credential with.
func (s *Service) CanStoreCredentials() bool { return s.box.HasKey() }

// SetCredential replaces how a connection signs in to its server. The zero
// Credential removes the stored one.
func (s *Service) SetCredential(ctx context.Context, nsID, connectionID int64, cred Credential) error {
	c, err := s.Connection(ctx, nsID, connectionID)
	if err != nil {
		return err
	}
	if c.Kind == KindRelay {
		return UserError("A relay connection has no credential: what its server needs is set on the machine the relay runs on.")
	}
	if c.Kind == KindHosted {
		return UserError("This connection has no credential here: it is set up on its own page.")
	}
	if c.Shared() {
		return errPublishers
	}
	if cred, err = s.checkCredential(cred, c.Address); err != nil {
		return err
	}
	var sealed []byte
	var keyID string
	if cred.Value != "" {
		if sealed, keyID, err = s.box.Seal(cred.Value, binding(nsID, connectionID)); err != nil {
			return fmt.Errorf("gateway: seal the credential of connection %d: %w", connectionID, err)
		}
	}
	tag, err := s.pool.Exec(ctx, `UPDATE toolrack.connections c
		SET auth_kind = $3, auth_header = $4, credential = $5, key_id = $6
		WHERE `+canUse+` AND c.id = $2`, nsID, connectionID, cred.Kind, cred.Header, sealed, keyID)
	if err != nil {
		return fmt.Errorf("gateway: set the credential of connection %d: %w", connectionID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	// The open session signed in the old way.
	s.drop(connectionID)
	return nil
}

// Resealed says what Reseal did.
type Resealed struct {
	// Changed is how many credentials are now sealed with the current key.
	Changed int
	// Unreadable is how many did not open with any key the server has, and
	// were left as they were. Their owners have to enter them again.
	Unreadable int
}

// Reseal seals again, with the current key, every credential an older key
// sealed. One that does not open is counted and left; it does not stop the
// rest.
func (s *Service) Reseal(ctx context.Context) (Resealed, error) {
	var done Resealed
	if !s.box.HasKey() {
		return done, secretbox.ErrNoKey
	}
	type sealedRow struct {
		id, nsID int64
		sealed   []byte
		keyID    string
	}
	rows, err := s.pool.Query(ctx, `SELECT id, namespace_id, credential, key_id FROM toolrack.connections
		WHERE credential IS NOT NULL AND key_id <> $1 ORDER BY id`, s.box.KeyID())
	if err != nil {
		return done, fmt.Errorf("gateway: read sealed credentials: %w", err)
	}
	old, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (sealedRow, error) {
		var r sealedRow
		return r, row.Scan(&r.id, &r.nsID, &r.sealed, &r.keyID)
	})
	if err != nil {
		return done, fmt.Errorf("gateway: read sealed credentials: %w", err)
	}
	for _, r := range old {
		plain, err := s.box.Open(r.sealed, r.keyID, binding(r.nsID, r.id))
		if err != nil {
			s.log.Warn("gateway: a stored credential did not open", "connection", r.id, "error", err)
			done.Unreadable++
			continue
		}
		sealed, keyID, err := s.box.Seal(plain, binding(r.nsID, r.id))
		if err != nil {
			return done, fmt.Errorf("gateway: seal the credential of connection %d: %w", r.id, err)
		}
		// Only if nobody replaced the credential meanwhile.
		tag, err := s.pool.Exec(ctx, `UPDATE toolrack.connections SET credential = $2, key_id = $3
			WHERE id = $1 AND key_id = $4`, r.id, sealed, keyID, r.keyID)
		if err != nil {
			return done, fmt.Errorf("gateway: store the credential of connection %d: %w", r.id, err)
		}
		done.Changed += int(tag.RowsAffected())
	}
	return done, nil
}
