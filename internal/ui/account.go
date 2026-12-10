package ui

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
)

// A person's own account: their password, the browsers they are signed in
// from, their access tokens, and the page that approves a CLI sign-in.

const (
	accountPath = "/account"
	tokensPath  = accountPath + "/tokens"
	cliPath     = accountPath + "/cli"
)

// mountAccount registers the account pages on a router that already
// requires a browser session.
func (h *handler) mountAccount(r chi.Router) {
	r.Get(accountPath, h.serveAccount)
	r.Post(tokensPath, h.postToken)
	r.Post(tokensPath+"/{id}/revoke", h.postTokenRevoke)
	r.Post(accountPath+"/sessions/close-others", h.postCloseOthers)
	r.Post(cliPath+"/{id}/close", h.postCLIClose)
	r.Get(auth.PasswordPath, h.servePassword)
	r.Post(auth.PasswordPath, h.postPassword)
	r.Get(api.DevicePath, h.serveDevice)
	r.Post(api.DeviceCheckPath, h.postDeviceCheck)
	r.Post(api.DevicePath, h.postDevice)
}

// roleName is how a page names what a person may do.
func roleName(admin bool) string {
	if admin {
		return "administrator"
	}
	return "user"
}

type sessionRow struct {
	CreatedAt, LastSeen, Method string
	Current                     bool
}

// tokenRow is an access token as the "tokens" partial lists it.
type tokenRow struct {
	ID                                       int64
	Name, Prefix, Created, LastUsed, Expires string
	// RevokeURL is where the form that revokes it posts.
	RevokeURL string
}

// tokenRows prepares tokens for a page. base is the address their
// revocations are posted below.
func tokenRows(tokens []auth.Token, base string) []tokenRow {
	when := func(t *time.Time) string {
		if t == nil {
			return "never"
		}
		return t.UTC().Format(timeLayout)
	}
	rows := make([]tokenRow, 0, len(tokens))
	for _, t := range tokens {
		rows = append(rows, tokenRow{
			ID: t.ID, Name: t.Name, Prefix: t.Prefix,
			Created:   t.CreatedAt.UTC().Format(timeLayout),
			LastUsed:  when(t.LastUsed),
			Expires:   when(t.ExpiresAt),
			RevokeURL: base + "/" + strconv.FormatInt(t.ID, 10) + "/revoke",
		})
	}
	return rows
}

// cliRow is a machine the CLI is signed in on, as the "cli-sessions" partial
// lists it.
type cliRow struct {
	ID                               int64
	Name, Created, LastUsed, Expires string
	// CloseURL is where the form that signs it out posts.
	CloseURL string
}

// cliRows prepares CLI sign-ins for a page. base is the address their
// sign-outs are posted below.
func cliRows(signIns []auth.CLISession, base string) []cliRow {
	rows := make([]cliRow, 0, len(signIns))
	for _, c := range signIns {
		rows = append(rows, cliRow{
			ID: c.ID, Name: c.Name,
			Created:  c.CreatedAt.UTC().Format(timeLayout),
			LastUsed: c.LastUsed.UTC().Format(timeLayout),
			Expires:  c.ExpiresAt.UTC().Format(timeLayout),
			CloseURL: base + "/" + strconv.FormatInt(c.ID, 10) + "/close",
		})
	}
	return rows
}

const day = 24 * time.Hour

// lifetimes are the choices of how long a new token lasts, by the value the
// form posts. Zero is forever.
var lifetimes = map[string]time.Duration{
	"30":    30 * day,
	"90":    90 * day,
	"365":   365 * day,
	"never": 0,
}

// lifetimeField is the form's select, with 90 days chosen.
func lifetimeField() selectField {
	return selectField{Name: "lifetime", Label: "Expires", Options: options("90",
		"30", "in 30 days", "90", "in 90 days", "365", "in a year", "never", "never")}
}

type accountData struct {
	// Role is "administrator" or "user".
	Role string
	// PasswordLabel is the text of the link to the password page.
	PasswordLabel string
	Sessions      []sessionRow
	// Others is true when the user is signed in somewhere else as well.
	Others bool
	// CLI are the machines the CLI is signed in on.
	CLI      []cliRow
	Tokens   []tokenRow
	Lifetime selectField
	// NewToken is a token made by this request, shown this once.
	NewToken string
	// HasTools is true when the server has a gateway.
	HasTools bool
}

