package ui_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/gateway/gatewaytest"
	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

// Rule: a person sets a tool to custom on the page of its connection in a
// rack, with a rule in the field beside it. A rule that cannot be used is
// refused in words with the form as they filled it in, and nothing is
// saved. A rule is shown as text.
func TestAToolIsSetToCustomWithARuleOnThePage(t *testing.T) {
	env := authtest.New(t)
	pat := env.User(t, "pat", false)
	svc := newGateway(t, env)
	base := siteWith(t, env, svc)
	ctx := t.Context()
	upstream := mcptest.New(t)
	c := gatewaytest.Connect(t, svc, pat.NamespaceID, "notes", upstream)
	gatewaytest.Include(t, svc, c, 0, gateway.ModeOff)
	echo := gatewaytest.Tool(t, svc, c, "echo")
	id := strconv.FormatInt(echo.ID, 10)
	page := "/@pat/racks/default/connections/notes"

	b := newBrowser(t, base)
	b.signIn("pat", authtest.Password)
	resp, body := b.get(page)
	require.Equal(t, http.StatusOK, resp.code)
	requireNothingInline(t, page, body)
	require.Contains(t, body, `<option value="custom">custom, by its rule</option>`)
	require.Contains(t, body, `id="rule-`+id+`" name="rule-`+id+`"`)
	require.Contains(t, body, `<label for="rule-`+id+`" class="visually-hidden">Rule of echo</label>`)
	// A connection does not start at custom.
	resp, _ = b.post(page+"/start", "csrf", b.csrf(page), "mode", "custom")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	csrf := b.csrf(page)
	save := func(mode, rule string) (answer, string) {
		return b.post(page+"/modes", "csrf", csrf, "mode-"+id, mode, "hash-"+id, echo.Hash, "rule-"+id, rule)
	}

	// Custom with no rule, and with one that is not true or false.
	resp, body = save("custom", "")
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, "A tool set to custom needs a rule")
	rule := `string("<b>")`
	resp, body = save("custom", rule)
	require.Equal(t, http.StatusUnprocessableEntity, resp.code)
	require.Contains(t, body, `role="alert"`)
	require.Contains(t, body, `<option value="custom" selected>custom, by its rule</option>`, "the form is as it was filled in")
	require.Contains(t, body, `value="string(&#34;&lt;b&gt;&#34;)"`)
	require.NotContains(t, body, `"<b>"`)
	require.Equal(t, gateway.ModeOff, gatewaytest.Tool(t, svc, c, "echo").Mode)

	resp, _ = save("custom", `args.environment == "devel"`)
	require.Equal(t, http.StatusSeeOther, resp.code)
	saved := gatewaytest.Tool(t, svc, c, "echo")
	require.Equal(t, gateway.ModeCustom, saved.Mode)
	require.Equal(t, `args.environment == "devel"`, saved.Rule)
	_, body = b.get(page)
	require.Contains(t, body, `<option value="custom" selected>custom, by its rule</option>`)
	require.Contains(t, body, `value="args.environment == &#34;devel&#34;"`)
	require.Contains(t, body, "For 1 custom, a rule decides call by call.")
	_, body = b.get(page + "?state=custom")
	require.Contains(t, body, `<code>echo</code>`)
	require.NotContains(t, body, `<code>fail</code>`)
	_, body = b.get("/@pat/racks/default")
	require.Contains(t, body, `<td data-label="Custom" class="num">1</td>`)

	// The rule decides, call by call.
	by := gateway.Caller{UserID: pat.ID}
	res, err := svc.Call(ctx, pat.NamespaceID, 0, by, "notes__echo", json.RawMessage(`{"environment":"devel"}`))
	require.NoError(t, err)
	require.False(t, res.IsError)
	res, err = svc.Call(ctx, pat.NamespaceID, 0, by, "notes__echo", json.RawMessage(`{"environment":"production"}`))
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Len(t, upstream.Calls(), 1)
	_, body = b.get("/@pat/calls?outcome=drafted")
	require.Contains(t, body, "not run: it needs a draft")

	// Another mode forgets the rule, even with the field still filled.
	resp, _ = save("direct", `args.environment == "devel"`)
	require.Equal(t, http.StatusSeeOther, resp.code)
	saved = gatewaytest.Tool(t, svc, c, "echo")
	require.Equal(t, gateway.ModeDirect, saved.Mode)
	require.Empty(t, saved.Rule)
}
