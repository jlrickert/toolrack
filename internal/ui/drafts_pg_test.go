package ui_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// Rule: a person reads a draft on its page, where everything an agent or a
// server wrote is shown as text, sends it back with a note, applies the
// steps they leave ticked of the version they read, and discards one. A
// step that cannot run says why and has no tick. Another person's draft is
// not found.
func TestADraftIsReadAppliedAndDiscardedOnThePages(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	env.User(t, "sam", false)
	svc := newGateway(t, env)
	base := siteWith(t, env, svc)
	ctx := t.Context()
	upstream := mcptest.New(t)
	c := gatewaytest.Connect(t, svc, pat.NamespaceID, "notes", upstream)
	gatewaytest.SetMode(t, svc, c, gateway.ModeDraft, "echo")
	gatewaytest.SetMode(t, svc, c, gateway.ModeDirect, "fail")
	agent := gateway.Caller{UserID: pat.ID}

	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)
	resp, body := b.get("/@pat/drafts")
	require.Equal(t, http.StatusOK, resp.code)
	require.Contains(t, body, `<a href="/@pat/drafts" aria-current="page">Drafts</a>`)
	require.Contains(t, body, "No drafts yet.")
	requireNothingInline(t, "/@pat/drafts", body)

	d, err := svc.OpenDraft(ctx, pat.NamespaceID, 0, agent, `Tidy <b>up</b>`, `Two calls. <script>alert(1)</script>`)
	require.NoError(t, err)
	add := func(tool, args string) {
		_, _, err := svc.AddStep(ctx, pat.NamespaceID, 0, agent, d.ID, 0, tool, json.RawMessage(args))
		require.NoError(t, err)
	}
	add("notes__echo", `{"text":"<i>one</i>"}`)
	add("notes__echo", `{"text":"two"}`)
	add("notes__fail", `{}`)
	page := "/@pat/drafts/" + strconv.FormatInt(d.ID, 10)

	_, body = b.get("/@pat/drafts")
	require.Contains(t, body, `<a href="`+page+`">Tidy &lt;b&gt;up&lt;/b&gt;</a>`)
	require.Contains(t, body, `<td data-label="Steps" class="num">3</td>`)

	resp, body = b.get(page)
	require.Equal(t, http.StatusOK, resp.code)
	requireNothingInline(t, page, body)
	main := mainOf(t, page, body)
	require.Contains(t, main, "Tidy &lt;b&gt;up&lt;/b&gt;")
	require.Contains(t, main, "Two calls. &lt;script&gt;alert(1)&lt;/script&gt;")
	require.NotContains(t, main, "<script")
	require.NotContains(t, main, "<i>one</i>")
	require.Contains(t, main, `<span class="mode draft">draft</span>`)
	require.Contains(t, main, `<span class="mode direct">direct</span>`)
	require.Contains(t, main, "3 of 3 steps can run")
	require.NotContains(t, main, "hx-trigger")
	csrf := b.csrf(page)

	// Sent back, the note is on the page and is the agent's to read.
	resp, _ = b.post(page+"/note", "csrf", csrf, "note", "Leave out the second.")
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, page+"?notice=draft-noted", resp.header.Get("Location"))
	_, body = b.get(page)
	require.Contains(t, body, ">Leave out the second.</textarea>")

	// A tool turned off since has no tick, and says why.
	gatewaytest.SetMode(t, svc, c, gateway.ModeOff, "fail")
	_, body = b.get(page)
	require.Contains(t, body, "The tool is off in this rack. It will not run.")
	require.Contains(t, body, "2 of 3 steps can run, 1 cannot.")
	read, steps, err := svc.Draft(ctx, pat.NamespaceID, d.ID)
	require.NoError(t, err)
	tick := func(i int) string { return strconv.FormatInt(steps[i].ID, 10) }
	require.Contains(t, body, `id="step-`+tick(0)+`" name="step" value="`+tick(0)+`" form="apply-form" checked>`)
	require.NotContains(t, body, `id="step-`+tick(2)+`"`)

	// The version the page showed is the one applied. An older one is
	// refused, with the draft as it is now, and nothing runs.
	resp, body = b.post(page+"/apply", "csrf", csrf, "version", strconv.Itoa(read.Version-1), "step", tick(0))
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, `role="alert"`)
	require.Empty(t, upstream.Calls())
	// Nothing ticked is nothing to apply.
	resp, _ = b.post(page+"/apply", "csrf", csrf, "version", strconv.Itoa(read.Version))
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Empty(t, upstream.Calls())

	// Applied with the second step unticked: the first runs, and no other.
	resp, _ = b.post(page+"/apply", "csrf", csrf, "version", strconv.Itoa(read.Version), "step", tick(0))
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, page+"?notice=draft-applying", resp.header.Get("Location"))
	require.Eventually(t, func() bool {
		now, _, err := svc.Draft(ctx, pat.NamespaceID, d.ID)
		require.NoError(t, err)
		return now.State == gateway.DraftApplied
	}, 10*time.Second, 5*time.Millisecond)
	require.Len(t, upstream.Calls(), 1)
	_, body = b.get(page)
	main = mainOf(t, page, body)
	require.Contains(t, main, `<span class="state ok">ran</span>`)
	require.Contains(t, main, `<span class="state">left out</span>`)
	require.Contains(t, main, "&lt;i&gt;one&lt;/i&gt;")
	require.NotContains(t, main, "<form")
	require.NotContains(t, main, "hx-trigger")
	_, body = b.get("/@pat/calls")
	require.Contains(t, body, `<a href="`+page+`">a draft you applied</a>`)
	// What is closed stays closed.
	resp, _ = b.post(page+"/discard", "csrf", csrf)
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)

	// Another draft is discarded, and leaves the list of open ones.
	other, err := svc.OpenDraft(ctx, pat.NamespaceID, 0, agent, "Another", "")
	require.NoError(t, err)
	otherPage := "/@pat/drafts/" + strconv.FormatInt(other.ID, 10)
	_, body = b.get(otherPage)
	require.Contains(t, body, "This draft has no steps yet.")
	require.NotContains(t, body, `commandfor="apply"`)
	resp, _ = b.post(otherPage+"/discard", "csrf", csrf)
	require.Equal(t, http.StatusSeeOther, resp.code)
	require.Equal(t, "/@pat/drafts?notice=draft-discarded", resp.header.Get("Location"))
	_, body = b.get("/@pat/drafts?state=open")
	require.NotContains(t, body, otherPage)
	_, body = b.get("/@pat/drafts?state=discarded")
	require.Contains(t, body, otherPage)

	// Without the session's token nothing is done, and a draft that is not
	// there, or is another person's, is not found.
	resp, _ = b.post(page+"/note", "note", "x")
	require.Equal(t, http.StatusForbidden, resp.code)
	for _, path := range []string{"/@pat/drafts/999999", "/@pat/drafts/abc", "/@sam/drafts/" + strconv.FormatInt(d.ID, 10)} {
		resp, _ = b.get(path)
		require.Equal(t, http.StatusNotFound, resp.code, path)
	}
	sam := newBrowser(t, base)
	sam.signIn("sam", authtest.Password)
	resp, _ = sam.get(page)
	require.Equal(t, http.StatusNotFound, resp.code)
	resp, _ = sam.post(page+"/apply", "csrf", sam.csrf("/@sam/drafts"), "version", "1")
	require.Equal(t, http.StatusNotFound, resp.code)
}
