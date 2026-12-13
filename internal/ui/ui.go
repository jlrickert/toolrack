// Package ui serves toolrackd's web interface: the page at / that says what
// toolrack is; a namespace's pages under /@name, where a person keeps their
// connections and says what their agents may call; their account; the pages
// under /admin, where the service is run; and the static files under
// /static.
//
// Pages are server-rendered html/template files, embedded in the binary;
// there is no build step. A page is made of parts. A browser's first
// request gets a whole page, and after that htmx asks for the part that
// changes and puts it in place: the next page's content, or one list. With
// scripts off every page still works, whole. Every script and stylesheet is
// a file under /static, because the Content-Security-Policy toolrackd sends
// allows nothing inline. A page is built only from the components the
// gallery shows (gallery.go).
//
// Everything under /admin, extension pages included, is for administrators.
// A person's own pages need a browser session: an access token never
// reaches them. internal/auth decides who a request is from; this package
// only asks it.
//
// The files: ui.go mounts the routes; pages.go lists a namespace's pages;
// view.go holds what every page shares; each of the others holds the pages
// its name says.
package ui

import (
	"context"
	"embed"
	"html/template"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jlrickert/cli-toolkit/clock"

	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/httpauth"
	"github.com/jlrickert/toolrack/internal/migrations"
)

//go:embed templates/*.html
var templateFS embed.FS

const (
	adminPath = "/admin"
	// GalleryPath is where the component gallery is served when it is on.
	GalleryPath = adminPath + "/components"
)

// Place is where an extension's page sits.
type Place int

const (
	// InAdmin is under /admin, for administrators.
	InAdmin Place = iota
	// InAccount is under /account, for whoever is signed in.
	InAccount
	// InNamespace is under every namespace, /@name, for whoever may open it.
	InNamespace
)

// Page is a page contributed by an extension.
type Page struct {
	// Extension is the name of the extension that owns the page.
	Extension string
	// Place is where the page sits. The zero value is under /admin.
	Place Place
	// Path is the page's address below its place's /ext/<Extension>. Empty
	// means that address itself.
	Path string
	// Title is the navigation label and the page heading.
	Title string
	// Group is the heading a namespace page's entry sits under in the
	// navigation. Empty means the extension's name.
	Group string
	// Planned marks a page that is not built yet, in the navigation and
	// under its heading.
	Planned bool
	// Body returns the page's content, which is placed inside the layout.
	Body func(r *http.Request) (template.HTML, error)
}

var pagePath = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidPagePath reports whether path can be a Page's Path: empty, or
// lower-case letters and digits in groups joined by single hyphens.
func ValidPagePath(path string) bool { return path == "" || pagePath.MatchString(path) }

// URL returns the address of a page under /admin or /account. A namespace's
// page has one address for each namespace: In gives it.
func (p Page) URL() string {
	if p.Place == InAccount {
		return p.below(accountPath)
	}
	return p.below(adminPath)
}

// heading is the heading the page's entry sits under in the navigation.
func (p Page) heading() string {
	if p.Group != "" {
		return p.Group
	}
	return p.Extension
}

// In returns the address of a namespace's page in the namespace named.
func (p Page) In(namespace string) string { return p.below(namespaceURL(namespace)) }

func (p Page) below(place string) string {
	u := place + "/ext/" + p.Extension
	if p.Path != "" {
		u += "/" + p.Path
	}
	return u
}

type namespaceKey struct{}

// NamespaceFrom returns the namespace a request for an extension's
// namespace page is about. The core answered with it for whoever asked.
func NamespaceFrom(ctx context.Context) (core.Namespace, bool) {
	ns, ok := ctx.Value(namespaceKey{}).(core.Namespace)
	return ns, ok
}

