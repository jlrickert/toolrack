package cli

import (
	"bufio"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadLine(t *testing.T) {
	long := strings.Repeat("x", 100)
	// The reader's buffer is smaller than a line, as an agent's message may be.
	r := bufio.NewReaderSize(strings.NewReader("  one \r\n\n"+long+"\ntwo\n"+strings.Repeat("y", 8)+"\nlast"), 16)

	type read struct {
		line    string
		tooLong bool
	}
	var got []read
	for {
		line, tooLong, err := readLine(r, 8)
		if err != nil {
			require.ErrorIs(t, err, io.EOF)
			break
		}
		got = append(got, read{string(line), tooLong})
	}
	require.Equal(t, []read{
		{"one", false},
		{"", false},
		{"", true}, // read to its end, and the next line is whole
		{"two", false},
		{"yyyyyyyy", false}, // exactly the limit
		{"last", false},     // no line end before the input's
	}, got)
}
