// Package ui serves toolrackd's web interface: a home page at /, the admin
// pages under /admin, and the static files under /static.
//
// Pages are server-rendered html/template files, embedded in the binary.
// htmx refreshes parts of a page; there is no build step. Every script and
// stylesheet is a file under /static, because the Content-Security-Policy
// toolrackd sends allows nothing inline.
//
// Everything under /admin, extension pages included, is for administrators.
// The account pages need a signed-in user. internal/auth decides who a
// request is from; this package only asks it.
package ui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jlrickert/cli-toolkit/clock"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/migrations"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// checkTimeout bounds the database checks behind one status render.
const checkTimeout = 2 * time.Second

// checkLifetime is how long a status check's result is reused. The status
// page is polled by every open tab, so requests share one check instead of
// each reaching the database.
const checkLifetime = 2 * time.Second

// timeLayout is how the status page prints a moment.
const timeLayout = "2006-01-02 15:04:05 UTC"

// GalleryPath is where the component gallery is served when it is on.
const GalleryPath = "/admin/components"

// Page is an admin page contributed by an extension.
type Page struct {
	// Extension is the name of the extension that owns the page.
	Extension string
	// Path is the page's address below /admin/ext/<Extension>. Empty means
	// that address itself.
	Path string
	// Title is the navigation label and the page heading.
	Title string
	// Body returns the page's content, which is placed inside the admin layout.
	Body func(r *http.Request) (template.HTML, error)
}

var pagePath = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidPagePath reports whether path can be a Page's Path: empty, or
// lower-case letters and digits in groups joined by single hyphens.
func ValidPagePath(path string) bool { return path == "" || pagePath.MatchString(path) }

// URL returns the page's address.
func (p Page) URL() string {
	u := "/admin/ext/" + p.Extension
	if p.Path != "" {
		u += "/" + p.Path
	}
	return u
}

// Options configures the interface.
type Options struct {
	// Version is toolrackd's version string.
	Version string
	// Extensions names the build's extensions, in registration order.
	Extensions []string
	// Capabilities names what the server offers the CLI.
	Capabilities []string
	// Pages are the extensions' admin pages. The caller has validated them.
	Pages []Page
	// Ready reports whether the database answers. Nil means always ready.
	Ready func(ctx context.Context) error
	// Migrations reports each migration set's state. Nil means unknown.
	Migrations func(ctx context.Context) ([]migrations.SetStatus, error)
	// Auth holds accounts and sessions. Nil leaves out sign-in, the account
	// pages, and the users pages; the admin pages still require an
	// administrator in the request's context.
	Auth *auth.Service
	// OIDC is sign-in through a provider, and OIDCLabel the text of its
	// button on the sign-in page. Nil leaves it out. It needs Auth.
	OIDC      *auth.OIDC
	OIDCLabel string
	// Logger receives render and check failures. Nil discards them.
	Logger *slog.Logger
	// Clock tells the time. Nil means the system clock.
	Clock clock.Clock
	// Gateway holds connections and tools. Nil leaves out their pages. It
	// needs Auth.
	Gateway *gateway.Service
	// BaseURL is the address people reach the server at. Empty means the
	// address each request came to.
	BaseURL string
	// Gallery serves the component gallery at GalleryPath, for people
	// working on the interface.
	Gallery bool
}

// navGroup is a titled list of links in the rail.
type navGroup struct {
	Title string
	Items []navItem
}

type navItem struct{ Title, URL string }

// view is what every template renders from.
type view struct {
	Title   string
	Version string
	// Nav is the rail. Empty on a page that is one narrow column: the home
	// page, sign-in, and the pages a person passes through on the way in.
	Nav []navGroup
	// Foot is the rail's last list: the account, and the way between using
	// toolrack and administering it.
	Foot []navItem
	// Active is the URL of the current rail entry.
	Active string
	// Crumb, Body: an extension page's breadcrumb and content.
	Crumb string
	Body  template.HTML
	// User is who is signed in, or nil. CSRF is their session's token.
	User *auth.User
	CSRF string
	// CanSignIn is false when the interface was built without accounts.
	CanSignIn bool
	// Notice, Warning, and Error are messages for the top of the page.
	Notice, Warning, Error string
	// Data is page-specific.
	Data any
}

// extension is one row of the status page's extension table.
type extension struct {
	Name  string
	Pages []Page
}

// status is the status page's data.
type status struct {
	Version   string
	GoVersion string
	Started   string
	Uptime    string
	Checked   string
	DBReady   bool
	// SetsKnown is false when the migration state could not be read.
	SetsKnown  bool
	Sets       []migrations.SetStatus
	Pending    int
	Extensions []extension
	// Capabilities names what the server offers the CLI, sorted.
	Capabilities []string
	// Gateway is totals for the whole service, or nil when they are not
	// known. They name no person, connection, or tool.
	Gateway *gateway.Counts
}

// checks is the outcome of one round of database checks.
type checks struct {
	at        time.Time
	dbReady   bool
	setsKnown bool
	sets      []migrations.SetStatus
	pending   int
}

