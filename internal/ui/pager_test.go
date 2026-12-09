package ui

import (
	"errors"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPageNumber(t *testing.T) {
	for value, want := range map[string]int{"": 1, "1": 1, "7": 7, "0": 1, "-3": 1, "two": 1, "2.5": 1, "99999999999999999999": 1} {
		require.Equal(t, want, pageNumber(value), value)
	}
}

func TestLastPage(t *testing.T) {
	for _, c := range []struct{ total, want int }{{0, 1}, {1, 1}, {20, 1}, {21, 2}, {40, 2}, {41, 3}} {
		require.Equal(t, c.want, lastPage(c.total, 20), "%d rows", c.total)
	}
}

func TestPager(t *testing.T) {
	filter := url.Values{"q": {"a b"}, "role": {""}}

	require.Equal(t, pager{}, newPager("/list", filter, 1, 20, 0), "an empty list")
	require.Equal(t, pager{From: 1, To: 7, Total: 7}, newPager("/list", filter, 1, 20, 7), "one page")
	require.Equal(t, pager{From: 1, To: 20, Total: 45, Next: "/list?page=2&q=a+b"}, newPager("/list", filter, 1, 20, 45))
	require.Equal(t, pager{From: 21, To: 40, Total: 45, Prev: "/list?q=a+b", Next: "/list?page=3&q=a+b"}, newPager("/list", filter, 2, 20, 45))
	require.Equal(t, pager{From: 41, To: 45, Total: 45, Prev: "/list?page=2&q=a+b"}, newPager("/list", filter, 3, 20, 45))

	// The first page of an unfiltered list is the list's own address.
	require.Equal(t, "/list", pageURL("/list", nil, 1))
	require.Equal(t, "/list", pageURL("/list", url.Values{"q": {""}}, 0))
	require.Equal(t, "/list?page=2", pageURL("/list", nil, 2))
}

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
