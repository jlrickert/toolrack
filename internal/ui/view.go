package ui

import (
	"bytes"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/httpauth"
)

// What every page shares: the view a template renders from, the messages a
// page shows after a change, and how a handler answers a request.

// maxFormBytes bounds a posted form.
const maxFormBytes = 1 << 20

// timeLayout is how a page prints a moment.
const timeLayout = "2006-01-02 15:04:05 UTC"

// navGroup is a titled list of links in the rail.
type navGroup struct {
	Title string
	Items []navItem
}

// navItem is one link in the rail.
type navItem struct {
	Title, URL string
	// Current is the link's aria-current value: "page" on the page itself,
	// "true" on a page below it, and empty anywhere else.
	Current string
	// Planned marks a page that is not built yet.
	Planned bool
}

// switcher is the top of a person's rail: the namespace they are in, and
// the namespaces they can go to.
type switcher struct {
	// Name is the namespace the page is in, as it is addressed: @name.
	Name  string
	Items []navItem
	// All is where every namespace the person is in is listed, and where
	// a shared one is made. Waiting is how many invitations wait for the
	// person there.
	All     string
	Waiting int
}

// crumb is what a page shows above its heading: where the page sits. URL is
// empty when there is no page to go up to.
type crumb struct{ Title, URL string }

// view is what every page has, whatever it shows.
type view struct {
	Title   string
	Version string
	// Nav is the rail. Empty on a page that is one narrow column: the home
	// page, sign-in, and the pages a person passes through on the way in.
	Nav []navGroup
	// Switch is the namespace switcher above the rail's lists, on a
	// person's pages.
	Switch *switcher
	// Foot is the rail's last list, and FootLabel what it holds: the
	// account, and the way between using toolrack and administering it.
	Foot      []navItem
	FootLabel string
	// Active is the URL of the current rail entry.
	Active string
	// Crumb is where the page sits, or nil.
	Crumb *crumb
	// User is who is signed in, or nil. CSRF is their session's token.
	User *core.Person
	CSRF string
	// CanSignIn is false when the interface was built without accounts.
	CanSignIn bool
	// Notice, Warning, and Error are messages for the top of the page.
	Notice, Warning, Error string
	// Frozen is true on a page of a shared namespace that is frozen. The
	// page says so above whatever else it shows.
	Frozen bool
	// part is what the request wants in place of a whole page.
	part part
	// address is where the page shown is, when that is not where the
	// request went: a form's answer that shows another page.
	address string
}

// mainID is the id of the region a page's content is shown in.
const mainID = "main"

// part is what htmx asked for. Once a page is loaded, htmx fetches the next
// one and puts it in the region it names, so the answer is that region's
// content and not a whole page.
type part struct {
	// asked is true for a request htmx made, other than one that restores
	// a page from the browser's history, which wants the whole page.
	asked bool
	// target is the id of the region the answer goes in.
	target string
	// here is the address asked for, when it was asked for with GET.
	here string
}

// partOf reads what a request wants. The headers are the browser's to set:
// the target only chooses among the templates a page has.
func partOf(r *http.Request) part {
	if r.Header.Get("HX-Request") != "true" || r.Header.Get("HX-History-Restore-Request") == "true" {
		return part{}
	}
	// A filter that narrows a list as it is typed replaces the list's rows
	// and leaves its own form alone. It is answered with the same part,
	// of which htmx takes the rows.
	//
	// A part a page has once for each row of a list carries the row's key
	// after keySeparator, and is the same part whichever row asks.
	target, _, _ := strings.Cut(r.Header.Get("HX-Target"), keySeparator)
	p := part{asked: true, target: strings.TrimSuffix(target, rowsSuffix)}
	if r.Method == http.MethodGet {
		p.here = r.URL.RequestURI()
	}
	return p
}

// partPrefix starts the name of a template that renders one region of a
// page alone: "part-tools" renders the element whose id is "tools".
const partPrefix = "part-"

// keySeparator comes between the id of a part that a page has once for
// each row of a list and the row's key: "tool--12" is the part "tool" of
// the row 12. No part's own id has it.
const keySeparator = "--"

