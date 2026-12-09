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
