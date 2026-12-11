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
	// Only a signed-in administrator reaches a page. UserFrom on the
	// request's context says which one.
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
	if a == nil || a.reg == nil {
		return errors.New("admin: no admin interface to add a page to")
	}
	return a.reg.add("admin", ui.Page{Extension: a.ext, Place: ui.InAdmin, Path: p.Path, Title: p.Title, Body: p.Body})
}

// add checks a page and keeps it. what starts the error's text.
func (reg *adminRegistry) add(what string, p ui.Page) error {
	switch {
	case reg.sealed:
		return fmt.Errorf("%s: pages can only be added from Init", what)
	case !ui.ValidPagePath(p.Path):
		return fmt.Errorf("%s: page path %q is invalid: want lower-case letters and digits in groups joined by single hyphens, or empty", what, p.Path)
	case p.Title == "":
		return fmt.Errorf("%s: a page needs a title", what)
	case p.Body == nil:
		return fmt.Errorf("%s: a page needs a Body function", what)
	}
	for _, have := range reg.pages {
		if have.Extension == p.Extension && have.Place == p.Place && have.Path == p.Path {
			return fmt.Errorf("%s: page path %q is already registered", what, p.Path)
		}
	}
	reg.pages = append(reg.pages, p)
	return nil
}
