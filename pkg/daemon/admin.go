package daemon

import (
	"errors"
	"fmt"
	"html/template"
	"net/http"

	"github.com/jlrickert/toolrack/internal/ui"
)

// AdminPage is a page an extension adds to the admin interface.
type AdminPage struct {
	// Path is the page's address below the extension's own prefix,
	// /admin/ext/<extension name>. Empty means the prefix itself. Otherwise
	// it is lower-case letters and digits in groups joined by single
	// hyphens, such as "invoices" or "usage-report".
	Path string
	// Title is the page's navigation label and heading.
	Title string
	// Body returns the page's content for one GET request. toolrackd places
	// it inside the admin layout, under the heading. The fragment is sent as
	// it is, so build it with html/template to get escaping. Scripts and
	// styles cannot be inline: toolrackd's Content-Security-Policy allows
	// only files it serves itself. An error produces a generic 500 page and
	// goes to the log.
	//
	// toolrackd has no sign-in yet, so a page must show only what is safe
	// for anyone who can reach the listen address.
	Body func(r *http.Request) (template.HTML, error)
}

// Admin is an extension's handle on the admin interface at /admin. toolrackd
// passes one to Init in Env.
type Admin struct {
	ext string
	reg *adminRegistry
}

// adminRegistry collects every extension's pages while Init runs.
type adminRegistry struct {
	pages  []ui.Page
	sealed bool
}

// AddPage adds a page to the admin interface and to its navigation, under
// the extension's name. Call it from Init; later calls fail, because the
// interface is built once Init has returned.
func (a *Admin) AddPage(p AdminPage) error {
	switch {
	case a == nil || a.reg == nil:
		return errors.New("admin: no admin interface to add a page to")
	case a.reg.sealed:
		return errors.New("admin: pages can only be added from Init")
	case !ui.ValidPagePath(p.Path):
		return fmt.Errorf("admin: page path %q is invalid: want lower-case letters and digits in groups joined by single hyphens, or empty", p.Path)
	case p.Title == "":
		return errors.New("admin: a page needs a title")
	case p.Body == nil:
		return errors.New("admin: a page needs a Body function")
	}
	for _, have := range a.reg.pages {
		if have.Extension == a.ext && have.Path == p.Path {
			return fmt.Errorf("admin: page path %q is already registered", p.Path)
		}
	}
	a.reg.pages = append(a.reg.pages, ui.Page{Extension: a.ext, Path: p.Path, Title: p.Title, Body: p.Body})
	return nil
}
