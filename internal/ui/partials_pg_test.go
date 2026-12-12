package ui_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// mainOf returns what a whole page shows in its main region.
func mainOf(t *testing.T, path, page string) string {
	t.Helper()
	const open = `<main id="main" tabindex="-1">`
	start := strings.Index(page, open)
	end := strings.LastIndex(page, "</main>")
	require.True(t, start >= 0 && end > start, "%s has no main region", path)
	return page[start+len(open) : end]
}

// railPages signs an administrator in to a server that has a connection,
// and returns their browser and every page that has the rail.
func railPages(t *testing.T) (*browser, []string) {
	t.Helper()
	env := authtest.New(t)
	root := env.User(t, "root", true)
	svc := newGateway(t, env)
	c := gatewaytest.Connect(t, svc, root.NamespaceID, "notes", mcptest.New(t))
	b := newBrowser(t, siteWith(t, env, svc))
	b.signIn("root", authtest.Password)
	return b, []string{
		"/@root", "/@root/racks", "/@root/calls", connectionsURL(root), connectionURL(root, c), connectionURL(root, c) + "?q=echo",
		"/account", "/admin", "/admin/users", "/admin/users?q=root", userURL(root),
	}
}

// Rule: a page is made of parts. A browser's own request gets the whole
// page; once it is loaded, htmx gets the same content for the main region,
// with the title and the rail's lists, and no page around it.
func TestAPageIsWholeForABrowserAndAPartForHTMX(t *testing.T) {
	b, pages := railPages(t)
	for _, path := range pages {
		resp, whole := b.get(path)
		require.Equal(t, http.StatusOK, resp.code, path)
		require.True(t, strings.HasPrefix(whole, "<!doctype html>"), path)

		resp, part := b.htmx("main").get(path)
		require.Equal(t, http.StatusOK, resp.code, path)
		require.Contains(t, resp.header.Values("Vary"), "HX-Request, HX-Target", path)
		require.True(t, strings.HasPrefix(part, "<title>"), "%s: %.80s", path, part)
		require.NotContains(t, part, "<html", path)
		require.NotContains(t, part, "<main", path)
		require.Contains(t, part, mainOf(t, path, whole), "%s shows something else to htmx", path)
		require.Contains(t, part, `id="rail-nav" hx-swap-oob="true"`, path)
		require.Contains(t, part, `aria-current=`, "%s: the rail says where the page is", path)
		requireNothingInline(t, path, part)
	}
}

// Rule: a page restored from the browser's history is whole, whoever asks.
func TestAPageRestoredFromHistoryIsWhole(t *testing.T) {
	b, pages := railPages(t)
	back := b.htmx("main")
	back.headers = append(back.headers, "HX-History-Restore-Request", "true")
	for _, path := range pages {
		_, page := back.get(path)
		require.True(t, strings.HasPrefix(page, "<!doctype html>"), path)
	}
}

// Rule: a page without the rail cannot be put inside one that has it, so
// htmx is told to load it whole.
func TestAPageWithoutTheRailIsLoadedWhole(t *testing.T) {
	b, _ := railPages(t)
	for _, path := range []string{"/account/password", "/device"} {
		resp, body := b.htmx("main").get(path)
		require.Equal(t, http.StatusOK, resp.code, path)
		require.Equal(t, path, resp.header.Get("HX-Redirect"), path)
		require.Empty(t, body, path)
	}
}

// Rule: a filter or a pager changes its list and nothing else, so htmx is
// sent the list alone.
//
// Rule: a filter narrows its list as it is typed, and what is replaced then
// is the list's rows and never the filter: the box being typed in stays as
// it is. With scripts off the form is sent with Apply.
func TestAFilterIsSentOnlyItsList(t *testing.T) {
	b, pages := railPages(t)
	for target, path := range map[string]string{"tools": pages[5], "accounts": pages[9], "calls": "/@root/calls?q=echo", "connections": "/@root/connections"} {
		_, whole := b.get(path)
		// The filter asks as it is typed, for the rows.
		require.Contains(t, whole, `hx-trigger="submit, input changed delay:300ms from:find [type=search]`, path)
		require.Contains(t, whole, `" hx-sync="this:replace" hx-target="#`+target+`-rows" hx-select="#`+target+`-rows"`, path)
		require.Contains(t, whole, `<noscript><button type="submit" class="button quiet">Apply</button></noscript>`, path)
		require.Equal(t, 1, strings.Count(whole, `id="`+target+`-rows"`), path)
		form, rows := strings.Index(whole, `class="filters"`), strings.Index(whole, `id="`+target+`-rows"`)
		closed := strings.Index(whole[form:], "</form>") + form
		require.Less(t, closed, rows, "%s: the filter is inside what it replaces", path)
		// It is answered with the same part, of which htmx takes the rows.
		_, asRows := b.htmx(target + "-rows").get(path)
		_, asPart := b.htmx(target).get(path)
		require.Equal(t, asPart, asRows, path)

		resp, list := b.htmx(target).get(path)
		require.Equal(t, http.StatusOK, resp.code, path)
		require.True(t, strings.HasPrefix(strings.TrimSpace(list), `<section class="unit" id="`+target+`">`), "%s: %.80s", path, list)
		require.Equal(t, 1, strings.Count(list, "<section"), path)
		require.NotContains(t, list, "<title>", path)
		require.Contains(t, whole, strings.TrimSpace(list), "%s shows another list to htmx", path)
	}
}

// Rule: a refused form answers htmx as it answers a browser: the page
// again, saying why, as the part that goes in the main region.
func TestARefusedFormAnswersHTMXWithThePageAgain(t *testing.T) {
	b, pages := railPages(t)
	connections := pages[3]
	resp, part := b.htmx("main").post(connections, "csrf", b.csrf(connections), "name", "Not A Name", "address", "https://mcp.example.com/mcp", "auth", "none")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.True(t, strings.HasPrefix(part, "<title>"), "%.80s", part)
	require.Contains(t, part, `class="flash err"`)
	require.Contains(t, part, `value="Not A Name"`, "the form keeps what was typed")
	require.Equal(t, "false", resp.header.Get("HX-Push-Url"), "the address stays the page's own")

	// A form whose answer shows another page says where that page is.
	resp, _ = b.htmx("main").post(connections, "csrf", b.csrf(connections), "name", "meta", "address", "http://169.254.169.254/latest", "auth", "none")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Equal(t, connections+"/meta", resp.header.Get("HX-Push-Url"))
}