// Options configures the interface.
type Options struct {
	// Version is toolrackd's version string.
	Version string
	// Extensions names the build's extensions, in registration order.
	Extensions []string
	// Capabilities names what the server offers the CLI.
	Capabilities []string
	// Pages are the extensions' pages. The caller has validated them.
	Pages []Page
	// Ready reports whether the database answers. Nil means always ready.
	Ready func(ctx context.Context) error
	// Migrations reports each migration set's state. Nil means unknown.
	Migrations func(ctx context.Context) ([]migrations.SetStatus, error)
	// Core is what the pages show and change. Nil leaves out sign-in, the
	// account pages, the users pages and a person's own pages; the admin
	// pages still require an administrator in the request's context.
	Core *core.Service
	// Guard sets and clears the session cookie and tells a client's
	// address. It is needed with Core.
	Guard *httpauth.Guard
	// OIDCLabel is the text of the provider's button on the sign-in page,
	// when the core has a provider.
	OIDCLabel string
	// Logger receives render and check failures. Nil discards them.
	Logger *slog.Logger
	// Clock tells the time. Nil means the system clock.
	Clock clock.Clock
	// BaseURL is the address people reach the server at. Empty means the
	// address each request came to.
	BaseURL string
	// Gallery serves the component gallery at GalleryPath, for people
	// working on the interface.
	Gallery bool
}

// templates holds every page, each parsed with the layout and the shared
// components.
type templates struct {
	home, overview, connections, connection           *template.Template
	planned, calls, racks, rack, rackConnection, rule *template.Template
	relays, relay, tool                               *template.Template
	drafts, draft                                     *template.Template
	login, signedOut, device, password, account       *template.Template
	username, namespaces, sharing, members, groups    *template.Template
	policies, public, published, publishing           *template.Template
	status, users, user, extension, gallery           *template.Template
}

func parseTemplates() templates {
	parse := func(files ...string) *template.Template {
		names := []string{"templates/layout.html", "templates/components.html", "templates/partials.html"}
		for _, f := range files {
			names = append(names, "templates/"+f)
		}
		return template.Must(template.New("layout").Funcs(funcs).ParseFS(templateFS, names...))
	}
	return templates{
		home:           parse("home.html"),
		overview:       parse("overview.html"),
		connections:    parse("connections.html"),
		connection:     parse("connection.html"),
		planned:        parse("planned.html"),
		calls:          parse("calls.html"),
		racks:          parse("racks.html"),
		rack:           parse("rack.html"),
		rackConnection: parse("rack_connection.html"),
		rule:           parse("rule.html"),
		tool:           parse("tool.html"),
		relays:         parse("relays.html"),
		relay:          parse("relay.html"),
		drafts:         parse("drafts.html"),
		draft:          parse("draft.html"),
		login:          parse("login.html"),
		username:       parse("username.html"),
		signedOut:      parse("signedout.html"),
		device:         parse("device.html"),
		password:       parse("password.html"),
		account:        parse("account.html"),
		namespaces:     parse("namespaces.html"),
		sharing:        parse("sharing.html"),
		members:        parse("members.html"),
		groups:         parse("groups.html"),
		policies:       parse("policies.html"),
		public:         parse("public.html"),
		published:      parse("published.html"),
		publishing:     parse("publishing.html"),
		// The status page holds the fragment that refreshes it.
		status:    parse("status.html", "admin.html"),
		users:     parse("users.html"),
		user:      parse("user.html"),
		extension: parse("page.html"),
		gallery:   parse("gallery.html"),
	}
}

type handler struct {
	opts Options
	// core is what every page calls. Nil when the interface was built
	// without accounts.
	core    *core.Service
	log     *slog.Logger
	clock   clock.Clock
	started time.Time
	t       templates
	// etags maps a static file's path below /static/ to its entity tag.
	etags map[string]string
	// pages are a namespace's pages on this server, in the rail's order.
	// nsExt are the pages extensions add to every namespace, and
	// accountExt the ones they add to the account, in each extension's
	// order.
	pages      []page
	nsExt      []Page
	accountExt []Page
	// nav is the rail of the admin pages. exts and caps are what the status
	// page lists.
	nav  []navGroup
	exts []extension
	caps []string

	// mu guards last, and serializes the status checks so concurrent
	// requests wait for one result instead of each running their own.
	mu sync.Mutex
	// last is the result of the latest checks, or nil before the first.
	last *checks
}

