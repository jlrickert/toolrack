package ui

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/gateway"
)

func TestAgentAddress(t *testing.T) {
	plain := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://tools.example.com:8080/", nil)
	secure := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://tools.example.com/", nil)
	secure.TLS = &tls.ConnectionState{}

	// The configured address wins, with or without a slash at its end.
	require.Equal(t, "https://mcp.example.com"+api.MCPPath, agentAddress("https://mcp.example.com", plain))
	require.Equal(t, "https://mcp.example.com/rack"+api.MCPPath, agentAddress("https://mcp.example.com/rack/", plain))
	// Without one, the address the request came to.
	require.Equal(t, "http://tools.example.com:8080"+api.MCPPath, agentAddress("", plain))
	require.Equal(t, "https://tools.example.com"+api.MCPPath, agentAddress("", secure))
}

func TestEveryNoticeHasAKeyAndAText(t *testing.T) {
	require.NotEmpty(t, notices)
	for key, n := range notices {
		require.Regexp(t, `^[a-z]+(-[a-z]+)*$`, key, "a key goes in an address")
		require.Equal(t, key, n.key)
		require.NotEmpty(t, n.text, key)
	}
	require.True(t, notices[noticeModesStale.key].warn)
	require.Panics(t, func() { newNotice(noticeUserCreated.key, "again") }, "a key names one notice")
}

func TestViewShowsOnlyKnownNotices(t *testing.T) {
	h := &handler{}
	at := func(query string) view {
		return h.view(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/account"+query, nil), "Account")
	}
	v := at("?notice=" + noticeSessions.key)
	require.Equal(t, noticeSessions.text, v.Notice)
	require.Empty(t, v.Warning)

	v = at("?notice=" + noticeModesStale.key)
	require.Equal(t, noticeModesStale.text, v.Warning)
	require.Empty(t, v.Notice)

	// An address never carries text to display.
	for _, query := range []string{"", "?notice=", "?notice=no-such-notice", "?notice=%3Cb%3EHello", "?warning=" + noticeModesStale.key} {
		v = at(query)
		require.Empty(t, v.Notice+v.Warning+v.Error, query)
	}
}

func TestRedirectNotice(t *testing.T) {
	for to, want := range map[string]string{
		"/account":                 "/account?notice=sessions",
		"/connections/4?state=new": "/connections/4?state=new&notice=sessions",
	} {
		rec := httptest.NewRecorder()
		redirectNotice(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil), to, noticeSessions)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		require.Equal(t, want, rec.Header().Get("Location"))
	}
}

func TestOnlyErrorsWrittenForAPersonAreShown(t *testing.T) {
	require.Equal(t, "Too short.", userText(auth.UserError("Too short.")))
	require.Equal(t, "Too short.", userText(fmt.Errorf("saving: %w", gateway.UserError("Too short."))))
	require.Equal(t, "Too short.", userText(&auth.PasswordError{Reason: "Too short."}))
	require.Empty(t, userText(nil))
	require.Empty(t, userText(errors.New(`pq: relation "users" does not exist`)))
}

func TestRailMarksThePageOrItsParent(t *testing.T) {
	h := &handler{nav: []navGroup{{Title: "Instance", Items: []navItem{{Title: "Status", URL: adminPath}, {Title: "Users", URL: usersPath}}}}}
	current := func(v view) map[string]string {
		out := map[string]string{}
		for _, g := range v.Nav {
			for _, item := range g.Items {
				out[item.URL] = item.Current
			}
		}
		return out
	}
	list := httptest.NewRequestWithContext(t.Context(), http.MethodGet, usersPath, nil)
	one := httptest.NewRequestWithContext(t.Context(), http.MethodGet, usersPath+"/7", nil)

	require.Equal(t, map[string]string{adminPath: "", usersPath: "page"}, current(h.adminView(list, "Users", usersPath)))
	require.Equal(t, map[string]string{adminPath: "", usersPath: "true"}, current(h.adminView(one, "sam", usersPath)))
	// Marking one request's rail leaves the next one's alone.
	require.Equal(t, map[string]string{adminPath: "page", usersPath: ""}, current(h.adminView(
		httptest.NewRequestWithContext(t.Context(), http.MethodGet, adminPath, nil), "Status", adminPath)))
	require.Empty(t, h.nav[0].Items[1].Current)
}

func TestOptions(t *testing.T) {
	require.Equal(t, []option{{"", "Any", false}, {"admin", "Administrator", true}, {"user", "User", false}},
		options("admin", "", "Any", "admin", "Administrator", "user", "User"))
	// A value that is not a choice selects nothing.
	for _, o := range options("owner", "", "Any", "admin", "Administrator") {
		require.False(t, o.Selected)
	}
}

func TestShort(t *testing.T) {
	require.Equal(t, "one two", short("  one\n\ttwo ", 20))
	require.Equal(t, "héllo…", short("héllo wörld", 5))
	require.Equal(t, "héllo", short("héllo", 5))
}