type handler struct {
	opts    Options
	log     *slog.Logger
	clock   clock.Clock
	started time.Time
	// etags maps a static file's path below /static/ to its entity tag.
	etags map[string]string

	// mu guards last, and serializes the checks so concurrent requests
	// wait for one result instead of each running their own.
	mu      sync.Mutex
	checked bool
	last    checks
	nav     []navGroup
	exts    []extension
	caps    []string

	home, admin, page, fragment, gallery *template.Template
	conns, conn, overview                *template.Template
	acct                                 accountTemplates
}

// Mount returns a function that registers the interface's routes.
func Mount(opts Options) func(chi.Router) {
	h := &handler{opts: opts, log: opts.Logger, clock: clock.OrDefault(opts.Clock)}
	if h.log == nil {
		h.log = slog.New(slog.DiscardHandler)
	}
	h.started = h.clock.Now()
	h.caps = slices.Sorted(slices.Values(opts.Capabilities))

	// Every page gets the layout and the shared components.
	parse := func(files ...string) *template.Template {
		files = append([]string{"templates/layout.html", "templates/components.html"}, files...)
		return template.Must(template.New("layout").Funcs(funcs).ParseFS(templateFS, files...))
	}
	h.home = parse("templates/home.html")
	h.overview = parse("templates/overview.html")
	h.admin = parse("templates/status.html", "templates/admin.html")
	h.page = parse("templates/page.html")
	h.fragment = parse("templates/status.html")

	h.nav = []navGroup{{Title: "Instance", Items: []navItem{{Title: "Status", URL: "/admin"}}}}
	if opts.Auth != nil {
		h.acct = parseAccountTemplates(parse)
		h.nav[0].Items = append(h.nav[0].Items, navItem{Title: "Users", URL: "/admin/users"})
	}
	if opts.Gateway != nil {
		h.conns = parse("templates/connections.html")
		h.conn = parse("templates/connection.html")
	}
	if opts.Gallery {
		h.gallery = parse("templates/gallery.html")
	}
	for _, name := range opts.Extensions {
		ext := extension{Name: name}
		for _, p := range opts.Pages {
			if p.Extension == name {
				ext.Pages = append(ext.Pages, p)
			}
		}
		h.exts = append(h.exts, ext)
		if len(ext.Pages) == 0 {
			continue
		}
		group := navGroup{Title: name}
		for _, p := range ext.Pages {
			group.Items = append(group.Items, navItem{Title: p.Title, URL: p.URL()})
		}
		h.nav = append(h.nav, group)
	}
	if opts.Gallery {
		h.nav = append(h.nav, navGroup{Title: "Development", Items: []navItem{{Title: "Components", URL: GalleryPath}}})
	}

	static, err := fs.Sub(staticFS, "static")
	if err != nil {
		// The directory is embedded at build time; this cannot fail.
		panic(err)
	}
	files := http.StripPrefix("/static/", http.FileServerFS(static))
	h.etags = staticETags(static)

	return func(r chi.Router) {
		r.Get("/", h.serveHome)
		admin := r.With(auth.RequireAdmin)
		admin.Get("/admin", h.serveAdmin)
		admin.Get("/admin/status", h.serveStatus)
		for _, p := range opts.Pages {
			admin.Get(p.URL(), h.servePage(p))
		}
		if opts.Auth != nil {
			h.mountAccounts(r, admin)
		}
		if opts.Gateway != nil {
			h.mountConnections(r)
		}
		if opts.Gallery {
			admin.Get(GalleryPath, h.serveGallery)
		}
		r.Get("/static/*", func(w http.ResponseWriter, req *http.Request) {
			// Files only: no directory listings.
			if strings.HasSuffix(req.URL.Path, "/") {
				http.NotFound(w, req)
				return
			}
			// The browser revalidates on every use, and the entity tag
			// turns an unchanged file into a 304 with no body. Embedded
			// files carry no modification time to compare instead.
			w.Header().Set("Cache-Control", "no-cache")
			if tag, ok := h.etags[strings.TrimPrefix(req.URL.Path, "/static/")]; ok {
				w.Header().Set("ETag", tag)
			}
			files.ServeHTTP(w, req)
		})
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

func (h *handler) view(r *http.Request, title string) view {
	v := view{
		Title:     title,
		Version:   h.opts.Version,
		CSRF:      auth.CSRFToken(r.Context()),
		CanSignIn: h.opts.Auth != nil,
		Notice:    notices[r.URL.Query().Get("notice")],
		Warning:   warnings[r.URL.Query().Get("warning")],
	}
	if user, ok := auth.UserFrom(r.Context()); ok {
		v.User = &user
	}
	return v
}

// userView is a view for a page where a person uses toolrack: their own
// pages in the rail, and at its foot their account and, for an
// administrator, the way to the pages that run the service.
func (h *handler) userView(r *http.Request, title, active string) view {
	v := h.view(r, title)
	v.Active = active
	pages := navGroup{Items: []navItem{{Title: "Overview", URL: "/"}}}
	if h.opts.Gateway != nil {
		pages.Items = append(pages.Items, navItem{Title: "Connections", URL: connectionsPath})
	}
	v.Nav = []navGroup{pages}
	if h.opts.Auth != nil {
		v.Foot = append(v.Foot, navItem{Title: "Account", URL: "/account"})
	}
	if v.User != nil && v.User.Admin() {
		v.Foot = append(v.Foot, navItem{Title: "Administration", URL: "/admin"})
	}
	return v
}

// adminView is a view for a page under /admin, where the service is run:
// the service's pages in the rail, and at its foot the way back. A person's
// own pages are not listed here.
func (h *handler) adminView(r *http.Request, title, active string) view {
	v := h.view(r, title)
	v.Active = active
	v.Nav = h.nav
	v.Foot = []navItem{{Title: "Back to toolrack", URL: "/"}}
	return v
}

// funcs are the functions templates may call.
var funcs = template.FuncMap{
	// dict builds the argument of a shared component from name and value
	// pairs: {{template "field" (dict "Name" "username" "Label" "Username")}}.
	"dict": func(pairs ...any) (map[string]any, error) {
		if len(pairs)%2 != 0 {
			return nil, errors.New("dict: a name has no value")
		}
		m := make(map[string]any, len(pairs)/2)
		for i := 0; i < len(pairs); i += 2 {
			name, ok := pairs[i].(string)
			if !ok {
				return nil, errors.New("dict: a name is not a string")
			}
			m[name] = pairs[i+1]
		}
		return m, nil
	},
}

func (h *handler) serveHome(w http.ResponseWriter, r *http.Request) {
	// Signed in, the root is the person's overview. Otherwise it is the
	// page that says what toolrack is.
	if _, ok := auth.UserFrom(r.Context()); ok && h.opts.Auth != nil {
		h.serveOverview(w, r)
		return
	}
	h.render(w, h.home, "layout", h.view(r, "Home"))
}

func (h *handler) serveAdmin(w http.ResponseWriter, r *http.Request) {
	v := h.adminView(r, "Status", "/admin")
	v.Data = h.status(r.Context())
	h.render(w, h.admin, "layout", v)
}

func (h *handler) serveStatus(w http.ResponseWriter, r *http.Request) {
	h.render(w, h.fragment, "status", h.status(r.Context()))
}

func (h *handler) servePage(p Page) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := p.Body(r)
		if err != nil {
			// The cause stays in the log.
			h.log.Error("admin page failed", "extension", p.Extension, "page", p.URL(), "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		v := h.adminView(r, p.Title, p.URL())
		v.Crumb, v.Body = p.Extension, body
		h.render(w, h.page, "layout", v)
	}
}

// status gathers the status page's data. A failed check is logged and shown
// as a state; its cause is never sent to the browser.
func (h *handler) status(ctx context.Context) status {
	c := h.check(ctx)
	var totals *gateway.Counts
	if h.opts.Gateway != nil && c.dbReady {
		if counts, err := h.opts.Gateway.Counts(ctx); err != nil {
			h.log.Error("counting connections failed", "error", err)
		} else {
			totals = &counts
		}
	}
	return status{
		Gateway:      totals,
		Version:      h.opts.Version,
		GoVersion:    runtime.Version(),
		Started:      h.started.UTC().Format(timeLayout),
		Uptime:       c.at.Sub(h.started).Truncate(time.Second).String(),
		Checked:      c.at.UTC().Format(timeLayout),
		DBReady:      c.dbReady,
		SetsKnown:    c.setsKnown,
		Sets:         c.sets,
		Pending:      c.pending,
		Extensions:   h.exts,
		Capabilities: h.caps,
	}
}

// check returns the database checks' result, running them only when the
// last result is older than checkLifetime.
func (h *handler) check(ctx context.Context) checks {
	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.clock.Now()
	if h.checked && now.Sub(h.last.at) < checkLifetime {
		return h.last
	}

	// Other requests reuse this result, so it must not fail just because
	// the request that started it went away.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkTimeout)
	defer cancel()

	c := checks{at: now, dbReady: true}
	if h.opts.Ready != nil {
		if err := h.opts.Ready(ctx); err != nil {
			h.log.Warn("status: readiness check failed", "error", err)
			c.dbReady = false
		}
	}
	if h.opts.Migrations != nil && c.dbReady {
		sets, err := h.opts.Migrations(ctx)
		if err != nil {
			h.log.Warn("status: reading the migration state failed", "error", err)
		} else {
			c.setsKnown, c.sets = true, sets
			for _, s := range sets {
				c.pending += s.Pending
			}
		}
	}
	h.checked, h.last = true, c
	return c
}

// render executes a template into a buffer first, so a failure produces a
// clean 500 and never half a page.
func (h *handler) render(w http.ResponseWriter, t *template.Template, name string, data any) {
	h.renderStatus(w, t, name, data, http.StatusOK)
}

// renderStatus is render with a status code, for a page that reports a
// refused form.
func (h *handler) renderStatus(w http.ResponseWriter, t *template.Template, name string, data any, code int) {
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, name, data); err != nil {
		h.log.Error("render failed", "template", name, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Pages show live state.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write(buf.Bytes())
}
