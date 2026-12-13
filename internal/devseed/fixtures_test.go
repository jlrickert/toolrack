package devseed_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/devseed"
)

// Rule: the fixture seeded is the one named, or else the one seeded last,
// or else solo; and it is remembered for the next time.
func TestAFixtureIsRemembered(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "fixture")

	f, err := devseed.Choose("", path)
	require.NoError(t, err)
	require.Equal(t, devseed.Solo, f.Name, "a new stack is solo")

	f, err = devseed.Choose("team", path)
	require.NoError(t, err)
	require.Equal(t, "team", f.Name)

	f, err = devseed.Choose("", path)
	require.NoError(t, err)
	require.Equal(t, "team", f.Name, "naming none seeds the last again")

	had, err := os.ReadFile(path) //nolint:gosec // a file this test wrote
	require.NoError(t, err)
	require.Equal(t, "team\n", string(had))
}

// Rule: a fixture that is not there is refused with the names of those
// that are, and nothing is remembered.
func TestAnUnknownFixtureNamesTheKnownOnes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture")
	_, err := devseed.Choose("teams", path)
	require.ErrorContains(t, err, "full, public, solo, team")
	require.NoFileExists(t, path)
}

// Rule: full is team and public together.
func TestTheFullFixtureIsTeamAndPublic(t *testing.T) {
	full, err := devseed.Named("full")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"pat", "sam", "lee", "kim"}, full.People)
	require.True(t, full.Sharing)
	require.True(t, full.Publishing)
	require.Len(t, full.Shared, 1)
	require.Len(t, full.Publish, 3)
	require.Len(t, full.Own["pat"], 1, "pat's calendar is not made twice")
}
