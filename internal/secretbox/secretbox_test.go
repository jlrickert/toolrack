package secretbox_test

import (
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/secretbox"
)

func newKey(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, secretbox.KeySize)
	_, err := rand.Read(k)
	require.NoError(t, err)
	return k
}

func TestSealedValueOpensOnlyForItsRow(t *testing.T) {
	box, err := secretbox.New(newKey(t), nil)
	require.NoError(t, err)

	sealed, id, err := box.Seal("upstream credential", "connection:7:user:3")
	require.NoError(t, err)
	require.Equal(t, box.KeyID(), id)
	require.NotContains(t, string(sealed), "upstream credential")

	plain, err := box.Open(sealed, id, "connection:7:user:3")
	require.NoError(t, err)
	require.Equal(t, "upstream credential", plain)

	// Copied to another row, it does not open.
	_, err = box.Open(sealed, id, "connection:8:user:3")
	require.ErrorIs(t, err, secretbox.ErrOpen)

	// Neither does a damaged one.
	sealed[len(sealed)-1] ^= 1
	_, err = box.Open(sealed, id, "connection:7:user:3")
	require.ErrorIs(t, err, secretbox.ErrOpen)
	_, err = box.Open([]byte("short"), id, "connection:7:user:3")
	require.ErrorIs(t, err, secretbox.ErrOpen)
}

func TestSealingTwiceGivesDifferentValues(t *testing.T) {
	box, err := secretbox.New(newKey(t), nil)
	require.NoError(t, err)
	a, _, err := box.Seal("same", "row")
	require.NoError(t, err)
	b, _, err := box.Seal("same", "row")
	require.NoError(t, err)
	require.NotEqual(t, a, b)
}

func TestAnOldKeyStillOpens(t *testing.T) {
	first, second := newKey(t), newKey(t)
	before, err := secretbox.New(first, nil)
	require.NoError(t, err)
	sealed, id, err := before.Seal("kept", "row")
	require.NoError(t, err)

	// The new key seals; the old one still opens what it sealed.
	during, err := secretbox.New(second, first)
	require.NoError(t, err)
	require.NotEqual(t, id, during.KeyID())
	plain, err := during.Open(sealed, id, "row")
	require.NoError(t, err)
	require.Equal(t, "kept", plain)

	// Once the old key is gone, so is what only it sealed.
	after, err := secretbox.New(second, nil)
	require.NoError(t, err)
	_, err = after.Open(sealed, id, "row")
	require.ErrorIs(t, err, secretbox.ErrUnknownKey)
}

func TestWithoutAKey(t *testing.T) {
	box, err := secretbox.New(nil, nil)
	require.NoError(t, err)
	require.False(t, box.HasKey())
	require.Empty(t, box.KeyID())
	_, _, err = box.Seal("x", "row")
	require.ErrorIs(t, err, secretbox.ErrNoKey)
	_, err = box.Open([]byte("anything"), "id", "row")
	require.ErrorIs(t, err, secretbox.ErrNoKey)

	var none *secretbox.Box
	require.False(t, none.HasKey())
}

func TestParseKey(t *testing.T) {
	raw := newKey(t)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		got, err := secretbox.ParseKey(enc.EncodeToString(raw))
		require.NoError(t, err)
		require.Equal(t, raw, got)
	}
	for _, bad := range []string{"", "not base64!", base64.StdEncoding.EncodeToString(raw[:16])} {
		_, err := secretbox.ParseKey(bad)
		require.ErrorContains(t, err, "openssl rand", "%q", bad)
	}
	_, err := secretbox.New(raw[:8], nil)
	require.Error(t, err)
}
