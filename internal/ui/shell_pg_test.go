package ui_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/ui"
)

// Rule: a namespace's pages are one list. Every page in it has an address
// under the namespace's name and an entry in the rail, on every page, and
// a server without a gateway has neither for the pages that need one.
func TestEveryNamespacePageHasAnAddressAndARailEntry(t *testing.T) {
	for _, tools := range []bool{true, false} {
		env := authtest.New(t)
		env.User(t, "pat", false)
		base := siteWith(t, env, nil)
		if tools {
			base = site(t, env)
		}
		b := newBrowser(t, base)
		b.signIn("pat", authtest.Password)

		pages := ui.NamespacePages(tools)
		require.NotEmpty(t, pages)
		for _, p := range pages {
			path := "/@pat" + p.Path
			resp, body := b.get(path)
			require.Equal(t, http.StatusOK, resp.code, path)
			require.Contains(t, body, "<h1>"+p.Title+"</h1>", path)
			require.Contains(t, body, `<summary><code>@pat</code></summary>`, "%s says which namespace it is in", path)
			require.Equal(t, 1, strings.Count(body, `aria-current="page"`), "%s is marked in the rail, once", path)
			// Every page lists every page.
			for _, other := range pages {
				entry := `<a href="/@pat` + other.Path + `"`
				if other.Path == p.Path {
					entry += ` aria-current="page"`
				}
				entry += ">" + other.Title
				if other.Planned {
					entry += ` <span class="planned">planned</span>`
				}
				require.Contains(t, body, entry+"</a>", "%s lists %s", path, other.Title)
			}
		}
		// The account is in no namespace, and its rail is the person's own.
		_, body := b.get("/account")
		require.Contains(t, body, `<a href="/@pat">Overview</a>`)

		// What this server does not have is not there to ask for.
		for _, p := range ui.NamespacePages(true) {
			found := false
			for _, have := range pages {
				found = found || have.Path == p.Path
			}
			if !found {
				resp, _ := b.get("/@pat" + p.Path)
				require.Equal(t, http.StatusNotFound, resp.code, p.Path)
				require.NotContains(t, body, `"/@pat`+p.Path+`"`)
			}
		}
	}
}

// Rule: nobody outside a namespace can tell it is there. Every page of
// another person's namespace answers as a namespace nobody has does, for
// an administrator of the service too.
func TestAnotherNamespacesPagesAreNotFound(t *testing.T) {
	env := authtest.New(t)
	env.User(t, "pat", false)
	env.User(t, "root", true)
	b := newBrowser(t, site(t, env))
	b.signIn("root", authtest.Password)

	for _, p := range ui.NamespacePages(true) {
		theirs, bodyTheirs := b.get("/@pat" + p.Path)
		nobodys, bodyNobodys := b.get("/@nobody" + p.Path)
		require.Equal(t, http.StatusNotFound, theirs.code, p.Path)
		require.Equal(t, http.StatusNotFound, nobodys.code, p.Path)
		require.Equal(t, bodyNobodys, bodyTheirs, p.Path)

		mine, _ := b.get("/@root" + p.Path)
		require.Equal(t, http.StatusOK, mine.code, p.Path)
	}
}

// Rule: a planned page says that it is not built and what it will hold. It
// shows nothing made up: no table and no form. Every page of a namespace
// is built today, so this holds whichever is added to the list as planned
// next.
func TestAPlannedPageSaysSoAndShowsNothingMadeUp(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	_, err := env.Auth.MakeNamespace(t.Context(), "team", pat.ID, false)
	require.NoError(t, err)
	b := newBrowser(t, site(t, env))
	b.signIn("pat", authtest.Password)

	for _, p := range ui.SharedNamespacePages(true) {
		if !p.Planned {
			continue
		}
		path := "/@team" + p.Path
		_, page := b.get(path)
		body := mainOf(t, path, page)
		require.Contains(t, body, `<p class="planned">Planned. This page is not built yet.</p>`, path)
		require.Contains(t, body, "What it will hold", path)
		for _, made := range []string{"<table", "<form", "<input", "<dl", "<button"} {
			require.NotContains(t, body, made, path)
		}
	}
}

// Rule: a shared namespace has the pages of sharing, and not the pages of
// what is a person's own; a person's own namespace has it the other way
// round. The rail of each lists its own pages and no other, and a page a
// namespace does not have is not found there.
func TestASharedNamespaceHasItsOwnPages(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	_, err := env.Auth.MakeNamespace(t.Context(), "team", pat.ID, false)
	require.NoError(t, err)
	b := newBrowser(t, site(t, env))
	b.signIn("pat", authtest.Password)

	own, shared := ui.NamespacePages(true), ui.SharedNamespacePages(true)
	has := func(pages []ui.NamespacePage, path string) bool {
		for _, p := range pages {
			if p.Path == path {
				return true
			}
		}
		return false
	}
	for _, in := range []struct {
		name          string
		pages, others []ui.NamespacePage
	}{{"pat", own, shared}, {"team", shared, own}} {
		_, overview := b.get("/@" + in.name)
		require.Contains(t, overview, `<summary><code>@`+in.name+`</code></summary>`)
		for _, p := range in.pages {
			path := "/@" + in.name + p.Path
			resp, body := b.get(path)
			require.Equal(t, http.StatusOK, resp.code, path)
			require.Contains(t, body, "<h1>"+p.Title+"</h1>", path)
			require.Contains(t, overview, `<a href="`+path+`"`, "the rail of @%s lists %s", in.name, p.Title)
		}
		for _, p := range in.others {
			if has(in.pages, p.Path) {
				continue
			}
			path := "/@" + in.name + p.Path
			require.NotContains(t, overview, `<a href="`+path+`"`, "the rail of @%s does not list %s", in.name, p.Title)
			if p.Planned {
				resp, _ := b.get(path)
				require.Equal(t, http.StatusNotFound, resp.code, path)
			}
		}
	}
	require.True(t, has(shared, "/members") && !has(own, "/members"))
	require.True(t, has(own, "/relays") && !has(shared, "/relays"))

	// The switcher lists both on every page, and where all of them are.
	for _, path := range []string{"/@pat", "/@team", "/account"} {
		_, body := b.get(path)
		for _, entry := range []string{`<code>@pat</code></a>`, `<code>@team</code></a>`, `<a href="/namespaces">All namespaces</a>`} {
			require.Contains(t, body, entry, path)
		}
	}
}
