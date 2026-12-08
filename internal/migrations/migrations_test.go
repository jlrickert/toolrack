package migrations_test

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/migrations"
)

func TestExtensionNames(t *testing.T) {
	for _, name := range []string{"billing", "a1", "two_words"} {
		require.True(t, migrations.ValidName(name), name)
	}
	// The name is spliced into a table identifier, so anything else is refused.
	for _, name := range []string{"", "core", "Upper", "1st", "has-dash", "has space", `x"; DROP TABLE y; --`, "a.b"} {
		require.False(t, migrations.ValidName(name), name)
		_, err := migrations.Extension(name, fstest.MapFS{})
		require.Error(t, err, name)
	}

	set, err := migrations.Extension("billing", fstest.MapFS{})
	require.NoError(t, err)
	require.Equal(t, "toolrack.goose_db_version_billing", set.VersionTable)
}
