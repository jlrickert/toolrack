package ui

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// marks returns a diff as one string of its marks, and checks that the
// lines it keeps and adds are the new text and those it keeps and removes
// the old.
func marks(t *testing.T, before, after []string) string {
	t.Helper()
	var out strings.Builder
	var was, is []string
	for _, l := range diffLines(before, after) {
		out.WriteString(l.Mark)
		switch l.Class {
		case "del":
			require.Equal(t, strconv.Itoa(len(was)+1), l.Old)
			require.Empty(t, l.New)
			was = append(was, l.Text)
		case "add":
			require.Equal(t, strconv.Itoa(len(is)+1), l.New)
			require.Empty(t, l.Old)
			is = append(is, l.Text)
		default:
			require.Empty(t, l.Class)
			was, is = append(was, l.Text), append(is, l.Text)
		}
	}
	require.Equal(t, before, was)
	require.Equal(t, after, is)
	return out.String()
}

func TestDiffLines(t *testing.T) {
	lines := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(s, "")
	}
	for _, c := range []struct{ before, after, want string }{
		{"", "", ""},
		{"abc", "abc", "   "},
		{"", "ab", "++"},
		{"ab", "", "--"},
		{"abc", "axc", " -+ "},
		{"abc", "abcd", "   +"},
		{"abcd", "bcd", "-   "},
		{"abc", "xyz", "---+++"},
		{"abcabc", "abc", "   ---"},
	} {
		require.Equal(t, c.want, marks(t, lines(c.before), lines(c.after)), "%q to %q", c.before, c.after)
	}
}

func TestDiffOfLongTextsIsEverythingOutAndIn(t *testing.T) {
	long := make([]string, maxDiffLines+1)
	for i := range long {
		long[i] = "same"
	}
	// Past the bound the lines are not compared, even where they are equal.
	got := marks(t, long, long)
	require.Equal(t, strings.Repeat("-", len(long))+strings.Repeat("+", len(long)), got)
	// At the bound they still are.
	require.Equal(t, strings.Repeat(" ", maxDiffLines), marks(t, long[1:], long[1:]))
}

func TestDefinitionText(t *testing.T) {
	require.Equal(t, []string{
		"Title: Echo", "",
		"Returns what it is given.", "Second line.",
		"", "Arguments:",
		"{", `  "type": "object"`, "}",
	}, definitionText("Echo", "Returns what it is given.\nSecond line.\n", json.RawMessage(`{"type":"object"}`)))

	// No title, and a schema that is not JSON, which is shown as it came.
	require.Equal(t, []string{"Does a thing.", "", "Arguments:", "{not json"},
		definitionText("", "Does a thing.", json.RawMessage(`{not json`)))
}
