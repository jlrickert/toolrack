package ui_test

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// helpOpening is the "?" of a section and the opening of what it shows.
var helpOpening = regexp.MustCompile(`<div class="help">\s*<button type="button" popovertarget="([a-z-]+)" aria-label="About ([^"]+)">\?</button>\s*<div id="([a-z-]+)" popover>`)

// explanations returns what each "?" of a page opens, by its id, after
// checking that each is where and how a section's explanation is written.
func explanations(t *testing.T, path, body string) map[string]string {
	t.Helper()
	found := map[string]string{}
	require.Equal(t, strings.Count(body, `class="help"`), len(helpOpening.FindAllString(body, -1)), "%s: every help is a named button and its popover", path)
	for _, at := range helpOpening.FindAllStringSubmatchIndex(body, -1) {
		target, id := body[at[2]:at[3]], body[at[6]:at[7]]
		require.Equal(t, target, id, "%s: the button opens its own explanation", path)
		require.NotContains(t, found, id, "%s: an id is used once", path)
		before := body[:at[0]]
		// Beside a section's heading, or beside the title of a page that is one list.
		if head := strings.LastIndex(before, `class="page-head"`); head < 0 || strings.Contains(before[head:], "</header>") {
			require.Greater(t, strings.LastIndex(before, `class="unit-label"`), strings.LastIndex(before, `class="unit-body"`), "%s: %s is beside its section's heading", path, id)
		}
		text := body[at[1]:]
		end := strings.Index(text, "</div>")
		require.Positive(t, end, path)
		require.Contains(t, text[:end], "<p>", "%s: %s says something", path, id)
		require.NotContains(t, text[:end], `class="hint"`, "%s: %s", path, id)
		found[id] = text[:end]
	}
	return found
}

// Rule: what a section is, is said behind the "?" beside its heading, and
// not under it. The words are still in the page, for a browser without
// scripts and for a screen reader, in a popover the button names.
func TestASectionExplainsItselfBehindItsQuestionMark(t *testing.T) {
	b, pages := railPages(t)
	said := map[string]map[string]string{}
	for _, path := range append(pages, "/@root/relays", "/@root/drafts") {
		resp, body := b.get(path)
		require.Equal(t, http.StatusOK, resp.code, path)
		said[path] = explanations(t, path, body)
		requireNothingInline(t, path, body)
	}
	for _, want := range []struct{ path, id, text string }{
		{"/@root", "about-direct", "Direct is how many of a connection's tools"},
		{"/@root", "about-agents", "Either way the agent acts as you"},
		{"/@root/connections", "about-connections", "A connection is an MCP server that toolrack reaches for you."},
		{"/@root/connections", "about-connections", "A server on your own machine is reached through a relay."},
		{"/@root/connections/notes", "about-tools", "Whether an agent can call one is a rack's to say."},
		{"/@root/connections/notes", "about-racks", "An agent is given one rack"},
		{"/@root/racks", "about-racks", "A rack is a named set of your tools."},
		{"/@root/relays", "about-relays", "A relay runs MCP servers on your own machine"},
		{"/@root/drafts", "about-drafts", "Nothing in a draft runs until you apply it."},
		{"/@root/calls", "about-calls", "What an agent sent to a tool and what the tool answered are not kept."},
		{"/account", "about-tokens", "A token acts as you from a script or an agent"},
		{"/account", "about-cli", "A machine is signed in by"},
		{"/admin", "about-gateway", "Totals for everyone."},
	} {
		require.Contains(t, said[want.path][want.id], want.text, "%s: %s", want.path, want.id)
	}

	// A page that is one list has no heading over the list: the title says
	// what it is, and the list's own groups count it.
	for _, path := range []string{"/@root/connections", "/@root/racks", "/@root/relays"} {
		_, body := b.get(path)
		require.NotContains(t, body, "<h2>Yours</h2>", path)
		require.Regexp(t, `<h1>[A-Z][a-z]+</h1>\s*<div class="help">`, body, path)
	}

	// The script that shows one under the pointer is a file of its own.
	_, body := b.get("/@root")
	require.Contains(t, body, `<script src="/static/help.js" type="module"></script>`)

	// What a page says about how things stand now stays in view.
	_, body = b.get("/admin")
	require.Regexp(t, `<p class="hint">Checked [^<]+ This page refreshes every 5 seconds\.</p>`, body)
}
