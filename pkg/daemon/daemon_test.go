package daemon_test

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/go-chi/chi/v5"
	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/pkg/daemon"
)

// fakeExt is a downstream extension. It records what toolrackd hands it.
type fakeExt struct {
	name string
	env  *daemon.Env
}

func newFakeExt() *fakeExt { return &fakeExt{name: "fake"} }

func (e *fakeExt) Name() string { return e.name }

func (e *fakeExt) Migrations() fs.FS {
	return fstest.MapFS{"00001_init.sql": {Data: []byte(`-- +goose Up
CREATE SCHEMA fake_ext;
CREATE TABLE fake_ext.thing (id bigint PRIMARY KEY);

-- +goose Down
DROP SCHEMA fake_ext CASCADE;
`)}}
}

func (e *fakeExt) Init(_ context.Context, env daemon.Env) error {
	e.env = &env
	if env.Admin == nil {
		return nil
	}
	if err := env.Capabilities.Add("things"); err != nil {
		return err
	}
	if err := env.Capabilities.Retire("old-things"); err != nil {
		return err
	}
	if err := env.Pages.AddToAccount(daemon.Page{
		Path: "export", Title: "Fake export", Planned: true,
		Body: func(*http.Request) (template.HTML, error) { return "<p>fake account body</p>", nil },
	}); err != nil {
		return err
	}
	if err := env.Pages.AddToNamespace(daemon.Page{
		Title: "Fake usage",
		Body: func(r *http.Request) (template.HTML, error) {
			ns, ok := daemon.NamespaceFrom(r.Context())
			return template.HTML(fmt.Sprintf("<p>fake usage of %s personal=%t found=%t id=%t</p>", //nolint:gosec // escaped
				template.HTMLEscapeString(ns.Name), ns.Personal, ok, ns.ID != 0)), nil
		},
	}); err != nil {
		return err
	}
	return env.Admin.AddPage(daemon.AdminPage{
		Path:  "things",
		Title: "Fake things",
		Body: func(*http.Request) (template.HTML, error) {
			return "<p>fake page body</p>", nil
		},
	})
}

func (e *fakeExt) Routes(r chi.Router) {
	if e.env != nil && e.env.Auth != nil {
		r.With(e.env.Auth.RequireUser).Get("/fake/mine", mine)
	}
	r.Get("/fake", func(w http.ResponseWriter, req *http.Request) {
		// Proves the pool from Init is usable and the migration ran.
		var n int
		if err := e.env.DB.QueryRow(req.Context(), "SELECT count(*) FROM fake_ext.thing").Scan(&n); err != nil {
			http.Error(w, "query failed", http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprintf(w, "fake route: %d things", n)
	})
}

// mine answers with who is signed in. It sits behind RequireUser.
func mine(w http.ResponseWriter, req *http.Request) {
	u, _ := daemon.UserFrom(req.Context())
	_, _ = fmt.Fprintf(w, "%s admin=%t by-credential=%t", u.Username, u.Admin, u.ByCredential)
}

func (e *fakeExt) Commands(*toolkit.Runtime) []*cobra.Command {
	return []*cobra.Command{{
		Use: "fake",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), "fake command")
			return err
		},
	}}
}

func newRoot(t *testing.T, exts ...daemon.Extension) (*cobra.Command, *bytes.Buffer, *toolkit.Runtime) {
	t.Helper()
	rt, err := toolkit.NewTestRuntime(t.TempDir(), "/home/tester", "tester")
	require.NoError(t, err)
	root := daemon.NewRootCmd(rt, "test", exts...)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	return root, &out, rt
}

func TestVersion(t *testing.T) {
	root, out, _ := newRoot(t)
	root.SetArgs([]string{"version"})
	require.NoError(t, root.Execute())
	require.Equal(t, "toolrackd test\n", out.String())
}

func TestExtensionCommandIsRegistered(t *testing.T) {
	root, out, _ := newRoot(t, newFakeExt())
	root.SetArgs([]string{"fake"})
	require.NoError(t, root.Execute())
	require.Equal(t, "fake command\n", out.String())
}

func TestBadExtensionNamesAreRejected(t *testing.T) {
	for _, tc := range []struct {
		want string
		exts []daemon.Extension
	}{
		{"is invalid", []daemon.Extension{&fakeExt{name: "Not-Valid"}}},
		{"is invalid", []daemon.Extension{&fakeExt{name: "core"}}},
		{"is registered twice", []daemon.Extension{newFakeExt(), newFakeExt()}},
	} {
		// Every command fails, not only the ones that touch the database.
		for _, args := range [][]string{{"version"}, {"serve"}, {"migrate", "status"}} {
			root, _, _ := newRoot(t, tc.exts...)
			root.SetArgs(args)
			require.ErrorContains(t, root.Execute(), tc.want, args)
		}
	}
}

func TestServeAndMigrateNeedADatabaseURL(t *testing.T) {
	for _, args := range [][]string{{"serve"}, {"migrate", "up"}, {"migrate", "status"}} {
		root, _, _ := newRoot(t)
		root.SetArgs(args)
		err := root.Execute()
		require.ErrorContains(t, err, "TOOLRACK_DATABASE_URL", args)
	}
}

func TestAdminAddPageNeedsARunningInit(t *testing.T) {
	var none *daemon.Admin
	err := none.AddPage(daemon.AdminPage{Title: "Page", Body: func(*http.Request) (template.HTML, error) { return "", nil }})
	require.Error(t, err)
}
