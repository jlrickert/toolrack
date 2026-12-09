package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// HashParams are the Argon2id cost settings for new password hashes. A hash
// records the settings it was made with, so they can be raised later: an
// older hash keeps verifying and is replaced at the user's next sign-in.
type HashParams struct {
	// Memory is in KiB.
	Memory uint32
	// Time is the number of passes.
	Time uint32
	// Threads is the degree of parallelism.
	Threads uint8
}

// DefaultHashParams follows the OWASP minimum for Argon2id: 19 MiB, two
// passes, one thread.
var DefaultHashParams = HashParams{Memory: 19 * 1024, Time: 2, Threads: 1}

const (
	saltLen = 16
	keyLen  = 32

	// MinPasswordLen and MaxPasswordLen bound a password. The upper bound
	// keeps hashing cost predictable.
	MinPasswordLen = 12
	MaxPasswordLen = 256
)

// hashPassword returns an Argon2id hash in PHC string format:
// $argon2id$v=19$m=…,t=…,p=…$salt$key.
func hashPassword(password string, p HashParams) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, p.Time, p.Memory, p.Threads, keyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.Memory, p.Time, p.Threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

var errBadHash = errors.New("auth: stored password hash is malformed")

// parseHash reads a PHC string made by hashPassword.
func parseHash(encoded string) (p HashParams, salt, key []byte, err error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return p, nil, nil, errBadHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return p, nil, nil, errBadHash
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.Memory, &p.Time, &p.Threads); err != nil {
		return p, nil, nil, errBadHash
	}
	if salt, err = base64.RawStdEncoding.DecodeString(parts[4]); err != nil {
		return p, nil, nil, errBadHash
	}
	if key, err = base64.RawStdEncoding.DecodeString(parts[5]); err != nil || len(key) == 0 {
		return p, nil, nil, errBadHash
	}
	// Refuse settings no hash of ours would carry, so a corrupted row cannot
	// make one sign-in attempt consume unbounded memory or time.
	if p.Memory == 0 || p.Memory > 1<<21 || p.Time == 0 || p.Time > 16 || p.Threads == 0 {
		return p, nil, nil, errBadHash
	}
	return p, salt, key, nil
}

// verifyPassword reports whether password matches the stored hash, and
// whether the hash was made with settings other than want and should be
// replaced.
func verifyPassword(encoded, password string, want HashParams) (ok, stale bool) {
	p, salt, key, err := parseHash(encoded)
	if err != nil {
		return false, false
	}
	got := argon2.IDKey([]byte(password), salt, p.Time, p.Memory, p.Threads, uint32(len(key))) //nolint:gosec // len(key) is a few dozen bytes
	if subtle.ConstantTimeCompare(got, key) != 1 {
		return false, false
	}
	return true, p != want
}

// PasswordError says why a proposed password was refused. Its text is meant
// for the person choosing the password.
type PasswordError struct{ Reason string }

func (e *PasswordError) Error() string { return e.Reason }

// checkPassword applies the password rules.
func checkPassword(username, password string) error {
	switch {
	case len(password) < MinPasswordLen:
		return &PasswordError{fmt.Sprintf("The password must be at least %d characters long.", MinPasswordLen)}
	case len(password) > MaxPasswordLen:
		return &PasswordError{fmt.Sprintf("The password must be at most %d characters long.", MaxPasswordLen)}
	case strings.EqualFold(password, username):
		return &PasswordError{"The password must not be the username."}
	}
	return nil
}
