package core

import (
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"
)

// ErrCursor is a text that is not a place in a list of calls.
var ErrCursor = errors.New("not a place in a list of calls")

// CursorText writes a place in a list of calls as text a door hands out and
// is later given back, in an address or a field. It is empty for no place.
// What the text holds is its reader's business to ignore.
func CursorText(c *CallCursor) string {
	if c == nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte(c.At.UTC().Format(time.RFC3339Nano) + " " + strconv.FormatInt(c.ID, 10)))
}

// ParseCursor reads what CursorText wrote. An empty text is no place, which
// starts a list at its newest call; anything else that CursorText did not
// write is ErrCursor.
func ParseCursor(s string) (*CallCursor, error) {
	if s == "" {
		return nil, nil //nolint:nilnil // no cursor is the first page
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, ErrCursor
	}
	at, id, ok := strings.Cut(string(raw), " ")
	if !ok {
		return nil, ErrCursor
	}
	var c CallCursor
	if c.At, err = time.Parse(time.RFC3339Nano, at); err != nil {
		return nil, ErrCursor
	}
	if c.ID, err = strconv.ParseInt(id, 10, 64); err != nil {
		return nil, ErrCursor
	}
	return &c, nil
}
