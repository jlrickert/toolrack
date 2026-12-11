package ui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
)

// The drafts of a namespace: lists of calls an agent wrote, which a person
// reads here and applies, sends back, or throws away.

const (
	draftsPath     = "/drafts"
	draftsPerPage  = 50
	draftsPart     = "drafts"
	draftPart      = "draft"
	applyingPoll   = 2
	argumentsShown = 8000
	resultShown    = 8000
	// stepField names the tick of each step to run, and applyForm the form
	// the ticks belong to: the one in the dialog that asks first.
	stepField = "step"
	applyForm = "apply-form"
)

func (h *handler) mountDrafts(r chi.Router) {
	list, one := namespacePattern+draftsPath, namespacePattern+draftsPath+"/{draft}"
	r.Get(list, h.serveDrafts)
	r.Get(one, h.serveDraft)
	r.Post(one+"/apply", h.postDraftApply)
	r.Post(one+"/note", h.postDraftNote)
	r.Post(one+"/discard", h.postDraftDiscard)
}

func draftsURL(namespace string) string { return namespaceURL(namespace) + draftsPath }

func draftURL(namespace string, id int64) string {
	return draftsURL(namespace) + "/" + strconv.FormatInt(id, 10)
}

// draftIn returns the draft an address names, or false for what is not a
// draft's id, which names nothing.
func draftIn(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "draft"), 10, 64)
	return id, err == nil && id > 0
}

// draftState is a draft's state in words, and the class that marks it.
func draftState(state string) (string, string) {
	switch state {
	case core.DraftOpen:
		return "waiting for you", "warn"
	case core.DraftApplying:
		return "being applied", "warn"
	case core.DraftApplied:
		return "applied", "ok"
	}
	return "discarded", ""
}

// madeBy says whose agent made a draft, and with what.
func madeBy(d core.Draft) string {
	who := d.Username
	if who == "" {
		who = "someone whose account is gone"
	}
	switch d.CredentialKind {
	case core.CredentialToken:
		return who + ", with the token " + d.Credential
	case core.CredentialCLI:
		return who + ", with the CLI on " + d.Credential
	}
	return who
}

// draftRow is a draft in the list.
type draftRow struct {
	URL, Title        string
	Rack, RackURL     string
	Steps             int
	State, StateClass string
	By, Changed       string
}

type draftsData struct {
	Drafts []draftRow
	Filter filterForm
	Pager  pager
}

var draftStates = []string{core.DraftOpen, core.DraftApplying, core.DraftApplied, core.DraftDiscarded}

// serveDrafts lists a namespace's drafts: the ones still to decide about
// first.
func (h *handler) serveDrafts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	query, state := strings.TrimSpace(q.Get("q")), ""
	for _, s := range draftStates {
		if q.Get("state") == s {
			state = s
		}
	}
	var view core.DraftsView
	drafts, page, total, err := fetchPage(pageNumber(q.Get("page")), draftsPerPage, func(limit, offset int) ([]core.Draft, int, error) {
		var err error
		view, err = h.core.Drafts(r.Context(), actor(r), namespaceIn(r), core.DraftFilter{State: state, Query: query, Limit: limit, Offset: offset})
		return view.Drafts, view.Total, err
	})
	if !h.answer(w, r, "listing drafts failed", err) {
		return
	}
	ns := view.Namespace.Name
	here := draftsURL(ns)
	filter := url.Values{"q": {query}, "state": {state}}
	data := draftsData{
		Filter: filterForm{
			Action: here, Label: "Title", Query: query, Filtered: query != "" || state != "", Target: draftsPart,
			Select: selectField{Name: "state", Label: "Show", Options: options(state,
				"", "All", core.DraftOpen, "Waiting for you", core.DraftApplying, "Being applied",
				core.DraftApplied, "Applied", core.DraftDiscarded, "Discarded")},
		},
		Pager: newPager(here, filter, page, draftsPerPage, total),
	}
	data.Pager.Target = draftsPart
	for _, d := range drafts {
		row := draftRow{
			URL: draftURL(ns, d.ID), Title: d.Title, Rack: d.Rack, RackURL: rackURL(ns, d.Rack), Steps: d.Steps,
			By: madeBy(d), Changed: d.UpdatedAt.UTC().Format(timeLayout),
		}
		row.State, row.StateClass = draftState(d.State)
		data.Drafts = append(data.Drafts, row)
	}
	show(h, w, h.t.drafts, h.userView(r, "Drafts", ns, here), data)
}

