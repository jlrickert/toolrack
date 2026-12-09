package auth

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// Password hashing takes a slot, so only so many run at once. A caller
// waits for one, and gives up when its request does.
func TestHashingWaitsForASlot(t *testing.T) {
	s, err := New(nil, Options{Hash: HashParams{Memory: 64, Time: 1, Threads: 1}})
	require.NoError(t, err)
	hash, err := s.hashNew(t.Context(), "correct horse battery")
	require.NoError(t, err)

	for range cap(s.hashSlots) {
		s.hashSlots <- struct{}{}
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = s.hashNew(gone, "correct horse battery")
	require.ErrorIs(t, err, context.Canceled)
	_, _, err = s.verify(gone, hash, "correct horse battery")
	require.ErrorIs(t, err, context.Canceled)

	<-s.hashSlots
	ok, stale, err := s.verify(t.Context(), hash, "correct horse battery")
	require.NoError(t, err)
	require.True(t, ok)
	require.False(t, stale)
	require.Len(t, s.hashSlots, cap(s.hashSlots)-1, "the slot is given back")
}
