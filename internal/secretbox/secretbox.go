// Package secretbox seals the credentials toolrackd keeps for other
// systems, such as the token a connection sends to its MCP server.
//
// A value is sealed with AES-256-GCM under a key from the configuration.
// Each sealed value is bound to the row it belongs to, so one copied to
// another row does not open. Nothing in toolrackd returns an opened value to
// a person or an agent: it goes only to the system it is a credential for.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
)

// KeySize is the length of a key in bytes.
const KeySize = 32

var (
	// ErrNoKey means no key is configured, so nothing can be sealed or opened.
	ErrNoKey = errors.New("secretbox: no key is configured")
	// ErrUnknownKey means a value was sealed with a key this box does not hold.
	ErrUnknownKey = errors.New("secretbox: sealed with a key that is not configured")
	// ErrOpen means a sealed value is damaged, or belongs to another row.
	ErrOpen = errors.New("secretbox: the sealed value does not open")
)

type key struct {
	id   string
	aead cipher.AEAD
}

// Box seals with its current key and opens with that key or an older one.
// The zero Box holds no key: it seals and opens nothing.
type Box struct {
	current *key
	old     *key
}

// ParseKey decodes a key as it is written in the configuration: 32 bytes in
// base64, standard or URL-safe, with or without padding.
func ParseKey(text string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if raw, err := enc.DecodeString(text); err == nil && len(raw) == KeySize {
			return raw, nil
		}
	}
	return nil, fmt.Errorf("secretbox: a key is %d random bytes in base64, such as the output of `openssl rand -base64 %d`", KeySize, KeySize)
}

// New returns a Box that seals with current. old, when not empty, is a
// previous key that values may still be sealed with. An empty current gives
// a Box without a key.
func New(current, old []byte) (*Box, error) {
	b := &Box{}
	var err error
	if len(current) > 0 {
		if b.current, err = newKey(current); err != nil {
			return nil, err
		}
	}
	if len(old) > 0 {
		if b.old, err = newKey(old); err != nil {
			return nil, err
		}
	}
	return b, nil
}

func newKey(raw []byte) (*key, error) {
	if len(raw) != KeySize {
		return nil, fmt.Errorf("secretbox: a key is %d bytes, not %d", KeySize, len(raw))
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// The id says which key sealed a value. It is a hash of the key under a
	// label, so it tells nothing about the key.
	sum := sha256.Sum256(append([]byte("toolrack key id\x00"), raw...))
	return &key{id: hex.EncodeToString(sum[:6]), aead: aead}, nil
}

// HasKey reports whether the box can seal.
func (b *Box) HasKey() bool { return b != nil && b.current != nil }

// KeyID identifies the key Seal uses. It is empty without a key.
func (b *Box) KeyID() string {
	if !b.HasKey() {
		return ""
	}
	return b.current.id
}

// Seal encrypts plain for the row that binding names. It returns the sealed
// value and the id of the key that sealed it; store both.
func (b *Box) Seal(plain, binding string) (sealed []byte, keyID string, err error) {
	if !b.HasKey() {
		return nil, "", ErrNoKey
	}
	nonce := make([]byte, b.current.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, "", err
	}
	return b.current.aead.Seal(nonce, nonce, []byte(plain), []byte(binding)), b.current.id, nil
}

// Open decrypts a value sealed for the row that binding names, with the key
// that keyID identifies.
func (b *Box) Open(sealed []byte, keyID, binding string) (string, error) {
	if b == nil || (b.current == nil && b.old == nil) {
		return "", ErrNoKey
	}
	var k *key
	switch {
	case b.current != nil && b.current.id == keyID:
		k = b.current
	case b.old != nil && b.old.id == keyID:
		k = b.old
	default:
		return "", ErrUnknownKey
	}
	n := k.aead.NonceSize()
	if len(sealed) < n {
		return "", ErrOpen
	}
	plain, err := k.aead.Open(nil, sealed[:n], sealed[n:], []byte(binding))
	if err != nil {
		return "", ErrOpen
	}
	return string(plain), nil
}