// rowsSuffix ends the id of the element, inside a part, that holds what a
// filter narrows: "tools-rows" in the part "tools". The filters component
// writes the same suffix.
const rowsSuffix = "-rows"

// pageView is a view with the data of one page. A template reads the view's
// fields directly and the page's own under .Data.
type pageView[T any] struct {
	view
	Data T
}

// actor returns who a request is from, as every call on the core wants it.
// For a request nobody is signed in on it is the empty actor, which the
// core refuses.
func actor(r *http.Request) core.Actor {
	a, _ := httpauth.ActorFrom(r.Context())
	return a
}

// signedIn reports whether a request is from someone.
func signedIn(r *http.Request) bool {
	_, ok := httpauth.ActorFrom(r.Context())
	return ok
}

// view is the part of a page that does not depend on where it is.
func (h *handler) view(r *http.Request, title string) view {
	v := view{
		Title:     title,
		Version:   h.opts.Version,
		CSRF:      httpauth.CSRFToken(r.Context()),
		CanSignIn: (h.core != nil),
		part:      partOf(r),
	}
	if n, ok := notices[r.URL.Query().Get(noticeParam)]; ok {
		if n.warn {
			v.Warning = n.text
		} else {
			v.Notice = n.text
		}
	}
	if a, ok := httpauth.ActorFrom(r.Context()); ok {
		v.User = &a.Person
	}
	return v
}

// userView is a view for a page where a person uses toolrack: the pages of
// the namespace they are in in the rail, under the switcher, and at its foot
// their account and, for an administrator, the way to the pages that run
// the service. namespace is the one the core answered with, or the person's
// own on a page that is in none. active is the address of the rail entry
// the page belongs to.
func (h *handler) userView(r *http.Request, title, namespace, active string) view {
	v := h.view(r, title)
	home := namespaceURL(namespace)
	// The namespaces a person is in came with them: their own, then the
	// shared ones they are a member of. The page's is the one the core
	// answered with, so asking it again costs nothing and says which kind
	// it is.
	in := core.Namespace{Name: namespace, Personal: true}
	v.Switch = &switcher{Name: "@" + namespace, All: namespacesPath}
	if v.User != nil {
		if ns, err := h.core.Open(r.Context(), actor(r), namespace); err == nil {
			in = ns
		}
		v.Frozen = in.Frozen
		v.Switch.Items = append(v.Switch.Items, navItem{Title: "@" + v.User.Username, URL: namespaceURL(v.User.Username)})
		v.Switch.Waiting = v.User.Invited
		for _, m := range v.User.Shared {
			v.Switch.Items = append(v.Switch.Items, navItem{Title: "@" + m.Name, URL: namespaceURL(m.Name)})
		}
		for i := range v.Switch.Items {
			if v.Switch.Items[i].URL == home {
				v.Switch.Items[i].Current = "true"
			}
		}
	}
	for _, p := range h.pages {
		if !p.in(in) {
			continue
		}
		item := navItem{Title: p.Title, URL: home + p.Path, Planned: p.Planned()}
		if n := len(v.Nav); n > 0 && v.Nav[n-1].Title == p.Group {
			v.Nav[n-1].Items = append(v.Nav[n-1].Items, item)
			continue
		}
		v.Nav = append(v.Nav, navGroup{Title: p.Group, Items: []navItem{item}})
	}
	for _, p := range h.nsExt {
		item := navItem{Title: p.Title, URL: p.In(namespace), Planned: p.Planned}
		if n := len(v.Nav); n > 0 && v.Nav[n-1].Title == p.heading() {
			v.Nav[n-1].Items = append(v.Nav[n-1].Items, item)
			continue
		}
		v.Nav = append(v.Nav, navGroup{Title: p.heading(), Items: []navItem{item}})
	}
	if h.core != nil {
		v.Foot, v.FootLabel = append(v.Foot, navItem{Title: "Account", URL: accountPath}), "Your account"
	}
	if v.User != nil && v.User.Admin() {
		v.Foot, v.FootLabel = append(v.Foot, navItem{Title: "Administration", URL: adminPath}), "Your account and administration"
	}
	v.mark(r, active)
	return v
}

