package ui_test

import (
	"fmt"
	"html/template"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/ui"
)

// usagePages are what an extension adds for the people who use toolrack: a
// page on the account, and two on every namespace, one of them planned and
// under a heading of its own.
func usagePages() []ui.Page {
	return []ui.Page{
		{Extension: "usage", Place: ui.InAccount, Path: "export", Title: "Export", Body: func(*http.Request) (template.HTML, error) {
			return "<p>account page body</p>", nil
		}},
		{Extension: "usage", Place: ui.InNamespace, Title: "Usage", Body: func(r *http.Request) (template.HTML, error) {
			ns, ok := ui.NamespaceFrom(r.Context())
			return template.HTML(fmt.Sprintf("<p>namespace %s personal=%t found=%t</p>", template.HTMLEscapeString(ns.Name), ns.Personal, ok)), nil //nolint:gosec // escaped
		}},
		{Extension: "usage", Place: ui.InNamespace, Path: "limits", Title: "Limits", Group: "Reports", Planned: true, Body: func(*http.Request) (template.HTML, error) {
			return "<p>what limits will hold</p>", nil
		}},
	}
}

// Rule: an extension's page on an account or a namespace is for a person
// signed in with a browser, administrator or not. It sits in the shell
// like any page, whole or as a part, and a namespace's page is told which
// namespace the core opened for whoever asked.
func TestAnExtensionsPagesAreForWhoeverIsSignedIn(t *testing.T) {
	env := authtest.New(t)
	env.User(t, "pat", false)
	b := newBrowser(t, siteWith(t, env, nil, usagePages()...))

	// Nobody is signed in: the browser is sent to sign in.
	for _, path := range []string{"/account/ext/usage/export", "/@pat/ext/usage"} {
		resp, _ := b.get(path)
		require.Equal(t, http.StatusSeeOther, resp.code, path)
	}
	b.signIn("pat", authtest.Password)

	resp, body := b.get("/@pat/ext/usage")
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, "<h1>Usage</h1>")
	require.Contains(t, body, "<p>namespace pat personal=true found=true</p>")
	require.Contains(t, body, `<a href="/@pat/ext/usage" aria-current="page">Usage</a>`)
	require.Contains(t, body, `<a href="/@pat/ext/usage/limits">Limits <span class="planned">planned</span></a>`)
	require.NotContains(t, body, "Planned. This page is not built yet.")
	// An entry sits under the heading its page names, or the extension's name.
	require.Contains(t, body, `<h2>usage</h2>`)
	require.Contains(t, body, `<h2>Reports</h2>`)

	// Every page of the namespace lists the extension's.
	_, body = b.get("/@pat")
	require.Contains(t, body, `<a href="/@pat/ext/usage">Usage</a>`)

	// A planned page says so under its heading.
	resp, body = b.get("/@pat/ext/usage/limits")
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, "Planned. This page is not built yet.")
	require.Contains(t, body, "<p>what limits will hold</p>")

	// The account's page is reached from the account page, whose rail
	// entry stays marked.
	_, body = b.get("/account")
	require.Contains(t, body, `<a href="/account/ext/usage/export">Export</a>`)
	resp, body = b.get("/account/ext/usage/export")
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, "<p>account page body</p>")
	require.Contains(t, body, `<a href="/account" aria-current="true">Account</a>`)
	require.Contains(t, body, `<p class="crumbs"><a href="/account">Your account</a></p>`)

	// Asked by htmx, each is a part: no layout around it.
	for path, want := range map[string]string{
		"/@pat/ext/usage":           "<p>namespace pat personal=true found=true</p>",
		"/account/ext/usage/export": "<p>account page body</p>",
	} {
		resp, body = b.htmx("main").get(path)
		require.Equal(t, http.StatusOK, resp.code, path)
		require.Contains(t, body, want, path)
		require.NotContains(t, body, "<html", path)
	}

	// Neither is under /admin, where only an administrator's pages are.
	resp, _ = b.get("/admin/ext/usage")
	require.NotEqual(t, http.StatusOK, resp.code)
}

// Rule: an extension's namespace page never finds a namespace itself. A
// namespace the person is not in answers as one nobody has, before the
// extension is asked for anything, for an administrator too.
func TestAnExtensionsNamespacePageIsNotFoundOutsideTheNamespace(t *testing.T) {
	env := authtest.New(t)
	env.User(t, "pat", false)
	env.User(t, "root", true)
	asked := 0
	pages := []ui.Page{{Extension: "usage", Place: ui.InNamespace, Title: "Usage", Body: func(*http.Request) (template.HTML, error) {
		asked++
		return "<p>body</p>", nil
	}}}
	b := newBrowser(t, siteWith(t, env, nil, pages...))
	b.signIn("root", authtest.Password)

	theirs, bodyTheirs := b.get("/@pat/ext/usage")
	nobodys, bodyNobodys := b.get("/@nobody/ext/usage")
	require.Equal(t, http.StatusNotFound, theirs.code)
	require.Equal(t, http.StatusNotFound, nobodys.code)
	require.Equal(t, bodyNobodys, bodyTheirs)
	require.Zero(t, asked, "the extension is not asked about a namespace the person cannot open")

	resp, _ := b.get("/@root/ext/usage")
	require.Equal(t, http.StatusOK, resp.code)
	require.Equal(t, 1, asked)
}

// Rule: a page is for a browser. An access token and the CLI's sign-in are
// refused at an extension's account and namespace pages.
func TestAnExtensionsPagesRefuseATokenAndTheCLI(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	token, _, err := env.Auth.CreateToken(t.Context(), pat.ID, "agent", 0)
	require.NoError(t, err)
	signIn, _ := env.CLISignIn(t, pat.ID, "laptop")
	base := siteWith(t, env, nil, usagePages()...)

	for _, path := range []string{"/account/ext/usage/export", "/@pat/ext/usage", "/@pat/ext/usage/limits"} {
		for _, plain := range []string{token, signIn} {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+path, nil)
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer "+plain)
			resp, body := newBrowser(t, base).do(req)
			require.Equal(t, http.StatusForbidden, resp.code, path)
			require.NotContains(t, body, "body", path)
		}
	}
}