func (h *handler) serveAccount(w http.ResponseWriter, r *http.Request) {
	h.renderAccount(w, r, "", "")
}

// renderAccount shows the account page. newToken is a token this request
// made; problem is why a form on the page was refused.
func (h *handler) renderAccount(w http.ResponseWriter, r *http.Request, newToken, problem string) {
	user := currentUser(r)
	var current *auth.Session
	if sess, ok := auth.SessionFrom(r.Context()); ok {
		current = &sess
	}
	sessions, err := h.opts.Auth.Sessions(r.Context(), user.ID, current)
	if err != nil {
		h.fail(w, "listing sessions failed", err)
		return
	}
	tokens, err := h.opts.Auth.Tokens(r.Context(), user.ID)
	if err != nil {
		h.fail(w, "listing tokens failed", err)
		return
	}
	signIns, err := h.opts.Auth.CLISessions(r.Context(), user.ID)
	if err != nil {
		h.fail(w, "listing CLI sign-ins failed", err)
		return
	}
	data := accountData{
		CLI:           cliRows(signIns, cliPath),
		Role:          roleName(user.Admin()),
		PasswordLabel: "Set a password",
		Tokens:        tokenRows(tokens, tokensPath),
		Lifetime:      lifetimeField(),
		NewToken:      newToken,
		HasTools:      h.opts.Gateway != nil,
	}
	if user.HasPassword {
		data.PasswordLabel = "Change password"
	}
	for _, s := range sessions {
		data.Sessions = append(data.Sessions, sessionRow{
			CreatedAt: s.CreatedAt.UTC().Format(timeLayout),
			LastSeen:  s.LastSeen.UTC().Format(timeLayout),
			Method:    s.Method,
			Current:   s.Current,
		})
		data.Others = data.Others || !s.Current
	}
	v := h.userView(r, "Your account", accountPath)
	v.Error = problem
	show(h, w, h.t.account, v, data)
}

func (h *handler) postToken(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	lifetime, ok := lifetimes[r.PostFormValue("lifetime")]
	if !ok {
		h.renderAccount(w, r, "", "Choose when the token expires.")
		return
	}
	plain, _, err := h.opts.Auth.CreateToken(r.Context(), currentUser(r).ID, r.PostFormValue("name"), lifetime)
	if text := userText(err); text != "" {
		h.renderAccount(w, r, "", text)
		return
	}
	if err != nil {
		h.fail(w, "creating a token failed", err)
		return
	}
	// Shown in this response and nowhere else: a redirect would have to
	// carry the token in an address.
	h.renderAccount(w, r, plain, "")
}

func (h *handler) postTokenRevoke(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		http.NotFound(w, r)
		return
	}
	// A token that is not this person's is not found.
	err := h.opts.Auth.RevokeToken(r.Context(), currentUser(r).ID, id)
	h.settle(w, r, err, change{
		what:  "access token revoked",
		attrs: []any{"token", id},
		again: func(problem string) { h.renderAccount(w, r, "", problem) },
		to:    accountPath, notice: noticeTokenRevoked,
	})
}

func (h *handler) postCLIClose(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		http.NotFound(w, r)
		return
	}
	// A sign-in that is not this person's is not found.
	err := h.opts.Auth.CloseCLISession(r.Context(), currentUser(r).ID, id)
	h.settle(w, r, err, change{
		what:  "CLI signed out",
		attrs: []any{"cli_session", id},
		again: func(problem string) { h.renderAccount(w, r, "", problem) },
		to:    accountPath, notice: noticeCLIClosed,
	})
}

func (h *handler) postCloseOthers(w http.ResponseWriter, r *http.Request) {
	var err error
	if sess, ok := auth.SessionFrom(r.Context()); ok {
		err = h.opts.Auth.CloseOtherSessions(r.Context(), currentUser(r).ID, sess)
	}
	h.settle(w, r, err, change{
		what:  "other sessions closed",
		again: func(problem string) { h.renderAccount(w, r, "", problem) },
		to:    accountPath, notice: noticeSessions,
	})
}