// adminView is a view for a page under /admin, where the service is run:
// the service's pages in the rail, and at its foot the way back. A person's
// own pages are not listed here.
func (h *handler) adminView(r *http.Request, title, active string) view {
	v := h.view(r, title)
	// A copy: mark writes to the entries, and h.nav is every request's.
	v.Nav = make([]navGroup, len(h.nav))
	for i, g := range h.nav {
		v.Nav[i] = navGroup{Title: g.Title, Items: append([]navItem(nil), g.Items...)}
	}
	v.Foot, v.FootLabel = []navItem{{Title: "Back to toolrack", URL: "/"}}, "Leave administration"
	v.mark(r, active)
	return v
}

// mark records which rail entry the page belongs to. The entry is the page
// itself, or the page above it.
func (v *view) mark(r *http.Request, active string) {
	v.Active = active
	current := "true"
	if r.URL.Path == active {
		current = "page"
	}
	for _, g := range v.Nav {
		for i := range g.Items {
			if g.Items[i].URL == active {
				g.Items[i].Current = current
			}
		}
	}
	for i := range v.Foot {
		if v.Foot[i].URL == active {
			v.Foot[i].Current = current
		}
	}
}

// option is one choice of a select.
type option struct {
	Value, Label string
	Selected     bool
}

// options builds a select's choices from value and label pairs, and marks
// the one whose value is selected.
func options(selected string, pairs ...string) []option {
	out := make([]option, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, option{Value: pairs[i], Label: pairs[i+1], Selected: pairs[i] == selected})
	}
	return out
}

// selectField is the argument of the "select" component.
type selectField struct {
	// ID defaults to "f-" and Name.
	ID, Name, Label string
	// LabelHidden keeps the label for screen readers only, where a table's
	// column already names the field.
	LabelHidden bool
	Hint        string
	Options     []option
}

// filterForm is the argument of the "filters" component: the form above a
// list that narrows it by text and by one choice.
type filterForm struct {
	// Action is the list's address, and where "Clear" goes.
	Action string
	// Label names the text field. Query is what was typed in it.
	Label, Query string
	Select       selectField
	// Tabs are links in the form that choose what the list shows, when it
	// has them.
	Tabs tabs
	// Filtered is true when the list is narrowed.
	Filtered bool
	// Target is the id of the list. htmx replaces it alone, with the
	// page's part of that name.
	Target string
	// Keep are values the form sends as they are, so that narrowing the
	// list keeps what else the address chose. Clear is where "Clear" goes
	// when that is not Action.
	Keep  []kept
	Clear string
}

// tabs is the argument of the "tabs" component: links of which one is
// where the page is, that choose what a list shows.
type tabs struct {
	// Label names the choice, for a screen reader.
	Label string
	// Target is the id of the list, which htmx replaces alone.
	Target string
	Tabs   []tab
}

// tab is one link of tabs.
type tab struct {
	Label, URL string
	Current    bool
}

// tabsOf builds tabs from value and label pairs. Each tab is the list at
// path with query, in which name is the tab's value; the one whose value is
// current is where the page is.
func tabsOf(label, target, path string, query url.Values, name, current string, pairs ...string) tabs {
	out := tabs{Label: label, Target: target}
	for i := 0; i+1 < len(pairs); i += 2 {
		q := url.Values{name: {pairs[i]}}
		for k, v := range query {
			q[k] = v
		}
		out.Tabs = append(out.Tabs, tab{Label: pairs[i+1], URL: pageURL(path, q, 0), Current: pairs[i] == current})
	}
	return out
}

// kept is a value a form sends on unchanged.
type kept struct {
	Name, Value string
}

// funcs are the functions templates may call.
var funcs = template.FuncMap{
	// dict builds the argument of a shared component from name and value
	// pairs: {{template "field" (dict "Name" "username" "Label" "Username")}}.
	"dict": func(pairs ...any) (map[string]any, error) {
		if len(pairs)%2 != 0 {
			return nil, errors.New("dict: a name has no value")
		}
		m := make(map[string]any, len(pairs)/2)
		for i := 0; i < len(pairs); i += 2 {
			name, ok := pairs[i].(string)
			if !ok {
				return nil, errors.New("dict: a name is not a string")
			}
			m[name] = pairs[i+1]
		}
		return m, nil
	},
}

