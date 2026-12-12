package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/jlrickert/toolrack/internal/core"
)

// The rule of a custom tool is written in the editor: a dialog on the page
// of a connection in a rack, and a page of its own at the same address for
// a browser that asks for it whole. What is typed is kept as the person's
// working copy while they type; submitting makes a version; and a version
// is put to use with the same press that sets any mode.

// rulePart is the id of the region the editor's content is loaded into,
// and checkPart the line in it that says how the working copy stands.
const (
	rulePart  = "editor-body"
	checkPart = "rule-check"
	// changedParam marks the editor's address after a press in it changed
	// the tool's mode, so the list behind it is read again.
	changedParam = "changed"
	// argsShown is how many of a tool's arguments the editor lists, and
	// schemaShown how many bytes of its schema.
	argsShown   = 40
	schemaShown = 16 << 10
	// aboutShown is how much of a tool's description the editor shows.
	aboutShown = 1200
)

// ruleURL is where a tool's rule is written, under the page of its
// connection in a rack.
func ruleURL(here string, tool int64) string {
	return here + "/tools/" + strconv.FormatInt(tool, 10) + "/rule"
}

// ruleCheck is how the rule being written stands: the line under it and
// the state of the button that submits it. Class is a state's class, and
// Text what the line says; both empty means there is nothing to say.
type ruleCheck struct {
	Class, Text string
	// Warnings are things to know that do not stop the rule from being
	// submitted.
	Warnings []string
	// Blocked says the rule cannot be submitted as it is, and Why in a
	// few words, for the button.
	Blocked bool
	Why     string
	// Alone says the line is sent by itself, in answer to what was typed:
	// the button then comes with it, to be put in its own place.
	Alone bool
}

// blocked is the check of a box that cannot be submitted for why.
func blocked(class, text, why string) ruleCheck {
	return ruleCheck{Class: class, Text: text, Blocked: true, Why: why}
}

func checked(text string, c core.RuleCheck) ruleCheck {
	switch {
	case strings.TrimSpace(text) == "":
		return blocked("", "", "Write a rule first.")
	case c.Problem != "":
		return blocked("state warn", "Kept as your working copy. It cannot be submitted yet: "+c.Problem, "The rule cannot be used as it is. The reason is under the box.")
	}
	out := ruleCheck{Class: "state ok", Text: "Kept as your working copy. This rule can be submitted."}
	for _, name := range c.Unlisted {
		out.Warnings = append(out.Warnings, "The tool does not list an argument named "+name+". A call that does not send it needs a draft.")
	}
	return out
}

// ruleVersionRow is one submitted rule in the editor.
type ruleVersionRow struct {
	N           int
	Rule, By    string
	At          string
	Live        bool
	UseID, Hash string
}

// ruleArg is one argument a tool says it takes, as the editor lists it.
type ruleArg struct {
	// Write is how a rule names it.
	Write, Type, About string
	Required           bool
}