// Mount returns a function that registers the interface's routes.
func Mount(opts Options) func(chi.Router) {
	h := &handler{opts: opts, core: opts.Core, log: opts.Logger, clock: clock.OrDefault(opts.Clock), t: parseTemplates()}
	if h.log == nil {
		h.log = slog.New(slog.DiscardHandler)
	}
	h.started = h.clock.Now()
	h.pages = pagesOf(h.hasTools())
	h.caps = slices.Sorted(slices.Values(opts.Capabilities))

	h.nav = []navGroup{{Title: "Instance", Items: []navItem{{Title: "Status", URL: adminPath}}}}
	if h.core != nil {
		h.nav[0].Items = append(h.nav[0].Items, navItem{Title: "Users", URL: usersPath}, navItem{Title: "Namespaces", URL: sharingPath})
	}
	if h.hasTools() {
		h.nav[0].Items = append(h.nav[0].Items, navItem{Title: "Public connections", URL: publishingPath})
	}
	for _, name := range opts.Extensions {
		ext := extension{Name: name}
		group := navGroup{Title: name}
		for _, p := range opts.Pages {
			switch {
			case p.Extension != name:
			case p.Place == InNamespace:
				h.nsExt = append(h.nsExt, p)
			case p.Place == InAccount:
				h.accountExt = append(h.accountExt, p)
			default:
				ext.Pages = append(ext.Pages, p)
				group.Items = append(group.Items, navItem{Title: p.Title, URL: p.URL(), Planned: p.Planned})
			}
		}
		h.exts = append(h.exts, ext)
		if len(group.Items) > 0 {
			h.nav = append(h.nav, group)
		}
	}
	if opts.Gallery {
		h.nav = append(h.nav, navGroup{Title: "Development", Items: []navItem{{Title: "Components", URL: GalleryPath}}})
	}
	static := h.staticFiles()

	return func(r chi.Router) {
		r.Get("/", h.serveHome)
		r.Get("/static/*", static)
		admin := r.With(httpauth.RequireAdmin)
		admin.Get(adminPath, h.serveAdmin)
		admin.Get(statusPath, h.serveStatus)
		for _, p := range opts.Pages {
			if p.Place == InAdmin {
				admin.Get(p.URL(), h.serveExtensionPage(p))
			}
		}
		if opts.Gallery {
			admin.Get(GalleryPath, h.serveGallery)
		}
		if opts.Core == nil {
			return
		}
		h.mountSignIn(r)
		h.mountUsers(admin)
		h.mountSharing(admin)
		if h.hasTools() {
			// What people published is for anybody to read, signed in or
			// not.
			h.mountPublic(r)
			h.mountPublishing(admin)
		}
		// Pages are for a browser: someone who is not signed in with one is
		// sent to sign in. What each page may do for them is the core's to
		// say, as it is for the API.
		r.Group(func(r chi.Router) {
			r.Use(httpauth.RequireSession)
			h.mountAccount(r)
			h.mountNamespaces(r)
			h.mountNamespace(r)
			for _, p := range h.accountExt {
				r.Get(p.URL(), h.serveExtensionPage(p))
			}
			for _, p := range h.nsExt {
				r.Get(p.In("{namespace}"), h.serveExtensionPage(p))
			}
		})
	}
}

// hasTools reports whether the server has connections and tools.
func (h *handler) hasTools() bool { return h.core != nil && h.core.HasGateway() }

// hasProvider reports whether people can sign in through a provider.
func (h *handler) hasProvider() bool { return h.core != nil && h.core.HasProvider() }

// extensionData is what an extension's page shows.
type extensionData struct {
	Body    template.HTML
	Planned bool
}

// serveExtensionPage shows an extension's page inside the layout of the
// place it sits in. A namespace's page asks the core for the namespace like
// any page does, and the extension is told which one it is.
func (h *handler) serveExtensionPage(p Page) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var v view
		switch p.Place {
		case InNamespace:
			ns, err := h.core.Open(r.Context(), actor(r), namespaceIn(r))
			if !h.answer(w, r, "opening a namespace failed", err) {
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), namespaceKey{}, ns))
			v = h.userView(r, p.Title, ns.Name, p.In(ns.Name))
			v.Crumb = &crumb{Title: p.Extension}
		case InAccount:
			v = h.userView(r, p.Title, actor(r).Person.Username, accountPath)
			v.Crumb = &crumb{Title: "Your account", URL: accountPath}
		default:
			v = h.adminView(r, p.Title, p.URL())
			v.Crumb = &crumb{Title: p.Extension}
		}
		body, err := p.Body(r)
		if err != nil {
			// The cause stays in the log.
			h.log.Error("extension page failed", "extension", p.Extension, "page", r.URL.Path, "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		show(h, w, h.t.extension, v, extensionData{Body: body, Planned: p.Planned})
	}
}