// render executes a template into a buffer first, so a failure produces a
// clean 500 and never half a page.
func (h *handler) render(w http.ResponseWriter, t *template.Template, name string, data any, code int) {
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, name, data); err != nil {
		h.log.Error("render failed", "template", name, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Pages show live state.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write(buf.Bytes())
}

// show answers with a whole page. A view that carries an error is a refused
// form, and answers 422.
func show[T any](h *handler, w http.ResponseWriter, t *template.Template, v view, data T) {
	code := http.StatusOK
	if v.Error != "" {
		code = http.StatusUnprocessableEntity
	}
	showCode(h, w, t, v, data, code)
}

// showCode is show with the status code chosen by the caller.
//
// A browser's own request gets the whole page. A request from htmx gets the
// part it asked for: the page's content for the main region, or one region
// the page can render alone. The handler and what it read are the same.
func showCode[T any](h *handler, w http.ResponseWriter, t *template.Template, v view, data T, code int) {
	name := "layout"
	switch p := v.part; {
	case !p.asked:
	case p.target == mainID && len(v.Nav) == 0 && p.here == "":
		// A form's answer that has no rail. No page with a rail posts to
		// one, so this is not htmx's doing: it gets the whole page.
	case p.target == mainID && len(v.Nav) == 0:
		// The page has no rail and the one in the browser has: the browser
		// loads it whole.
		w.Header().Set("HX-Redirect", p.here)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		return
	case p.target == mainID:
		name = "partial"
	case t.Lookup(partPrefix+p.target) != nil:
		name = partPrefix + p.target
	}
	if p := v.part; p.asked && p.here == "" {
		// A form's answer. htmx would put the address the form was posted
		// to in the address bar, where reloading finds no page: the address
		// stays the page's own.
		push := "false"
		if v.address != "" {
			push = v.address
		}
		w.Header().Set("HX-Push-Url", push)
	}
	// What is sent depends on who asks.
	w.Header().Add("Vary", "HX-Request, HX-Target")
	h.render(w, t, name, pageView[T]{view: v, Data: data}, code)
}

// choice is a row of buttons of which one is pressed, each of which makes
// its change at once: the arguments of the choice component.
type choice struct {
	// Action is where a press is posted, Label what is chosen, for a screen
	// reader, and Name the name the pressed value is posted under.
	Action, Label, Name string
	// Keep are values posted with it as they are.
	Keep    []kept
	Options []chosen
	// Target is the id of the region htmx replaces alone, or empty.
	Target string
}

// chosen is one button of a choice.
type chosen struct {
	// ID is the button's id, which keeps the keyboard's focus on it when
	// the region it is in is replaced.
	ID, Value, Label string
	// Pressed is "true" or "false", as aria-pressed takes it.
	Pressed string
	// Title is shown when the pointer rests on the button.
	Title string
	// Class is "direct" or "draft" for the two modes that have a color.
	Class string
	// Icon names the picture the button shows in place of its label, which
	// is then read out and not seen: one the icon component draws.
	Icon string
	// Disabled says the button cannot be pressed now. Title says why.
	Disabled bool
}

// press builds the buttons of a choice from value and label pairs, with the
// one whose value is pressed marked. id starts each button's id.
func press(id, pressed string, pairs ...string) []chosen {
	out := make([]chosen, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, chosen{ID: id + "-" + pairs[i], Value: pairs[i], Label: pairs[i+1], Pressed: strconv.FormatBool(pairs[i] == pressed)})
	}
	return out
}

// noticeParam is the query parameter that names a notice.
const noticeParam = "notice"

// notice is a message a page shows after a change. A redirect names one by
// its key, so an address never carries text to display.
type notice struct {
	key, text string
	// warn marks a change that did not go all the way.
	warn bool
}

// notices holds every notice by its key. newNotice fills it.
var notices = map[string]notice{}

func newNotice(key, text string) notice {
	if _, taken := notices[key]; taken {
		panic("ui: two notices have the key " + key)
	}
	n := notice{key: key, text: text}
	notices[key] = n
	return n
}

