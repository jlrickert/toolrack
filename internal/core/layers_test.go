package core_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// An adapter decides nothing, so it has no business with an engine: the
// web pages, the API and the HTTP sign-in handling reach accounts and the
// gateway only through the core. A workflow or a rule that an adapter could
// reach around the core would hold for one door and not the others.
func TestNoAdapterReachesAnEngine(t *testing.T) {
	const module = "github.com/jlrickert/toolrack/internal/"
	engines := []string{module + "auth", module + "gateway"}
	for _, adapter := range []string{"ui", "api", "httpauth"} {
		dir := filepath.Join("..", adapter)
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		checked := 0
		for _, e := range entries {
			// Tests set a scene up through an engine; what is shipped does not.
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, parser.ImportsOnly)
			require.NoError(t, err)
			checked++
			for _, imp := range file.Imports {
				path, err := strconv.Unquote(imp.Path.Value)
				require.NoError(t, err)
				for _, engine := range engines {
					require.Falsef(t, path == engine || strings.HasPrefix(path, engine+"/"),
						"internal/%s/%s imports %s: an adapter calls the core, never an engine", adapter, e.Name(), path)
				}
			}
		}
		require.NotZero(t, checked, "no Go files found in internal/%s", adapter)
	}
}