// stepRow is one step of a draft as the page shows it.
type stepRow struct {
	ID   int64
	Tool string
	// Mode is the tool's mode in the draft's rack now, when it is one a
	// call runs in, and empty otherwise.
	Mode string
	// Arguments is the call's arguments, laid out to be read.
	Arguments         string
	State, StateClass string
	// Problem says why the step would not run now. Detail says why it did
	// not run, or what is not known about it. Result is what its server
	// answered. All three are shown as text.
	Problem, Detail, Result string
	// Tick is true for a step the person can choose to run.
	Tick bool
}

// stepState is a step's state in words, for a draft in the given state.
func stepState(draft, step string) (string, string) {
	switch step {
	case core.StepSkipped:
		return "left out", ""
	case core.StepOK:
		return "ran", "ok"
	case core.StepToolError:
		return "the tool said it failed", "warn"
	case core.StepFailed:
		return "did not run", "err"
	case core.StepUnknown:
		if draft == core.DraftApplying {
			return "running", "warn"
		}
		return "may or may not have run", "warn"
	}
	switch draft {
	case core.DraftOpen:
		return "waiting for you", ""
	case core.DraftApplying:
		return "waiting its turn", ""
	}
	return "not run", ""
}

// laidOut returns JSON indented to be read, cut to limit characters.
func laidOut(raw json.RawMessage, limit int) string {
	var b bytes.Buffer
	if json.Indent(&b, raw, "", "  ") != nil {
		b.Reset()
		b.Write(raw)
	}
	return cut(b.String(), limit)
}

// cut returns s, or its first limit characters and a mark that there was
// more.
func cut(s string, limit int) string {
	if r := []rune(s); len(r) > limit {
		return string(r[:limit]) + "\n… (cut here: the rest is not shown)"
	}
	return s
}

// resultText is what a step's server answered, as text: its text parts,
// and a word for each part that is something else.
func resultText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &res) != nil {
		return ""
	}
	var parts []string
	for _, c := range res.Content {
		if c.Type == "text" {
			parts = append(parts, c.Text)
		} else {
			parts = append(parts, "("+c.Type+", not shown)")
		}
	}
	return cut(strings.Join(parts, "\n"), resultShown)
}

type draftData struct {
	Title, Summary, Note string
	URL                  string
	Rack, RackURL        string
	State, StateClass    string
	By, Made, Changed    string
	Version              int
	// Open is true while the draft can be applied, sent back or discarded.
	Open  bool
	Steps []stepRow
	// Choosable counts the steps that can be ticked, and Blocked those
	// that would not run.
	Choosable, Blocked int
	// Refresh is how often, in seconds, the draft asks for itself again
	// while it is being applied, or zero.
	Refresh int
	// NoteField is the field of the form that sends the draft back, and
	// ApplyForm the id of the form the steps' ticks belong to.
	NoteField map[string]any
	ApplyForm string
	StepField string
}

