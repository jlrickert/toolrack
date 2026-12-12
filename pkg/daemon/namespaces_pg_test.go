package daemon_test

import (
	"context"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/testutil"
	"github.com/jlrickert/toolrack/pkg/daemon"
)

// gatingExt is an extension that is asked before a shared namespace grows.
type gatingExt struct {
	env     *daemon.Env
	made    []daemon.NewNamespace
	invited []daemon.SharedNamespace
}

const noSuchName = "No namespace is made with that name here."

func (*gatingExt) Name() string                               { return "gating" }
func (*gatingExt) Migrations() fs.FS                          { return nil }
func (*gatingExt) Routes(chi.Router)                          {}
func (*gatingExt) Commands(*toolkit.Runtime) []*cobra.Command { return nil }

func (e *gatingExt) Init(_ context.Context, env daemon.Env) error {
	e.env = &env
	return env.Namespaces.Gate(daemon.NamespaceGate{
		Make: func(_ context.Context, n daemon.NewNamespace) error {
			e.made = append(e.made, n)
			if n.Name == "closed" {
				return daemon.Refuse(noSuchName)
			}
			return nil
		},
		Invite: func(_ context.Context, n daemon.SharedNamespace, _ int64) error {
			e.invited = append(e.invited, n)
			return nil
		},
	})
}

// Rule: an extension is asked before a shared namespace is made and before
// somebody is invited to one, and its no is shown in its own words. It
// freezes a shared namespace and thaws it, and is told how many a
// namespace holds. A gate is registered from Init and at no other time.
func TestAnExtensionGatesAndFreezesSharedNamespaces(t *testing.T) {
	dbURL := testutil.NewDB(t)
	ext := &gatingExt{}
	exts := []daemon.Extension{ext}
	_, err := run(t, t.Context(), dbURL, exts, "migrate", "up")
	require.NoError(t, err)

	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	root, _, rt := newRoot(t, exts...)
	require.NoError(t, rt.Set("TOOLRACK_DATABASE_URL", dbURL))
	require.NoError(t, rt.Set("TOOLRACK_BOOTSTRAP_ADMIN_USER", "root"))
	require.NoError(t, rt.Set("TOOLRACK_BOOTSTRAP_ADMIN_PASSWORD", "first password here"))
	root.SetArgs([]string{"serve", "--addr", addr})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()
	defer func() {
		cancel()
		require.NoError(t, <-done)
	}()

	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	send := func(method, path string, form url.Values) (int, string) {
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		req, err := http.NewRequestWithContext(context.Background(), method, "http://"+addr+path, body)
		require.NoError(t, err)
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, ""
		}
		defer func() { _ = resp.Body.Close() }()
		text, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(text)
	}
	require.Eventually(t, func() bool {
		code, _ := send(http.MethodGet, "/healthz", nil)
		return code == http.StatusOK
	}, 10*time.Second, 20*time.Millisecond)

	// The first administrator signs in and chooses a password.
	code, _ := send(http.MethodPost, "/login", url.Values{"username": {"root"}, "password": {"first password here"}})
	require.Equal(t, http.StatusSeeOther, code)
	_, page := send(http.MethodGet, "/account/password", nil)
	token := csrfField.FindStringSubmatch(page)
	require.NotNil(t, token)
	code, _ = send(http.MethodPost, "/account/password", url.Values{
		"csrf": {token[1]}, "current": {"first password here"}, "new": {"second password here"}, "confirm": {"second password here"},
	})
	require.Equal(t, http.StatusSeeOther, code)
	_, page = send(http.MethodGet, "/namespaces", nil)
	csrf := csrfField.FindStringSubmatch(page)
	require.NotNil(t, csrf)

	// A gate is registered from Init, and needs a question.
	require.Error(t, ext.env.Namespaces.Gate(daemon.NamespaceGate{Make: func(context.Context, daemon.NewNamespace) error { return nil }}))

	// The extension is asked before a namespace is made, and its no is
	// what the person reads.
	code, page = send(http.MethodPost, "/namespaces", url.Values{"csrf": {csrf[1]}, "name": {"closed"}})
	require.Equal(t, http.StatusUnprocessableEntity, code)
	require.Contains(t, page, noSuchName)
	_, ok, err := ext.env.Namespaces.ByName(t.Context(), "closed")
	require.NoError(t, err)
	require.False(t, ok)
	code, _ = send(http.MethodPost, "/namespaces", url.Values{"csrf": {csrf[1]}, "name": {"team"}})
	require.Equal(t, http.StatusSeeOther, code)
	person, ok, err := ext.env.People.ByUsername(t.Context(), "root")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []daemon.NewNamespace{
		{Name: "closed", OwnerID: person.ID, MakerID: person.ID},
		{Name: "team", OwnerID: person.ID, MakerID: person.ID},
	}, ext.made)

	// It is told how many a namespace holds, and is asked before an
	// invitation.
	team, ok, err := ext.env.Namespaces.ByName(t.Context(), "team")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, daemon.SharedNamespace{ID: team.ID, Name: "team", Members: 1}, team)
	code, _ = send(http.MethodPost, "/@team/members/invite", url.Values{"csrf": {csrf[1]}, "username": {"somebody"}, "role": {"member"}})
	require.Equal(t, http.StatusSeeOther, code)
	require.Equal(t, []daemon.SharedNamespace{team}, ext.invited)
	same, ok, err := ext.env.Namespaces.ByID(t.Context(), team.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 1, same.Invitations)
	_, ok, err = ext.env.Namespaces.ByName(t.Context(), "root")
	require.NoError(t, err)
	require.False(t, ok, "a person's own namespace is not a shared one")

	// It freezes the namespace, which then says so and takes no change,
	// and thaws it.
	require.NoError(t, ext.env.Namespaces.Freeze(t.Context(), team.ID))
	require.NoError(t, ext.env.Namespaces.Freeze(t.Context(), team.ID), "freezing twice changes nothing")
	same, _, err = ext.env.Namespaces.ByID(t.Context(), team.ID)
	require.NoError(t, err)
	require.True(t, same.Frozen)
	code, page = send(http.MethodGet, "/@team", nil)
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, page, "This namespace is frozen.")
	code, _ = send(http.MethodPost, "/@team/members/invite", url.Values{"csrf": {csrf[1]}, "username": {"another"}, "role": {"member"}})
	require.Equal(t, http.StatusUnprocessableEntity, code)
	require.NoError(t, ext.env.Namespaces.Thaw(t.Context(), team.ID))
	_, page = send(http.MethodGet, "/@team", nil)
	require.NotContains(t, page, "This namespace is frozen.")
	require.ErrorIs(t, ext.env.Namespaces.Freeze(t.Context(), person.ID+100000), daemon.ErrNoNamespace)
}
