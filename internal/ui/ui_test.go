package ui_test

import (
	"context"
	"errors"
	"html/template"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jlrickert/cli-toolkit/clock"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/migrations"
	"github.com/jlrickert/toolrack/internal/ui"
)

// asAdmin returns a context that carries a signed-in administrator, which
// every page under /admin requires.
func asAdmin(t *testing.T) context.Context {
	t.Helper()
	return auth.WithUser(t.Context(), auth.User{ID: 1, Username: "root", IsAdmin: true})
}

// getAs requests path as user, or as nobody when user is nil.
func getAs(t *testing.T, opts ui.Options, user *auth.User, path string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := chi.NewRouter()
	ui.Mount(opts)(r)
	ctx := t.Context()
	if user != nil {
		ctx = auth.WithUser(ctx, *user)
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestAdminPagesAreForAdministrators(t *testing.T) {
	opts := ui.Options{
		Extensions: []string{"billing"},
		Pages: []ui.Page{{Extension: "billing", Path: "invoices", Title: "Invoices", Body: func(*http.Request) (template.HTML, error) {
			return "<p>three invoices</p>", nil
		}}},
		Migrations: current,
	}
	plain := &auth.User{ID: 2, Username: "sam"}
	for _, path := range []string{"/admin", "/admin/status", "/admin/ext/billing/invoices"} {
		// Nobody signed in: sent to sign in, and back here afterwards.
		rec := getAs(t, opts, nil, path)
		require.Equal(t, http.StatusSeeOther, rec.Code, path)
		require.Equal(t, "/login?next="+url.QueryEscape(path), rec.Header().Get("Location"), path)
		require.NotContains(t, rec.Body.String(), "three invoices", path)

		// Signed in, but not an administrator: refused.
		rec = getAs(t, opts, plain, path)
		require.Equal(t, http.StatusForbidden, rec.Code, path)
		require.NotContains(t, rec.Body.String(), "three invoices", path)
	}

	// A page fragment cannot follow a redirect into a whole page, so htmx is
	// told to navigate instead.
	rec := getAs(t, opts, nil, "/admin/status", "HX-Request", "true")
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Equal(t, "/login", rec.Header().Get("HX-Redirect"))
}

func TestHomeShowsWhoIsSignedIn(t *testing.T) {
	// Nobody: no admin link to tempt them.
	body := getAs(t, ui.Options{}, nil, "/").Body.String()
	require.NotContains(t, body, `<a href="/admin"`)

	body = getAs(t, ui.Options{}, &auth.User{ID: 2, Username: "sam", DisplayName: "Sam <b>"}, "/").Body.String()
	require.Contains(t, body, `<a href="/account">Sam &lt;b&gt;</a>`)
	require.NotContains(t, body, `<a href="/admin"`)
	require.Contains(t, body, `action="/logout"`)
}

func get(t *testing.T, opts ui.Options, path string) *httptest.ResponseRecorder {
	t.Helper()
	r := chi.NewRouter()
	ui.Mount(opts)(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(asAdmin(t), http.MethodGet, path, nil))
	return rec
}

func current(context.Context) ([]migrations.SetStatus, error) {
	return []migrations.SetStatus{{Name: "core", Version: 3}, {Name: "billing", Version: 1}}, nil
}

func TestHomeLinksToAdmin(t *testing.T) {
	rec := get(t, ui.Options{Version: "1.2.3"}, "/")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "text/html; charset=utf-8", rec.Header().Get("Content-Type"))
	body := rec.Body.String()
	require.Contains(t, body, `href="/admin"`)
	require.Contains(t, body, "1.2.3")
	require.Contains(t, body, `data-theme="kanagawa-wave"`)
	for _, th := range ui.Themes {
		require.Contains(t, body, `<option value="`+th.ID+`">`+th.Name+`</option>`)
	}
}

func TestPagesHaveNothingInline(t *testing.T) {
	// The Content-Security-Policy allows only files toolrackd serves.
	opts := ui.Options{Migrations: current}
	for _, path := range []string{"/", "/admin", "/admin/status"} {
		body := get(t, opts, path).Body.String()
		require.NotContains(t, body, "<style", path)
		require.NotContains(t, body, " style=", path)
		require.NotContains(t, body, " onclick=", path)
		for _, part := range strings.Split(body, "<script")[1:] {
			require.True(t, strings.HasPrefix(part, ` src="/static/`), "%s has an inline script", path)
		}
	}
}

func TestAdminStatus(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	clk := clock.NewTestClock(start)
	opts := ui.Options{
		Version:    "1.2.3",
		Extensions: []string{"billing", "plain"},
		Pages: []ui.Page{{Extension: "billing", Path: "invoices", Title: "Invoices", Body: func(*http.Request) (template.HTML, error) {
			return "<p>three invoices</p>", nil
		}}},
		Migrations: current,
		Clock:      clk,
	}
	r := chi.NewRouter()
	ui.Mount(opts)(r)
	clk.Advance(90 * time.Second)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(asAdmin(t), http.MethodGet, "/admin", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	body := rec.Body.String()
	require.Contains(t, body, `hx-get="/admin/status"`)
	require.Contains(t, body, `<span class="state ok">ready</span>`)
	require.Contains(t, body, `<span class="state ok">current</span>`)
	require.Contains(t, body, "<td>1.2.3</td>")
	require.Contains(t, body, "<td>2026-01-02 03:04:05 UTC</td>")
	require.Contains(t, body, "<dd>1m30s</dd>")
	require.Contains(t, body, `<tr><td>core</td><td class="num">3</td><td class="num">0</td></tr>`)
	require.Contains(t, body, `<a href="/admin/ext/billing/invoices">Invoices</a>`)
	require.Contains(t, body, `<a href="/admin" aria-current="page">Status</a>`)
	// An extension without pages is listed, but gets no navigation group.
	require.Contains(t, body, "<td>plain</td>")
	require.NotContains(t, body, "<h2>plain</h2>")
}

func TestStatusChecksAreShared(t *testing.T) {
	clk := clock.NewTestClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	var pings, reads int
	r := chi.NewRouter()
	ui.Mount(ui.Options{
		Clock: clk,
		Ready: func(context.Context) error { pings++; return nil },
		Migrations: func(ctx context.Context) ([]migrations.SetStatus, error) {
			reads++
			return current(ctx)
		},
	})(r)
	load := func(path string) string {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequestWithContext(asAdmin(t), http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code)
		return rec.Body.String()
	}

	// Requests close together share one round of checks.
	load("/admin")
	clk.Advance(time.Second)
	require.Contains(t, load("/admin/status"), "03:04:05 UTC", "the page says when the check ran")
	require.Equal(t, 1, pings)
	require.Equal(t, 1, reads)

	// An old result is checked again.
	clk.Advance(2 * time.Second)
	require.Contains(t, load("/admin/status"), "03:04:08 UTC")
	require.Equal(t, 2, pings)
	require.Equal(t, 2, reads)
}

func TestStatusFragmentIsNotAWholePage(t *testing.T) {
	rec := get(t, ui.Options{Migrations: current}, "/admin/status")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	require.NotContains(t, body, "<html")
	require.Contains(t, body, `<span class="state ok">current</span>`)
}

func TestStatusShowsPendingMigrations(t *testing.T) {
	rec := get(t, ui.Options{Migrations: func(context.Context) ([]migrations.SetStatus, error) {
		return []migrations.SetStatus{{Name: "core", Version: 1, Pending: 2}}, nil
	}}, "/admin/status")
	require.Contains(t, rec.Body.String(), `<span class="state warn">2 pending</span>`)
}

func TestStatusHidesFailureCauses(t *testing.T) {
	down := ui.Options{
		Ready:      func(context.Context) error { return errors.New("dial db.example.internal: refused") },
		Migrations: func(context.Context) ([]migrations.SetStatus, error) { panic("not asked while the database is down") },
	}
	rec := get(t, down, "/admin")
	require.Equal(t, http.StatusOK, rec.Code, "the page still renders")
	body := rec.Body.String()
	require.Contains(t, body, `<span class="state err">not ready</span>`)
	require.Contains(t, body, `<span class="state">unknown</span>`)
	require.NotContains(t, body, "db.example.internal")

	broken := ui.Options{Migrations: func(context.Context) ([]migrations.SetStatus, error) {
		return nil, errors.New("permission denied for table goose_db_version")
	}}
	body = get(t, broken, "/admin").Body.String()
	require.Contains(t, body, "could not be read")
	require.NotContains(t, body, "permission denied")
}

func TestExtensionPage(t *testing.T) {
	opts := ui.Options{
		Extensions: []string{"billing"},
		Pages: []ui.Page{
			{Extension: "billing", Title: "Overview", Body: func(r *http.Request) (template.HTML, error) {
				return template.HTML("<p>plan: " + template.HTMLEscapeString(r.URL.Query().Get("plan")) + "</p>"), nil //nolint:gosec // escaped above
			}},
			{Extension: "billing", Path: "broken", Title: "Broken <b>", Body: func(*http.Request) (template.HTML, error) {
				return "", errors.New("query failed: secret detail")
			}},
		},
	}

	rec := get(t, opts, "/admin/ext/billing?plan=<team>")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	require.Contains(t, body, "<h1>Overview</h1>")
	require.Contains(t, body, "<p>plan: &lt;team&gt;</p>")
	require.Contains(t, body, `<a href="/admin/ext/billing" aria-current="page">Overview</a>`)
	require.Contains(t, body, "Broken &lt;b&gt;", "titles are escaped")

	rec = get(t, opts, "/admin/ext/billing/broken")
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.NotContains(t, rec.Body.String(), "secret detail")

	require.Equal(t, http.StatusNotFound, get(t, opts, "/admin/ext/billing/missing").Code)
}

func TestStaticFiles(t *testing.T) {
	for path, contentType := range map[string]string{
		"/static/app.css":            "text/css; charset=utf-8",
		"/static/theme.js":           "text/javascript; charset=utf-8",
		"/static/favicon.svg":        "image/svg+xml",
		"/static/vendor/htmx.min.js": "text/javascript; charset=utf-8",
	} {
		rec := get(t, ui.Options{}, path)
		require.Equal(t, http.StatusOK, rec.Code, path)
		require.Equal(t, contentType, rec.Header().Get("Content-Type"), path)
		require.NotEmpty(t, rec.Body.String(), path)
	}

	// An unchanged file is not sent again.
	first := get(t, ui.Options{}, "/static/app.css")
	tag := first.Header().Get("ETag")
	require.NotEmpty(t, tag)
	require.Equal(t, "no-cache", first.Header().Get("Cache-Control"))
	r := chi.NewRouter()
	ui.Mount(ui.Options{})(r)
	req := httptest.NewRequestWithContext(asAdmin(t), http.MethodGet, "/static/app.css", nil)
	req.Header.Set("If-None-Match", tag)
	again := httptest.NewRecorder()
	r.ServeHTTP(again, req)
	require.Equal(t, http.StatusNotModified, again.Code)
	require.Empty(t, again.Body.String())

	// No directory listings, and nothing outside static/.
	for _, path := range []string{"/static/", "/static/vendor/", "/static/missing.css", "/static/../ui.go"} {
		require.NotEqual(t, http.StatusOK, get(t, ui.Options{}, path).Code, path)
	}
}

func TestEveryThemeHasAStylesheetBlock(t *testing.T) {
	css, err := fs.ReadFile(os.DirFS("static"), "app.css")
	require.NoError(t, err)
	for _, th := range ui.Themes {
		require.Contains(t, string(css), `[data-theme="`+th.ID+`"]`, th.Name)
	}
	require.Equal(t, len(ui.Themes), strings.Count(string(css), `[data-theme="`), "a stylesheet block has no menu entry")
}

func TestValidPagePath(t *testing.T) {
	for _, ok := range []string{"", "invoices", "usage-report", "v2"} {
		require.True(t, ui.ValidPagePath(ok), ok)
	}
	for _, bad := range []string{"/", "a/b", "Invoices", "-x", "x-", "a--b", "a b", "..", "a.b"} {
		require.False(t, ui.ValidPagePath(bad), bad)
	}
}