type passwordData struct {
	// Heading is the page's heading: there is a password to change, or
	// none yet.
	Heading             string
	HasPassword, Forced bool
	MinLen              int
}

// renderPassword shows the password form, with why it was refused.
func (h *handler) renderPassword(w http.ResponseWriter, r *http.Request, problem string) {
	user := currentUser(r)
	data := passwordData{Heading: "Set a password", HasPassword: user.HasPassword, Forced: user.MustChangePassword, MinLen: auth.MinPasswordLen}
	if user.HasPassword {
		data.Heading = "Change password"
	}
	v := h.view(r, "Password")
	v.Error = problem
	show(h, w, h.t.password, v, data)
}

func (h *handler) servePassword(w http.ResponseWriter, r *http.Request) {
	h.renderPassword(w, r, "")
}

func (h *handler) postPassword(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	next := r.PostFormValue("new")

	var err error
	if next != r.PostFormValue("confirm") {
		err = &auth.PasswordError{Reason: "The two new passwords are not the same."}
	} else {
		var keep *auth.Session
		if sess, ok := auth.SessionFrom(r.Context()); ok {
			keep = &sess
		}
		err = h.opts.Auth.ChangePassword(r.Context(), currentUser(r).ID, r.PostFormValue("current"), next, keep)
	}
	h.settle(w, r, err, change{
		what:  "password changed",
		again: func(problem string) { h.renderPassword(w, r, problem) },
		to:    accountPath, notice: noticePassword,
	})
}

// Approving a CLI sign-in.

type deviceData struct {
	// Pending is the sign-in waiting for an answer, or nil.
	Pending *auth.PendingDevice
	// Started is how long ago that sign-in was started, in words.
	Started string
	// Entered is the code as typed, to correct.
	Entered string
	// CheckURL is where the typed code is posted.
	CheckURL string
}

// startedAgo says how long ago a sign-in was started.
func startedAgo(age time.Duration) string {
	switch minutes := int(age / time.Minute); {
	case minutes < 1:
		return "less than a minute ago"
	case minutes == 1:
		return "1 minute ago"
	default:
		return strconv.Itoa(minutes) + " minutes ago"
	}
}

// renderDevice shows the page that approves a CLI sign-in, with why a code
// or an answer was refused.
func (h *handler) renderDevice(w http.ResponseWriter, r *http.Request, data deviceData, problem string) {
	v := h.view(r, "Sign in the CLI")
	v.Error = problem
	data.CheckURL = api.DeviceCheckPath
	show(h, w, h.t.device, v, data)
}

// serveDevice shows the form the code is typed into. A code in the address
// is ignored: an address is logged, remembered by the browser, and can be
// sent to someone, so the code travels only in the body of a form's post.
func (h *handler) serveDevice(w http.ResponseWriter, r *http.Request) {
	h.renderDevice(w, r, deviceData{}, "")
}

// postDeviceCheck shows who is asking to sign in with the code a person
// typed. It changes nothing: approving is a second form.
func (h *handler) postDeviceCheck(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	data := deviceData{Entered: r.PostFormValue("user_code")}
	pending, err := h.opts.Auth.LookupDevice(r.Context(), currentUser(r).ID, data.Entered)
	switch text := userText(err); {
	case text != "":
		h.renderDevice(w, r, data, text)
	case err != nil:
		h.fail(w, "looking up a CLI sign-in failed", err)
	default:
		data.Pending, data.Started = &pending, startedAgo(pending.Age)
		h.renderDevice(w, r, data, "")
	}
}

func (h *handler) postDevice(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	c := change{
		what:  "CLI sign-in denied",
		again: func(problem string) { h.renderDevice(w, r, deviceData{}, problem) },
		to:    api.DevicePath, notice: noticeCLIDenied,
	}
	approve := r.PostFormValue("decision") == "approve"
	if approve {
		c.what, c.notice = "CLI sign-in approved", noticeCLIApproved
	}
	h.settle(w, r, h.opts.Auth.DecideDevice(r.Context(), currentUser(r).ID, r.PostFormValue("user_code"), approve), c)
}