func newWarning(key, text string) notice {
	n := newNotice(key, text)
	n.warn = true
	notices[key] = n
	return n
}

//nolint:gosec // messages about passwords and tokens, not credentials
var (
	noticeUserCreated   = newNotice("created", "The user was created.")
	noticeUserUpdated   = newNotice("updated", "The change was saved.")
	noticePasswordReset = newNotice("password-reset", "The password was reset. The user was signed out everywhere, the command line included, and their access tokens were revoked.")
	noticeTokensRevoked = newNotice("tokens-revoked", "The user's access tokens were revoked, and their command line was signed out.")
	noticePassword      = newNotice("password", "Your password was changed. Your other browsers were signed out.")
	noticeTheme         = newNotice("theme", "The theme was changed.")
	noticeSessions      = newNotice("sessions", "Your other browsers were signed out.")
	noticeTokenRevoked  = newNotice("token-revoked", "The access token was revoked.")
	noticeCLIApproved   = newNotice("cli-approved", "The CLI is signed in. You can close this page.")
	noticeCLIClosed     = newNotice("cli-closed", "The machine was signed out. Anything using its sign-in, a relay included, stops.")
	noticeCLIDenied     = newNotice("cli-denied", "The sign-in was denied. The CLI was not signed in.")

	noticeNamespaceAdded   = newNotice("namespace-added", "The namespace was made. It has one rack, default, and no connections yet.")
	noticeNamespaceMade    = newNotice("namespace-made", "The namespace was made. Its owner finds it in the list of namespaces at the top of their pages.")
	noticeNamespaceRemoved = newNotice("namespace-removed", "The namespace was removed, with everything it held.")
	noticeSharingSaved     = newNotice("sharing-saved", "The change was saved.")

	noticeInvited            = newNotice("invited", "The invitation was sent. It waits on that person's own pages, and is listed below until they answer.")
	noticeInvitationGone     = newNotice("invitation-withdrawn", "The invitation was withdrawn.")
	noticeInvitationAccepted = newNotice("invitation-accepted", "You are in the namespace now.")
	noticeInvitationDeclined = newNotice("invitation-declined", "The invitation was declined.")
	noticeMemberRole         = newNotice("member-role", "The member's role was changed.")
	noticeMemberRemoved      = newNotice("member-removed", "The member was removed. The access tokens they made for this namespace's racks stopped working.")
	noticeGroupMade          = newNotice("group-made", "The group was made. Add members to it below.")
	noticeGroupRemoved       = newNotice("group-removed", "The group was removed. Its members are still in the namespace.")
	noticeGroupMember        = newNotice("group-member", "They are in the group now.")
	noticeGroupMemberRemoved = newNotice("group-member-removed", "They were taken out of the group, and are still in the namespace.")
	noticeRackGiven          = newNotice("rack-given", "The rack was given.")
	noticeRackTaken          = newNotice("rack-taken", "The rack was taken back. Somebody given it another way still has it.")
	noticeLeft               = newNotice("left", "You left the namespace. The access tokens you made for its racks stopped working.")

	noticeConnectionAdded   = newNotice("connection-added", "The connection was added. Include it in a rack to offer its tools to agents.")
	noticeHostedAdded       = newNotice("hosted-added", "The connection was added. Set up its account below, then include it in a rack to offer its tools to agents.")
	noticeConnectionRemoved = newNotice("connection-removed", "The connection was removed.")
	noticeRelayDisconnected = newNotice("relay-disconnected", "The relay was disconnected. It stays away until it is started again on its machine.")
	noticeRelayForgotten    = newNotice("relay-forgotten", "The relay was forgotten. Its servers and their tools are no longer offered.")
	noticeRefreshed         = newNotice("refreshed", "The tools were listed again.")
	noticeCredentialSaved   = newNotice("credential-saved", "The credential was replaced.")
	noticeRackAdded         = newNotice("rack-added", "The rack was made. It offers nothing until you include a connection.")
	noticeRackRemoved       = newNotice("rack-removed", "The rack was removed, and the access tokens made for it were revoked.")
	noticeIncluded          = newNotice("included", "The connection is in the rack. Set the tools that should differ from its starting mode.")
	noticeStartSet          = newNotice("start-set", "The starting mode was set. Every tool without a mode of its own follows it, the ones added since included.")
	noticeDraftApplying     = newNotice("draft-applying", "The draft is being applied. Its steps run in order, and this page shows how each one went.")
	noticeDraftNoted        = newNotice("draft-noted", "The draft was sent back with your note. The agent reads it with the draft.")
	noticeDraftDiscarded    = newNotice("draft-discarded", "The draft was discarded. Nothing in it ran.")
	noticeExcluded          = newNotice("excluded", "The connection was taken out of the rack. Agents given the rack no longer see its tools.")
	noticeToolAccepted      = newNotice("tool-accepted", "The tool's new definition was accepted. Agents can call it again.")
	noticeRaised            = newNotice("raised", "The tools are raised. Until the time shown, a call to them runs at once.")
	noticeLowered           = newNotice("lowered", "The raise was ended. The tool needs a draft again.")
	noticePublished         = newNotice("published", "The connection is published. Anybody can read what it is, and anybody with an account here can add it and call its tools as you.")
	noticeUnpublished       = newNotice("unpublished", "The connection is not published any more. Everybody who added it lost it.")
	noticePublishedAdded    = newNotice("published-added", "The connection was added. Its tools run as the person who published it. Include it in a rack to offer them to agents.")
	noticePublishingSaved   = newNotice("publishing-saved", "The change was saved.")
	noticeModesStale        = newWarning("modes-stale", "Some tools changed while you were looking and were left as they were. Read them again.")
)

