package update

import (
	"crypto/ed25519"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

//go:embed release.pub
var embeddedKey string

// ErrNoKey means this build carries no release key, so it cannot tell a
// genuine release from a forged one.
var ErrNoKey = errors.New("this build has no release signing key")

// EmbeddedKey returns the release key compiled into this build, or ErrNoKey.
func EmbeddedKey() (ed25519.PublicKey, error) { return ParsePublicKey(embeddedKey) }

// ParsePublicKey reads a public key file: one base64 line, with blank lines
// and lines starting with # ignored. A file with no key returns ErrNoKey.
func ParsePublicKey(text string) (ed25519.PublicKey, error) {
	var encoded string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if encoded != "" {
			return nil, errors.New("release key file holds more than one key")
		}
		encoded = line
	}
	if encoded == "" {
		return nil, ErrNoKey
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("release key is not a base64 Ed25519 public key")
	}
	return ed25519.PublicKey(raw), nil
}

// GenerateKey returns a new key pair, both halves in base64. The private
// half is the 32-byte seed.
func GenerateKey() (public, private string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(pub), base64.StdEncoding.EncodeToString(priv.Seed()), nil
}

// parsePrivateKey reads the private half GenerateKey returned.
func parsePrivateKey(encoded string) (ed25519.PrivateKey, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil || len(seed) != ed25519.SeedSize {
		// Say nothing about the value itself.
		return nil, errors.New("signing key is not a base64 Ed25519 seed")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// Sign returns the base64 signature of data under the private key
// GenerateKey returned, and the matching public key.
func Sign(private string, data []byte) (signature string, public ed25519.PublicKey, err error) {
	key, err := parsePrivateKey(private)
	if err != nil {
		return "", nil, err
	}
	pub, ok := key.Public().(ed25519.PublicKey)
	if !ok {
		return "", nil, errors.New("signing key has no Ed25519 public half")
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(key, data)) + "\n", pub, nil
}

// Verify checks a base64 signature of data against key.
func Verify(key ed25519.PublicKey, data []byte, signature string) error {
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signature))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("the release signature is malformed")
	}
	if !ed25519.Verify(key, data, sig) {
		return fmt.Errorf("the release signature does not match: the release was not signed with this build's release key")
	}
	return nil
}
