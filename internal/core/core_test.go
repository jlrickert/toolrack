package core_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/gateway"
)

// A person is shown an error only when it was written for them. Anything
// else, a database's own text included, stays in the log.
func TestOnlyErrorsWrittenForAPersonAreShown(t *testing.T) {
	require.Equal(t, "Too short.", core.UserText(auth.UserError("Too short.")))
	require.Equal(t, "Too short.", core.UserText(fmt.Errorf("saving: %w", gateway.UserError("Too short."))))
	require.Equal(t, "Too short.", core.UserText(&auth.PasswordError{Reason: "Too short."}))
	require.Empty(t, core.UserText(nil))
	require.Empty(t, core.UserText(errors.New(`pq: relation "users" does not exist`)))
	require.Empty(t, core.UserText(core.ErrRefused))
	require.Empty(t, core.UserText(core.ErrNotFound))
}
