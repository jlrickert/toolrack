package daemon

import (
	"html/template"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAdminAddPageValidates(t *testing.T) {
	reg := &adminRegistry{}
	a := &Admin{ext: "billing", reg: reg}
	body := func(*http.Request) (template.HTML, error) { return "", nil }

	require.NoError(t, a.AddPage(AdminPage{Title: "Overview", Body: body}))
	require.NoError(t, a.AddPage(AdminPage{Path: "invoices", Title: "Invoices", Body: body}))
	require.ErrorContains(t, a.AddPage(AdminPage{Path: "invoices", Title: "Again", Body: body}), "already registered")
	require.ErrorContains(t, a.AddPage(AdminPage{Path: "a/b", Title: "Nested", Body: body}), "invalid")
	require.ErrorContains(t, a.AddPage(AdminPage{Path: "x", Body: body}), "title")
	require.ErrorContains(t, a.AddPage(AdminPage{Path: "y", Title: "No body"}), "Body")

	// Another extension may use the same path: each has its own prefix.
	other := &Admin{ext: "audit", reg: reg}
	require.NoError(t, other.AddPage(AdminPage{Path: "invoices", Title: "Invoices", Body: body}))
	require.Len(t, reg.pages, 3)
	require.Equal(t, "/admin/ext/audit/invoices", reg.pages[2].URL())

	reg.sealed = true
	require.ErrorContains(t, a.AddPage(AdminPage{Path: "late", Title: "Late", Body: body}), "Init")
}

func TestPagesAreAddedToTheirPlace(t *testing.T) {
	reg := &adminRegistry{}
	p := &Pages{ext: "usage", reg: reg}
	body := func(*http.Request) (template.HTML, error) { return "", nil }

	// The account, every namespace and the admin interface each have the
	// extension's prefix to themselves.
	require.NoError(t, p.AddToAccount(Page{Path: "export", Title: "Export", Body: body}))
	require.NoError(t, p.AddToNamespace(Page{Path: "export", Title: "Export", Group: "Reports", Planned: true, Body: body}))
	require.NoError(t, (&Admin{ext: "usage", reg: reg}).AddPage(AdminPage{Path: "export", Title: "Export", Body: body}))
	require.ErrorContains(t, p.AddToAccount(Page{Path: "export", Title: "Again", Body: body}), "already registered")
	require.ErrorContains(t, p.AddToNamespace(Page{Path: "a/b", Title: "Nested", Body: body}), "invalid")
	require.ErrorContains(t, p.AddToNamespace(Page{Path: "x", Body: body}), "title")
	require.ErrorContains(t, p.AddToAccount(Page{Path: "y", Title: "No body"}), "Body")

	require.Len(t, reg.pages, 3)
	require.Equal(t, "/account/ext/usage/export", reg.pages[0].URL())
	require.Equal(t, "/@pat/ext/usage/export", reg.pages[1].In("pat"))
	require.True(t, reg.pages[1].Planned)
	require.Equal(t, "Reports", reg.pages[1].Group)

	reg.sealed = true
	require.ErrorContains(t, p.AddToNamespace(Page{Path: "late", Title: "Late", Body: body}), "Init")
	require.Error(t, (*Pages)(nil).AddToAccount(Page{Title: "None", Body: body}))
}
