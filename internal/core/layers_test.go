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

// Rule: the core is a library a program other than toolrackd can build. It
// knows nothing of HTTP, reads no environment and no file, and depends on
// nothing that hosts or serves it: only on its engines.
func TestTheCoreCanBeEmbedded(t *testing.T) {
	const module = "github.com/jlrickert/toolrack/"
	allowed := []string{module + "internal/auth", module + "internal/gateway"}
	refused := []string{"net/http", "os", "flag", "io/fs", "html/template"}
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	checked := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), e.Name(), nil, parser.ImportsOnly)
		require.NoError(t, err)
		checked++
		for _, imp := range file.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			require.NoError(t, err)
			for _, r := range refused {
				require.Falsef(t, path == r || strings.HasPrefix(path, r+"/"),
					"internal/core/%s imports %s: the core knows no HTTP, environment or file", e.Name(), path)
			}
			if strings.HasPrefix(path, module) {
				require.Containsf(t, allowed, path, "internal/core/%s imports %s: the core depends only on its engines", e.Name(), path)
			}
		}
	}
	require.NotZero(t, checked)
}