// refused is what a person is told when the core says they may not do what
// a page asked for. The pages offer nothing a signed-in person may not do,
// so this answers a request made some other way.
const refused = "You may not do this."

// answer handles what a workflow answered when showing a page, and reports
// whether the page can go on: false when it has already answered 404, 403
// or 500.
func (h *handler) answer(w http.ResponseWriter, r *http.Request, what string, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, core.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, core.ErrRefused), errors.Is(err, core.ErrNotSignedIn):
		http.Error(w, refused, http.StatusForbidden)
	default:
		h.fail(w, what, err)
	}
	return false
}

// fail answers a request whose cause is not for the browser.
func (h *handler) fail(w http.ResponseWriter, what string, err error) {
	h.log.Error(what, "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

// seeOther sends the browser to a path on this server. Callers pass a path
// they built, or one that went through core.SafeNext.
func seeOther(w http.ResponseWriter, r *http.Request, to string) {
	http.Redirect(w, r, to, http.StatusSeeOther) //nolint:gosec // see above
}

// redirectNotice sends the browser to a path on this server, which shows n.
func redirectNotice(w http.ResponseWriter, r *http.Request, to string, n notice) {
	sep := "?"
	if strings.Contains(to, "?") {
		sep = "&"
	}
	seeOther(w, r, to+sep+noticeParam+"="+n.key)
}

// pathID reads a numeric id from the request's address.
func pathID(r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, name), 10, 64)
	return id, err == nil
}

// change is one change a form asks for, and how its request is answered.
type change struct {
	// what names the change in the log: "connection removed".
	what string
	// attrs are logged with a change that worked.
	attrs []any
	// again shows the page the form was on, with why the change was
	// refused.
	again func(problem string)
	// to is where the browser goes when the change worked, to be shown
	// notice.
	to     string
	notice notice
}

// settle answers a request for a change that ended with err: 404 when what
// it was about is not there, or is not this person's; the page again when
// the change was refused; and otherwise on to the next page.
func (h *handler) settle(w http.ResponseWriter, r *http.Request, err error, c change) {
	switch text := core.UserText(err); {
	case errors.Is(err, core.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, core.ErrRefused), errors.Is(err, core.ErrNotSignedIn):
		http.Error(w, refused, http.StatusForbidden)
	case text != "":
		c.again(text)
	case err != nil:
		h.fail(w, "failed: "+c.what, err)
	default:
		h.log.Info(c.what, append([]any{"by", actor(r).Person.Username}, c.attrs...)...)
		redirectNotice(w, r, c.to, c.notice)
	}
}
