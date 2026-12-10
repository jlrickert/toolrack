package ui

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFetchPage(t *testing.T) {
	rows := []int{1, 2, 3, 4, 5}
	calls := 0
	find := func(limit, offset int) ([]int, int, error) {
		calls++
		if offset >= len(rows) {
			return nil, len(rows), nil
		}
		return rows[offset:min(offset+limit, len(rows))], len(rows), nil
	}

	got, page, total, err := fetchPage(2, 2, find)
	require.NoError(t, err)
	require.Equal(t, []int{3, 4}, got)
	require.Equal(t, 2, page)
	require.Equal(t, 5, total)
	require.Equal(t, 1, calls)

	// A page past the end is the last page, read again.
	got, page, _, err = fetchPage(9, 2, find)
	require.NoError(t, err)
	require.Equal(t, []int{5}, got)
	require.Equal(t, 3, page)
	require.Equal(t, 3, calls)

	// An empty list has one page, and is not read twice.
	calls = 0
	rows = nil
	got, page, total, err = fetchPage(1, 2, find)
	require.NoError(t, err)
	require.Empty(t, got)
	require.Equal(t, 1, page)
	require.Zero(t, total)
	require.Equal(t, 1, calls)

	broken := errors.New("no database")
	_, _, _, err = fetchPage(1, 2, func(int, int) ([]int, int, error) { return nil, 0, broken })
	require.ErrorIs(t, err, broken)
}
