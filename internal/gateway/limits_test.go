package gateway

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// A limit that is also written out in words or in SQL says the same number
// there.
func TestLimitsAreSaidOnce(t *testing.T) {
	require.Contains(t, string(ErrArguments), fmt.Sprintf("at most %d MiB", MaxArguments>>20))
	require.Contains(t, sqlOffered, fmt.Sprintf("<= %d", maxToolName))
}
