package ui_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
)

// Rule: the Calls page of a shared namespace says it holds everybody's
// calls and whose it is narrowed to, and a person's own says neither. A
// narrowing by person is kept while the list is narrowed further.
func TestCallsOfASharedNamespaceCanBeNarrowedToOnePerson(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	_, err := env.Auth.MakeNamespace(t.Context(), "team", pat.ID, false)
	require.NoError(t, err)
	b := newBrowser(t, site(t, env))
	b.signIn("pat", authtest.Password)

	resp, body := b.get("/@team/calls")
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, "Every call made through this namespace is here")
	require.NotContains(t, body, "Calls made for")
	_, body = b.get("/@team/calls?by=Sam")
	require.Contains(t, body, `Calls made for <code>sam</code>.`)
	require.Contains(t, body, `<a href="/@team/calls" hx-target="#calls" hx-swap="outerHTML">Show everybody's</a>`)
	require.Contains(t, body, `<input type="hidden" name="by" value="sam">`, "narrowing by tool keeps whose calls are shown")
	_, body = b.get("/@team/calls?by=sam&q=echo")
	require.Contains(t, body, `<a href="/@team/calls?q=echo" hx-target="#calls" hx-swap="outerHTML">Show everybody's</a>`)

	_, body = b.get("/@pat/calls")
	require.NotContains(t, body, "Every call made through this namespace is here")
}
