package ui

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
)

// The page that lists the calls agents made through a namespace: which
// tool, through which connection, for whom and with which credential, how
// it ended and how long it took. Nothing of a call's arguments or result is
// kept, so the page has nothing of them to show.

const (
	callsPath = "/calls"
	// callsPart is the id of the list, which a filter or "Older" replaces
	// alone.
	callsPart = "calls"
	// callsPerPage is how many calls one page shows.
	callsPerPage = 50
)

func (h *handler) mountCalls(r chi.Router) {
	r.Get(namespacePattern+callsPath, h.serveCalls)
}

func callsURL(namespace string) string { return namespaceURL(namespace) + callsPath }

// callRow is a call as the page shows it.
type callRow struct {
	At, Tool string
	// Connection is the connection's name, and ConnectionURL its page.
	// Both are empty once the connection has been removed.
	Connection, ConnectionURL string
	Username                  string
	// ByURL is the list narrowed to this person's calls, in a shared
	// namespace, where calls are several people's.
	ByURL string
	// Credential says what the agent presented: an access token or a
	// machine's CLI sign-in, by name. Empty once that is gone.
	Credential string
	// Rack is the rack the call came through, and RackURL its page. Both
	// are empty once the rack has been removed.
	Rack, RackURL string
	// Outcome is how the call ended, in words, and OutcomeClass its state.
	Outcome, OutcomeClass string
	Duration              string
	// DraftURL is the page of the draft the call was a step of, when a
	// person applying a draft made it.
	DraftURL string
	// Raised says the call ran at once because its tool was raised.
	Raised bool
	// Lent says somebody else made the call, through a connection they
	// added from one published here.
	Lent bool
}

func callRowOf(namespace string, c core.CallRecord) callRow {
	row := callRow{
		At: c.At.UTC().Format(timeLayout), Tool: c.Tool, Connection: c.Connection, Username: c.Username,
		Outcome: "ok", OutcomeClass: "ok", Duration: durationText(c.Duration),
	}
	if c.Connection != "" {
		row.ConnectionURL = connectionURL(namespace, c.Connection)
	}
	if c.Rack != "" {
		row.Rack, row.RackURL = c.Rack, rackURL(namespace, c.Rack)
	}
	switch c.CredentialKind {
	case core.CredentialToken:
		row.Credential = "the token " + c.Credential
	case core.CredentialCLI:
		row.Credential = "the CLI on " + c.Credential
	}
	if c.DraftID != 0 {
		row.DraftURL = draftURL(namespace, c.DraftID)
	}
	switch c.Outcome {
	case core.OutcomeToolError:
		row.Outcome, row.OutcomeClass = "the tool said it failed", "warn"
	case core.OutcomeFailed:
		row.Outcome, row.OutcomeClass = "did not reach the tool", "err"
	case core.OutcomeDrafted:
		row.Outcome, row.OutcomeClass = "not run: it needs a draft", ""
	}
	row.Raised, row.Lent = c.Raised, c.Lent
	return row
}

// durationText says how long a call took: in milliseconds, or in seconds
// once it took one.
func durationText(d time.Duration) string {
	if d < time.Second {
		return strconv.FormatInt(d.Milliseconds(), 10) + " ms"
	}
	return strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + " s"
}

type callsData struct {
	Calls  []callRow
	Filter filterForm
	// Shared is true in a shared namespace, where the calls are those of
	// everybody in it. By is whose calls the list is narrowed to there,
	// and AllURL the list of everybody's with what else narrows it kept.
	Shared     bool
	By, AllURL string
	// Older is the address of the next page, further back, and Newest the
	// address of the first when this is not it. Either may be empty.
	Older, Newest string
	// Target is the id of the list, for the links that page it.
	Target string
}

var callOutcomes = []string{core.OutcomeOK, core.OutcomeToolError, core.OutcomeFailed, core.OutcomeDrafted}

// serveCalls shows a page of a namespace's calls, newest first. A page is
// found by where the one before ended, not by its number, so the last page
// costs what the first does.
func (h *handler) serveCalls(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	query, outcome, by := strings.TrimSpace(q.Get("q")), "", strings.ToLower(strings.TrimSpace(q.Get("by")))
	for _, o := range callOutcomes {
		if q.Get("outcome") == o {
			outcome = o
		}
	}
	// A place that is not one, from a mangled address, is the newest page.
	after, _ := core.ParseCursor(q.Get("after"))
	v, err := h.core.Calls(r.Context(), actor(r), namespaceIn(r), core.CallFilter{
		Outcome: outcome, Query: query, By: by, After: after, Limit: callsPerPage,
	})
	if !h.answer(w, r, "listing calls failed", err) {
		return
	}
	name := v.Namespace.Name
	here := callsURL(name)
	filter := url.Values{"q": {query}, "outcome": {outcome}, "by": {by}}
	data := callsData{
		Target: callsPart, Shared: v.Namespace.Shared(), By: by,
		AllURL: pageURL(here, url.Values{"q": {query}, "outcome": {outcome}}, 1),
		Filter: filterForm{
			Action: here, Label: "Tool", Query: query, Filtered: query != "" || outcome != "" || by != "", Target: callsPart,
			Select: selectField{Name: "outcome", Label: "Ended", Options: options(outcome,
				"", "Any way", core.OutcomeOK, "Ok", core.OutcomeToolError, "The tool said it failed", core.OutcomeFailed, "Did not reach the tool", core.OutcomeDrafted, "Not run: it needs a draft")},
		},
	}
	if by != "" {
		// Narrowing by tool or by ending keeps whose calls are shown.
		data.Filter.Keep = []kept{{Name: "by", Value: by}}
	}
	for _, c := range v.Calls {
		row := callRowOf(name, c)
		if data.Shared && by == "" {
			row.ByURL = pageURL(here, url.Values{"q": {query}, "outcome": {outcome}, "by": {c.Username}}, 1)
		}
		data.Calls = append(data.Calls, row)
	}
	if after != nil {
		data.Newest = pageURL(here, filter, 1)
	}
	if v.Next != nil {
		filter.Set("after", core.CursorText(v.Next))
		data.Older = pageURL(here, filter, 1)
	}
	show(h, w, h.t.calls, h.userView(r, "Calls", name, here), data)
}