// argsOf reads the arguments a tool's own description of its input names.
// The description is the server's: what cannot be read lists nothing.
func argsOf(schema json.RawMessage) []ruleArg {
	var in struct {
		Properties map[string]struct {
			Type        any    `json:"type"`
			Description string `json:"description"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if json.Unmarshal(schema, &in) != nil {
		return nil
	}
	required := map[string]bool{}
	for _, name := range in.Required {
		required[name] = true
	}
	names := make([]string, 0, len(in.Properties))
	for name := range in.Properties {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) > argsShown {
		names = names[:argsShown]
	}
	out := make([]ruleArg, 0, len(names))
	for _, name := range names {
		p := in.Properties[name]
		kind := ""
		switch t := p.Type.(type) {
		case string:
			kind = t
		case []any:
			var kinds []string
			for _, k := range t {
				if s, ok := k.(string); ok {
					kinds = append(kinds, s)
				}
			}
			kind = strings.Join(kinds, " or ")
		}
		write := "args." + name
		if !plainName(name) {
			write = "args[" + strconv.Quote(name) + "]"
		}
		out = append(out, ruleArg{Write: write, Type: short(kind, 40), About: short(p.Description, descriptionShown), Required: required[name]})
	}
	return out
}

// schemaText lays a tool's own description of its input out to be read,
// and reports whether it was cut. What does not parse is shown as it came.
func schemaText(schema json.RawMessage) (string, bool) {
	var pretty bytes.Buffer
	if json.Indent(&pretty, schema, "", "  ") != nil {
		pretty.Reset()
		pretty.Write(schema)
	}
	text := strings.ToValidUTF8(pretty.String(), "\uFFFD")
	if len(text) <= schemaShown {
		return text, false
	}
	return strings.ToValidUTF8(text[:schemaShown], ""), true
}

// plainName reports whether a rule can name an argument after a dot.
func plainName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		letter := r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if !letter && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return true
}

type ruleData struct {
	// Tool, Connection and Rack name what the rule is for. URL is the
	// editor's own address, ModeURL where a mode is set, and BackURL the
	// page of the connection in the rack.
	Tool, Connection, Rack string
	URL, ModeURL, BackURL  string
	Hash                   string
	// Text is what the box holds, and Max how long a rule may be.
	Text string
	Max  int
	// Copy says the box holds a working copy that was kept.
	Copy     bool
	Check    ruleCheck
	Versions []ruleVersionRow
	Args     []ruleArg
	// About is the start of the server's description of the tool, and
	// Schema its description of the tool's input, laid out; SchemaCut says
	// there was more of it.
	About, Schema string
	SchemaCut     bool
	// Custom says a call to the tool reads a rule now.
	Custom bool
}

// renderRule shows a tool's rule: the editor's content for the dialog, or a
// page of its own. typed is what a refused form held, shown again as it
// was written.
func (h *handler) renderRule(w http.ResponseWriter, r *http.Request, namespace, rack, name string, tool int64, typed, problem string, changed bool) {
	view, err := h.core.Rule(r.Context(), actor(r), namespace, core.RuleRef{Rack: rack, Connection: core.ByName(name), Tool: tool})
	if !h.answer(w, r, "reading a rule failed", err) {
		return
	}
	t := view.Tool
	here := connectionInRackURL(namespace, name, rack)
	data := ruleData{
		Tool: t.Name, Connection: name, Rack: rack,
		URL: ruleURL(here, tool), ModeURL: here + "/tools/" + strconv.FormatInt(tool, 10) + "/mode", BackURL: here,
		Hash: t.Hash, Max: core.MaxRule, Text: view.Edit, Copy: view.Edit != "",
		Check: checked(view.Edit, core.RuleCheck{Problem: view.Problem, Unlisted: view.Unlisted}), Args: argsOf(t.Schema), Custom: t.Own == core.ModeCustom,
		About: short(t.Description, aboutShown),
	}
	data.Schema, data.SchemaCut = schemaText(t.Schema)
	for _, v := range view.Versions {
		data.Versions = append(data.Versions, ruleVersionRow{
			N: v.N, Rule: v.Rule, By: v.MadeBy, At: v.MadeAt.UTC().Format(timeLayout), Live: v.Live,
			UseID: "use-" + strconv.Itoa(v.N), Hash: t.Hash,
		})
	}
	switch {
	case typed != "":
		data.Text = typed
	case data.Text == "" && t.Rule != "":
		// Nothing is being written: the box starts from the rule in use,
		// or else from the newest one.
		data.Text = t.Rule
	case data.Text == "" && len(view.Versions) > 0:
		data.Text = view.Versions[0].Rule
	}
	if view.Edit == "" || typed != "" {
		// The box holds a rule that was submitted before, or one a refusal
		// sent back: only an empty box is known not to be a rule.
		data.Check.Blocked = strings.TrimSpace(data.Text) == ""
	}
	v := h.userView(r, "Rule of "+t.Name, namespace, racksURL(namespace))
	v.Crumb, v.Error = &crumb{Title: name, URL: here}, problem
	v.address = data.URL
	if changed {
		w.Header().Set("HX-Trigger", "tools-changed")
	}
	show(h, w, h.t.rule, v, data)
}

// ruleIn reads the tool a rule's address names.
func ruleIn(w http.ResponseWriter, r *http.Request) (namespace, rack, name string, tool int64, ok bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	tool, ok = pathID(r, "tool")
	if !ok || r.ParseForm() != nil {
		http.NotFound(w, r)
		return "", "", "", 0, false
	}
	return namespaceIn(r), rackIn(r), connectionIn(r), tool, true
}

func (h *handler) serveRule(w http.ResponseWriter, r *http.Request) {
	tool, ok := pathID(r, "tool")
	if !ok {
		http.NotFound(w, r)
		return
	}
	h.renderRule(w, r, namespaceIn(r), rackIn(r), connectionIn(r), tool, "", "", r.URL.Query().Get(changedParam) != "")
}

// postRuleEdit keeps what was typed as the person's working copy and says
// how it stands. htmx sends it while they type and gets the line alone; a
// browser without it gets the editor again.
func (h *handler) postRuleEdit(w http.ResponseWriter, r *http.Request) {
	namespace, rack, name, tool, ok := ruleIn(w, r)
	if !ok {
		return
	}
	text := r.PostForm.Get("rule")
	c, err := h.core.EditRule(r.Context(), actor(r), namespace, core.RuleRef{Rack: rack, Connection: core.ByName(name), Tool: tool}, text)
	switch refusal := core.UserText(err); {
	case errors.Is(err, core.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, core.ErrRefused), errors.Is(err, core.ErrNotSignedIn):
		http.Error(w, refused, http.StatusForbidden)
	case refusal != "":
		// Too long to keep: said where the other answers are said.
		h.showCheck(w, r, blocked("state err", refusal, refusal), namespace, rack, name, tool)
	case err != nil:
		h.fail(w, "failed: rule kept", err)
	default:
		h.showCheck(w, r, checked(text, c), namespace, rack, name, tool)
	}
}

// showCheck answers a working copy that was sent: the line alone for htmx,
// which asked for it, and the editor's address for anything else.
func (h *handler) showCheck(w http.ResponseWriter, r *http.Request, c ruleCheck, namespace, rack, name string, tool int64) {
	v := h.userView(r, "Rule", namespace, racksURL(namespace))
	if !v.part.asked || v.part.target != checkPart {
		seeOther(w, r, ruleURL(connectionInRackURL(namespace, name, rack), tool))
		return
	}
	c.Alone = true
	show(h, w, h.t.rule, v, ruleData{Check: c})
}

// postRuleTidy writes what the box holds in the standard layout and keeps
// that as the person's working copy. A rule that cannot be tidied is left
// in the box as it was typed, with why.
func (h *handler) postRuleTidy(w http.ResponseWriter, r *http.Request) {
	namespace, rack, name, tool, ok := ruleIn(w, r)
	if !ok {
		return
	}
	text := r.PostForm.Get("rule")
	tidied, err := h.core.TidyRule(text)
	if err == nil {
		_, err = h.core.EditRule(r.Context(), actor(r), namespace, core.RuleRef{Rack: rack, Connection: core.ByName(name), Tool: tool}, tidied)
	}
	h.settleRule(w, r, err, "rule tidied", namespace, rack, name, tool, text)
}

// postRuleDiscard takes the person's working copy away.
func (h *handler) postRuleDiscard(w http.ResponseWriter, r *http.Request) {
	namespace, rack, name, tool, ok := ruleIn(w, r)
	if !ok {
		return
	}
	_, err := h.core.EditRule(r.Context(), actor(r), namespace, core.RuleRef{Rack: rack, Connection: core.ByName(name), Tool: tool}, "")
	h.settleRule(w, r, err, "rule being written discarded", namespace, rack, name, tool, "")
}

// postRuleSubmit makes what the box holds the tool's next version.
func (h *handler) postRuleSubmit(w http.ResponseWriter, r *http.Request) {
	namespace, rack, name, tool, ok := ruleIn(w, r)
	if !ok {
		return
	}
	text := r.PostForm.Get("rule")
	_, err := h.core.SubmitRule(r.Context(), actor(r), namespace, core.RuleRef{Rack: rack, Connection: core.ByName(name), Tool: tool}, text)
	h.settleRule(w, r, err, "rule submitted", namespace, rack, name, tool, text)
}

// settleRule answers a change made in the editor: the editor again, with
// why when it was refused.
func (h *handler) settleRule(w http.ResponseWriter, r *http.Request, err error, what, namespace, rack, name string, tool int64, typed string) {
	switch text := core.UserText(err); {
	case errors.Is(err, core.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, core.ErrRefused), errors.Is(err, core.ErrNotSignedIn):
		http.Error(w, refused, http.StatusForbidden)
	case text != "":
		h.renderRule(w, r, namespace, rack, name, tool, typed, text, false)
	case err != nil:
		h.fail(w, "failed: "+what, err)
	default:
		h.log.Info(what, "by", actor(r).Person.Username, "namespace", namespace, "connection", name, "rack", rack, "tool", tool)
		seeOther(w, r, ruleURL(connectionInRackURL(namespace, name, rack), tool))
	}
}