func (h *handler) serveDraft(w http.ResponseWriter, r *http.Request) {
	id, ok := draftIn(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	h.renderDraft(w, r, namespaceIn(r), id, "")
}

// renderDraft shows one draft. Everything in it but the states is an
// agent's or a server's text, and is shown as text.
func (h *handler) renderDraft(w http.ResponseWriter, r *http.Request, namespace string, id int64, problem string) {
	view, err := h.core.Draft(r.Context(), actor(r), namespace, id)
	if !h.answer(w, r, "reading a draft failed", err) {
		return
	}
	ns, d := view.Namespace.Name, view.Draft
	here := draftURL(ns, d.ID)
	data := draftData{
		Title: d.Title, Summary: d.Summary, Note: d.Note, URL: here,
		Rack: d.Rack, RackURL: rackURL(ns, d.Rack), By: madeBy(d),
		Made: d.CreatedAt.UTC().Format(timeLayout), Changed: d.UpdatedAt.UTC().Format(timeLayout),
		Version: d.Version, Open: d.Open(), ApplyForm: applyForm, StepField: stepField,
		NoteField: map[string]any{
			"Name": "note", "Label": "Note to the agent", "Rows": 4, "Value": d.Note, "Prose": true, "MaxLength": core.MaxDraftNote,
			"Hint": "The agent reads this with the draft the next time it looks, and can change the draft.",
		},
	}
	data.State, data.StateClass = draftState(d.State)
	if d.State == core.DraftApplying {
		data.Refresh = applyingPoll
	}
	for _, p := range view.Steps {
		row := stepRow{
			ID: p.ID, Tool: p.FullName, Arguments: laidOut(p.Arguments, argumentsShown),
			Problem: p.Problem, Detail: p.Detail, Result: resultText(p.Result),
			Tick: d.Open() && p.Problem == "",
		}
		if p.Mode == core.ModeDirect || p.Mode == core.ModeDraft {
			row.Mode = p.Mode
		}
		row.State, row.StateClass = stepState(d.State, p.State)
		if row.Tick {
			data.Choosable++
		} else if d.Open() {
			data.Blocked++
		}
		data.Steps = append(data.Steps, row)
	}
	v := h.userView(r, d.Title, ns, draftsURL(ns))
	v.Crumb, v.Error = &crumb{Title: "Drafts", URL: draftsURL(ns)}, problem
	v.address = here
	show(h, w, h.t.draft, v, data)
}

// postDraftApply starts the steps a person left ticked, of the version of
// the draft their page showed.
func (h *handler) postDraftApply(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace := namespaceIn(r)
	id, ok := draftIn(r)
	if !ok || r.ParseForm() != nil {
		http.NotFound(w, r)
		return
	}
	// A version that is not a number is no version the draft ever had.
	version, _ := strconv.Atoi(r.PostForm.Get("version"))
	var steps []int64
	for _, v := range r.PostForm[stepField] {
		if step, err := strconv.ParseInt(v, 10, 64); err == nil {
			steps = append(steps, step)
		}
	}
	err := h.core.ApplyDraft(r.Context(), actor(r), namespace, id, version, steps)
	h.settle(w, r, err, change{
		what:  "draft applied",
		attrs: []any{"namespace", namespace, "draft", id, "version", version, "steps", len(steps)},
		again: func(problem string) { h.renderDraft(w, r, namespace, id, problem) },
		to:    draftURL(namespace, id), notice: noticeDraftApplying,
	})
}

func (h *handler) postDraftNote(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace := namespaceIn(r)
	id, ok := draftIn(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	err := h.core.NoteDraft(r.Context(), actor(r), namespace, id, r.PostFormValue("note"))
	h.settle(w, r, err, change{
		what:  "draft sent back",
		attrs: []any{"namespace", namespace, "draft", id},
		again: func(problem string) { h.renderDraft(w, r, namespace, id, problem) },
		to:    draftURL(namespace, id), notice: noticeDraftNoted,
	})
}

func (h *handler) postDraftDiscard(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace := namespaceIn(r)
	id, ok := draftIn(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	err := h.core.DiscardDraft(r.Context(), actor(r), namespace, id)
	h.settle(w, r, err, change{
		what:  "draft discarded",
		attrs: []any{"namespace", namespace, "draft", id},
		again: func(problem string) { h.renderDraft(w, r, namespace, id, problem) },
		to:    draftsURL(namespace), notice: noticeDraftDiscarded,
	})
}
