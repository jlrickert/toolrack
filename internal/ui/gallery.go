package ui

import (
	"net/http"
	"net/url"
	"strings"
)

// The component gallery: every component of the interface, in each of its
// states, on one page. It is the reference for anyone writing a page, an
// extension's included, and a test fails when the stylesheet has a class the
// gallery does not show. The data is made up and fixed.

type galleryRow struct {
	Username, Name, Role, State, StateClass string
}

// galleryStep is one recorded tool call of the sample draft.
type galleryStep struct {
	Tool, Mode, Arguments, Result string
	// State and StateClass say what became of the call.
	State, StateClass string
}

type galleryData struct {
	Rows   []galleryRow
	Pagers []pager
	Steps  []galleryStep
	Diff   diffTable
	// Expires and Lifetime are the sample selects, and Filter the sample
	// filter form.
	Expires, Lifetime selectField
	Filter            filterForm
	// Choice is the sample row of mode buttons.
	Choice choice
}

var gallerySample = galleryData{
	Choice: choice{
		Action: GalleryPath, Label: "Mode of deploy", Name: "mode",
		Options: withoutRule(signal(press("g-mode", "draft", "inherit", "Auto", "direct", "Direct", "draft", "Draft", "custom", "Custom", "off", "Off"))),
	},
	Rows: []galleryRow{
		{"alex", "Alex Doe", "administrator", "active", "ok"},
		{"kim", "Kim Roe", "user", "must change password", "warn"},
		{"sam", "Sam Poe", "user", "disabled", "err"},
	},
	Pagers: []pager{
		{From: 1, To: 20, Total: 64, Next: GalleryPath + "#pager"},
		{From: 21, To: 40, Total: 64, Prev: GalleryPath + "#pager", Next: GalleryPath + "#pager"},
		{From: 61, To: 64, Total: 64, Prev: GalleryPath + "#pager"},
	},
	Steps: []galleryStep{
		{
			Tool: "wiki.read_page", Mode: "direct",
			Arguments: `{"page": "release-checklist"}`,
			Result:    "Returned 1 page, 2.1 kB.",
			State:     "ran", StateClass: "ok",
		},
		{
			Tool: "repo.update_file", Mode: "draft",
			Arguments: `{"path": "CHANGELOG.md", "branch": "release-1.4"}`,
			State:     "waiting for review",
		},
		{
			Tool: "issues.comment", Mode: "draft",
			Arguments: `{"issue": 42, "body": "The release notes are ready to read."}`,
			State:     "applied", StateClass: "ok",
		},
		{
			Tool: "repo.open_pull_request", Mode: "draft",
			Arguments: `{"from": "release-1.4", "into": "main"}`,
			Result:    "The server answered 409: a pull request for this branch is already open.",
			State:     "failed", StateClass: "err",
		},
		{
			Tool: "chat.post_message", Mode: "draft",
			Arguments: `{"channel": "releases", "text": "1.4 is ready for review."}`,
			State:     "skipped, because step 4 failed", StateClass: "warn",
		},
	},
	Expires: selectField{ID: "g-expires", Name: "expires", Label: "Expires", Hint: "A select takes its choices from Go.",
		Options: options("90", "30", "in 30 days", "90", "in 90 days", "never", "never")},
	Lifetime: selectField{ID: "g-lifetime", Name: "lifetime", Label: "Expires", Options: options("90", "90", "in 90 days")},
	Filter: filterForm{
		Action: GalleryPath, Label: "Username or name", Target: peoplePart,
		Select: selectField{ID: "g-role", Name: "role", Label: "Role", Options: options("", "", "Any", "admin", "Administrator", "user", "User")},
	},
	Diff: diffTable{Label: "Sample change to CHANGELOG.md", Lines: []diffLine{
		{"", "1", "1", " ", "# Changelog"},
		{"", "2", "2", " ", ""},
		{"del", "3", "", "-", "## Unreleased"},
		{"add", "", "3", "+", "## 1.4.0"},
		{"add", "", "4", "+", ""},
		{"add", "", "5", "+", "- Lists can be filtered and paged."},
		{"", "4", "6", " ", "- Access tokens can be revoked by an administrator."},
	}},
}

// peoplePart is the id of the gallery's sample list.
const peoplePart = "people"

// serveGallery shows the components. Its sample list is narrowed by its
// filter, so that the filter can be tried as it works on a real page.
func (h *handler) serveGallery(w http.ResponseWriter, r *http.Request) {
	v := h.adminView(r, "Components", GalleryPath)
	v.Crumb = &crumb{Title: "Development"}
	data := gallerySample
	query, role, state := strings.TrimSpace(r.URL.Query().Get("q")), r.URL.Query().Get("role"), r.URL.Query().Get("state")
	data.Filter.Query, data.Filter.Filtered = query, query != "" || role != "" || state != ""
	data.Filter.Keep = []kept{{Name: "state", Value: state}}
	data.Filter.Tabs = tabsOf("State", peoplePart, GalleryPath, url.Values{"q": {query}, "role": {role}}, "state", state,
		"", "All", "active", "Active", "disabled", "Disabled")
	data.Filter.Select.Options = options(role, "", "Any", "admin", "Administrator", "user", "User")
	data.Rows = nil
	for _, row := range gallerySample.Rows {
		named := strings.Contains(strings.ToLower(row.Username+" "+row.Name), strings.ToLower(query))
		if named && strings.HasPrefix(row.Role, role) && (state == "" || row.State == state) {
			data.Rows = append(data.Rows, row)
		}
	}
	show(h, w, h.t.gallery, v, data)
}

// withoutRule is the sample's buttons as a tool with no rule has them:
// Custom cannot be pressed.
func withoutRule(buttons []chosen) []chosen {
	for i := range buttons {
		if buttons[i].Value == "custom" {
			buttons[i].Disabled, buttons[i].Title = true, "Custom: write a rule first, with Rule"
		}
	}
	return buttons
}
