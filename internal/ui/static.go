package ui

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"strings"
)

// The files under /static: the stylesheet, the scripts, the fonts, and the
// icon. They are embedded in the binary.

//go:embed static
var staticFS embed.FS

// staticFiles returns the handler for /static/, and records the entity tags
// it answers with.
func (h *handler) staticFiles() http.HandlerFunc {
	static, err := fs.Sub(staticFS, "static")
	if err != nil {
		// The directory is embedded at build time; this cannot fail.
		panic(err)
	}
	h.etags = staticETags(static)
	files := http.StripPrefix("/static/", http.FileServerFS(static))
	return func(w http.ResponseWriter, r *http.Request) {
		// Files only: no directory listings.
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		// The browser revalidates on every use, and the entity tag turns an
		// unchanged file into a 304 with no body. Embedded files carry no
		// modification time to compare instead.
		w.Header().Set("Cache-Control", "no-cache")
		if tag, ok := h.etags[strings.TrimPrefix(r.URL.Path, "/static/")]; ok {
			w.Header().Set("ETag", tag)
		}
		files.ServeHTTP(w, r)
	}
}

// staticETags returns an entity tag for every embedded static file, keyed by
// its path. A tag is derived from the file's content, so it changes exactly
// when the file does.
func staticETags(static fs.FS) map[string]string {
	tags := map[string]string{}
	err := fs.WalkDir(static, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(static, path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		tags[path] = `"` + hex.EncodeToString(sum[:16]) + `"`
		return nil
	})
	if err != nil {
		// The files are embedded at build time; this cannot fail.
		panic(err)
	}
	return tags
}
