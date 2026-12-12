package daemon

import (
	"context"
	"errors"
	"html/template"
	"net/http"

	"github.com/jlrickert/toolrack/internal/ui"
)

// Page is a page an extension adds for the people who use toolrack, outside
// the admin interface.
type Page struct {
	// Path is the page's address below the extension's own prefix in the
	// place the page is added to: /account/ext/<extension name>, or
	// /@<namespace>/ext/<extension name>. Empty means the prefix itself.
	// Otherwise it is lower-case letters and digits in groups joined by
	// single hyphens, such as "usage" or "usage-report".
	Path string
	// Title is the page's navigation label and heading.
	Title string
	// Group is the heading the entry of a page added with AddToNamespace
	// sits under in the namespace's navigation. Pages that name the same
	// heading one after another share it. Empty means the extension's
	// name. A page added with AddToAccount ignores it.
	Group string
	// Planned marks a page that is not built yet: its navigation entry and
	// its heading say so. The Body of a planned page says what the page
	// will hold. It shows nothing made up: no sample rows and no form.
	Planned bool
	// Body returns the page's content for one GET request. toolrackd places
	// it inside the layout, under the heading. The fragment is sent as it
	// is, so build it with html/template to get escaping. Scripts and
	// styles cannot be inline: toolrackd's Content-Security-Policy allows
	// only files it serves itself. An error produces a generic 500 page and
	// goes to the log.
	//
	// toolrackd may place the fragment in a page it has already loaded,
	// so the fragment must not depend on being sent with the whole page.
	//
	// Only a person signed in with a browser reaches a page: an access
	// token and the CLI's sign-in are refused. UserFrom on the request's
	// context says who it is, and for a namespace's page NamespaceFrom says
	// which namespace.
	Body func(r *http.Request) (template.HTML, error)
}

// Pages is an extension's handle on the pages people use: their account,
// and each namespace. toolrackd passes one to Init in Env.
type Pages struct {
	ext string
	reg *adminRegistry
}

// AddToAccount adds a page about the signed-in person, linked from their
// account page. Call it from Init; later calls fail.
func (p *Pages) AddToAccount(page Page) error { return p.add(ui.InAccount, page) }

// AddToNamespace adds a page to every namespace, listed in the
// namespace's navigation under the extension's name. A request reaches Body
// only for a namespace the person may open; any other name is not found,
// whether or not there is such a namespace. Call it from Init; later calls
// fail.
func (p *Pages) AddToNamespace(page Page) error { return p.add(ui.InNamespace, page) }

func (p *Pages) add(place ui.Place, page Page) error {
	if p == nil || p.reg == nil {
		return errors.New("pages: no interface to add a page to")
	}
	return p.reg.add("pages", ui.Page{
		Extension: p.ext, Place: place, Path: page.Path, Title: page.Title, Group: page.Group, Planned: page.Planned, Body: page.Body,
	})
}

// Namespace is the namespace a page is shown for.
type Namespace struct {
	// ID is stable for the life of the namespace. An extension that stores
	// a reference to a namespace should store ID.
	ID int64
	// Name is the namespace's name, as in its address.
	Name string
	// Personal is true for a person's own namespace.
	Personal bool
	// Frozen is true while a shared namespace is frozen.
	Frozen bool
}

// NamespaceFrom returns the namespace for the context of a request to a
// page added with AddToNamespace. It is false anywhere else.
func NamespaceFrom(ctx context.Context) (Namespace, bool) {
	ns, ok := ui.NamespaceFrom(ctx)
	if !ok {
		return Namespace{}, false
	}
	return Namespace{ID: ns.ID, Name: ns.Name, Personal: ns.Personal, Frozen: ns.Frozen}, true
}
