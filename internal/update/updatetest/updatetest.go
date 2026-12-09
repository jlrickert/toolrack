// Package updatetest serves a fake toolrack release for tests, signed with a
// key generated for the test.
package updatetest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/update"
)

// Releases is a release server holding one release.
type Releases struct {
	*httptest.Server
	// Source reads from the server and trusts the test's key.
	Source *update.Source
	// Files maps a path below the releases address to its content. A test
	// may change it to simulate a missing or tampered file.
	Files map[string][]byte
	// Fetches counts requests.
	Fetches atomic.Int64
}

// Archive returns a release archive holding the given files.
func Archive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}))
		_, err := tw.Write([]byte(body))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return buf.Bytes()
}

// New serves release `version` with one archive, for goos/goarch. Its
// binaries contain "new toolrack <version>" and "new toolrackd <version>".
func New(t *testing.T, version, goos, goarch string) *Releases {
	t.Helper()
	public, private, err := update.GenerateKey()
	require.NoError(t, err)
	key, err := update.ParsePublicKey(public)
	require.NoError(t, err)

	name := "toolrack_" + version + "_" + goos + "_" + goarch + ".tar.gz"
	tgz := Archive(t, map[string]string{
		"toolrack":  "new toolrack " + version,
		"toolrackd": "new toolrackd " + version,
		"README.md": "not a binary",
	})
	sum := sha256.Sum256(tgz)
	sums := []byte(hex.EncodeToString(sum[:]) + "  " + name + "\n")
	sig, _, err := update.Sign(private, sums)
	require.NoError(t, err)

	f := &Releases{Files: map[string][]byte{}}
	for _, dir := range []string{"latest/download", "download/v" + version} {
		f.Files[dir+"/checksums.txt"] = sums
		f.Files[dir+"/checksums.txt.sig"] = []byte(sig)
	}
	f.Files["download/v"+version+"/"+name] = tgz
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.Fetches.Add(1)
		data, ok := f.Files[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(f.Close)
	f.Source = &update.Source{Releases: f.URL, Key: key}
	return f
}
