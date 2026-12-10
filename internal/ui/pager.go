package ui

import (
	"net/url"
	"strconv"
)

// pager is what the "pager" component renders: which rows a page of a list
// shows, and the addresses of the pages beside it.
type pager struct {
	// From and To are the positions of the first and last row shown, counted
	// from 1. Both are 0 when the list is empty.
	From, To, Total int
	// Prev and Next are empty on the first and the last page.
	Prev, Next string
	// Target is the id of the list. htmx replaces it alone, with the
	// page's part of that name.
	Target string
}

// pageNumber reads a page number from a query value. Anything that is not a
// positive number is the first page.
func pageNumber(value string) int {
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 {
		return 1
	}
	return n
}

// lastPage returns the number of the last page of total rows.
func lastPage(total, perPage int) int {
	if total <= perPage {
		return 1
	}
	return (total + perPage - 1) / perPage
}

// newPager describes page of a list at path. query holds the list's filter;
// its empty values are left out of the addresses.
func newPager(path string, query url.Values, page, perPage, total int) pager {
	address := func(n int) string { return pageURL(path, query, n) }
	p := pager{Total: total}
	if total == 0 {
		return p
	}
	p.From = (page-1)*perPage + 1
	p.To = min(page*perPage, total)
	if page > 1 {
		p.Prev = address(page - 1)
	}
	if page < lastPage(total, perPage) {
		p.Next = address(page + 1)
	}
	return p
}

// pageURL is the address of page n of a list at path. query holds the
// list's filter; its empty values are left out.
func pageURL(path string, query url.Values, n int) string {
	q := url.Values{}
	for name, values := range query {
		if len(values) > 0 && values[0] != "" {
			q.Set(name, values[0])
		}
	}
	if n > 1 {
		q.Set("page", strconv.Itoa(n))
	}
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

// fetchPage reads one page of a list through find, which returns the rows
// at an offset and how many rows there are in all. A page past the end,
// from an old link or a list that shrank, becomes the last one there is. It
// returns the rows, the number of the page they are, and the total.
func fetchPage[T any](page, perPage int, find func(limit, offset int) ([]T, int, error)) ([]T, int, int, error) {
	rows, total, err := find(perPage, (page-1)*perPage)
	if last := lastPage(total, perPage); err == nil && page > last {
		page = last
		rows, total, err = find(perPage, (page-1)*perPage)
	}
	return rows, page, total, err
}
