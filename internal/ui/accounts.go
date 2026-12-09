package ui

import (
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/gateway"
)

// maxFormBytes bounds a posted form.
const maxFormBytes = 1 << 20

// notices are the messages a page shows after a change. A redirect names one
// by key, so the address never carries text to display.
//
//nolint:gosec // messages about passwords and tokens, not credentials
var notices = map[string]string{
	"created":        "The user was created.",
	"updated":        "The change was saved.",
	"password-reset": "The password was reset. The user was signed out everywhere, and their access tokens were revoked.",
	"tokens-revoked": "The user's access tokens were revoked.",
	"password":       "Your password was changed. Your other browsers were signed out.",
	"sessions":       "Your other browsers were signed out.",
	"token-revoked":  "The access token was revoked.",
	"cli-approved":   "The CLI is signed in. You can close this page.",
	"cli-denied":     "The sign-in was denied. The CLI was not signed in.",

	"connection-added":   "The connection was added. Its tools are hidden until you turn them on.",
	"connection-removed": "The connection was removed.",
	"refreshed":          "The tools were listed again.",
	"credential-saved":   "The credential was replaced.",
	"modes-saved":        "The modes were saved.",
	"tool-accepted":      "The tool's new definition was accepted. Agents can call it again.",
}

// warnings are notices for a change that did not go all the way.
var warnings = map[string]string{
	"modes-stale": "Some tools changed while you were looking and were left as they were. Read them again.",
}

// accountTemplates holds the pages that exist only with sign-in.
type accountTemplates struct {
	login, password, account, users, user, device, signedOut *template.Template
}

func parseAccountTemplates(parse func(files ...string) *template.Template) accountTemplates {
	return accountTemplates{
		login:     parse("templates/login.html"),
		password:  parse("templates/password.html"),
		account:   parse("templates/account.html"),
		users:     parse("templates/users.html"),
		user:      parse("templates/user.html"),
		device:    parse("templates/device.html"),
		signedOut: parse("templates/signedout.html"),
	}
}

// mountAccounts registers sign-in, the account pages, and the users pages.
// admin is the router group that already requires an administrator.
func (h *handler) mountAccounts(r, admin chi.Router) {
	r.Get(auth.LoginPath, h.serveLogin)
	r.Post(auth.LoginPath, h.postLogin)
	r.Post("/logout", h.postLogout)
	if h.opts.OIDC != nil {
		r.Get(auth.OIDCLoginPath, h.serveOIDCLogin)
		r.Get(auth.OIDCCallbackPath, h.serveOIDCCallback)
	}

	r.Group(func(r chi.Router) {
		// A browser session only: an access token must not reach a person's
		// password or tokens, or approve a sign-in for another token.
		r.Use(auth.RequireSession)
		r.Get("/device", h.serveDevice)
		r.Post("/device", h.postDevice)
		r.Post("/account/tokens", h.postToken)
		r.Post("/account/tokens/{id}/revoke", h.postTokenRevoke)
		r.Get("/account", h.serveAccount)
		r.Get(auth.PasswordPath, h.servePassword)
		r.Post(auth.PasswordPath, h.postPassword)
		r.Post("/account/sessions/close-others", h.postCloseOthers)
	})

	admin.Get("/admin/users", h.serveUsers)
	admin.Post("/admin/users", h.postUser)
	admin.Get("/admin/users/{id}", h.serveUser)
	admin.Post("/admin/users/{id}/admin", h.postUserAdmin)
	admin.Post("/admin/users/{id}/disabled", h.postUserDisabled)
	admin.Post("/admin/users/{id}/password", h.postUserPassword)
	admin.Post("/admin/users/{id}/tokens/revoke", h.postUserTokens)
	admin.Post("/admin/users/{id}/tokens/{token}/revoke", h.postUserToken)
}

// userText returns the text of an error written for the person using
// toolrack, or "" when err is anything else and must stay in the log.
func userText(err error) string {
	var ue auth.UserError
	if errors.As(err, &ue) {
		return ue.Error()
	}
	var pe *auth.PasswordError
	if errors.As(err, &pe) {
		return pe.Error()
	}
	var ge gateway.UserError
	if errors.As(err, &ge) {
		return ge.Error()
	}
	return ""
}

// fail answers a request whose cause is not for the browser.
func (h *handler) fail(w http.ResponseWriter, what string, err error) {
	h.log.Error(what, "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

// seeOther sends the browser to a path on this server. Callers pass a path
// they built, or one that went through auth.SafeNext.
func seeOther(w http.ResponseWriter, r *http.Request, to string) {
	http.Redirect(w, r, to, http.StatusSeeOther) //nolint:gosec // see above
}

// Sign-in and sign-out.

type loginData struct {
	Next, Username string
	// OIDCURL and OIDCLabel are the link to the provider, when there is one.
	OIDCURL, OIDCLabel string
}

// loginView is the sign-in page, with the provider's button when sign-in
// through a provider is on.
func (h *handler) loginView(r *http.Request, data loginData) view {
	v := h.view(r, "Sign in")
	if h.opts.OIDC != nil {
		data.OIDCURL, data.OIDCLabel = oidcLoginURL(data.Next), h.opts.OIDCLabel
	}
	v.Data = data
	return v
}

func (h *handler) serveLogin(w http.ResponseWriter, r *http.Request) {
	next := auth.SafeNext(r.URL.Query().Get("next"))
	if _, ok := auth.UserFrom(r.Context()); ok {
		seeOther(w, r, next)
		return
	}
	h.render(w, h.acct.login, "layout", h.loginView(r, loginData{Next: next}))
}

func (h *handler) postLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	username := r.PostFormValue("username")
	next := auth.SafeNext(r.PostFormValue("next"))

	value, err := h.opts.Auth.Login(r.Context(), username, r.PostFormValue("password"), h.opts.Auth.ClientAddr(r))
	if text := userText(err); text != "" {
		v := h.loginView(r, loginData{Next: next, Username: username})
		v.Error = text
		code := http.StatusUnauthorized
		if errors.Is(err, auth.ErrThrottled) {
			code = http.StatusTooManyRequests
		}
		h.renderStatus(w, h.acct.login, "layout", v, code)
		return
	}
	if err != nil {
		h.fail(w, "sign-in failed", err)
		return
	}
	// A browser that was already signed in gets a new session, not a second one.
	if old, ok := auth.SessionFrom(r.Context()); ok {
		_ = h.opts.Auth.CloseSession(r.Context(), old)
	}
	h.opts.Auth.SetSessionCookie(w, value)
	seeOther(w, r, next)
}

type signedOutData struct {
	// ProviderLogout is where the person can end their session at the
	// provider, when they signed in through it.
	ProviderLogout string
}

func (h *handler) postLogout(w http.ResponseWriter, r *http.Request) {
	sess, signedIn := auth.SessionFrom(r.Context())
	if signedIn {
		if err := h.opts.Auth.CloseSession(r.Context(), sess); err != nil {
			h.fail(w, "sign-out failed", err)
			return
		}
	}
	h.opts.Auth.ClearSessionCookie(w)
	if !signedIn || sess.Method != auth.MethodOIDC || h.opts.OIDC == nil {
		seeOther(w, r, auth.LoginPath)
		return
	}
	// The provider's own session is offered as a link on a page of ours,
	// not as a redirect: this response answers a form post, and the
	// Content-Security-Policy keeps a form from ending up on another site.
	v := h.view(r, "Signed out")
	v.User, v.CSRF = nil, ""
	v.Data = signedOutData{ProviderLogout: h.opts.OIDC.LogoutURL(r.Context())}
	h.render(w, h.acct.signedOut, "layout", v)
}

// The signed-in user's own account.

type sessionRow struct {
	CreatedAt, LastSeen, Method string
	Current                     bool
}

type tokenRow struct {
	ID                                             int64
	Name, Prefix, Kind, Created, LastUsed, Expires string
}

// tokenRows prepares tokens for a page.
func tokenRows(tokens []auth.Token) []tokenRow {
	when := func(t *time.Time) string {
		if t == nil {
			return "never"
		}
		return t.UTC().Format(timeLayout)
	}
	rows := make([]tokenRow, 0, len(tokens))
	for _, t := range tokens {
		rows = append(rows, tokenRow{
			ID: t.ID, Name: t.Name, Prefix: t.Prefix, Kind: t.Kind,
			Created:  t.CreatedAt.UTC().Format(timeLayout),
			LastUsed: when(t.LastUsed),
			Expires:  when(t.ExpiresAt),
		})
	}
	return rows
}

// lifetime is one choice of how long a new token lasts.
type lifetime struct {
	Value, Label string
	Default      bool
	d            time.Duration
}

const day = 24 * time.Hour

var lifetimes = []lifetime{
	{Value: "30", Label: "in 30 days", d: 30 * day},
	{Value: "90", Label: "in 90 days", d: 90 * day, Default: true},
	{Value: "365", Label: "in a year", d: 365 * day},
	{Value: "never", Label: "never"},
}

type accountData struct {
	Sessions []sessionRow
	// Others is true when the user is signed in somewhere else as well.
	Others    bool
	Tokens    []tokenRow
	Lifetimes []lifetime
	// NewToken is a token made by this request, shown this once.
	NewToken string
	// AgentAddress is where an agent reaches this person's tools, or empty
	// when the server has no gateway.
	AgentAddress string
}

func (h *handler) serveAccount(w http.ResponseWriter, r *http.Request) {
	h.renderAccount(w, r, "", "")
}

// renderAccount shows the account page. newToken is a token this request
// made; problem is why a form on the page was refused.
func (h *handler) renderAccount(w http.ResponseWriter, r *http.Request, newToken, problem string) {
	user, _ := auth.UserFrom(r.Context())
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
	data := accountData{Lifetimes: lifetimes, NewToken: newToken, Tokens: tokenRows(tokens)}
	if h.opts.Gateway != nil {
		data.AgentAddress = h.agentAddress(r)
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
	v := h.railView(r, "Your account", "/account")
	v.Data = data
	code := http.StatusOK
	if problem != "" {
		v.Error, code = problem, http.StatusUnprocessableEntity
	}
	h.renderStatus(w, h.acct.account, "layout", v, code)
}

func (h *handler) postToken(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	user, _ := auth.UserFrom(r.Context())
	var chosen *lifetime
	for i := range lifetimes {
		if lifetimes[i].Value == r.PostFormValue("lifetime") {
			chosen = &lifetimes[i]
		}
	}
	if chosen == nil {
		h.renderAccount(w, r, "", "Choose when the token expires.")
		return
	}
	plain, _, err := h.opts.Auth.CreateToken(r.Context(), user.ID, r.PostFormValue("name"), auth.KindPersonal, chosen.d)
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
	user, _ := auth.UserFrom(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err == nil {
		err = h.opts.Auth.RevokeToken(r.Context(), user.ID, id)
	}
	if errors.Is(err, auth.ErrNotFound) || errors.Is(err, strconv.ErrSyntax) || errors.Is(err, strconv.ErrRange) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		h.fail(w, "revoking a token failed", err)
		return
	}
	seeOther(w, r, "/account?notice=token-revoked")
}

// Approving a CLI sign-in.

type deviceData struct {
	// Pending is the sign-in waiting for an answer, or nil.
	Pending *auth.PendingDevice
	// Entered is the code as typed, to correct.
	Entered string
}

func (h *handler) serveDevice(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFrom(r.Context())
	v := h.view(r, "Sign in the CLI")
	data := deviceData{Entered: r.URL.Query().Get("user_code")}
	code := http.StatusOK
	if data.Entered != "" {
		pending, err := h.opts.Auth.LookupDevice(r.Context(), user.ID, data.Entered)
		switch text := userText(err); {
		case text != "":
			v.Error, code = text, http.StatusUnprocessableEntity
		case err != nil:
			h.fail(w, "looking up a CLI sign-in failed", err)
			return
		default:
			data.Pending = &pending
		}
	}
	v.Data = data
	h.renderStatus(w, h.acct.device, "layout", v, code)
}

func (h *handler) postDevice(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	user, _ := auth.UserFrom(r.Context())
	approve := r.PostFormValue("decision") == "approve"
	err := h.opts.Auth.DecideDevice(r.Context(), user.ID, r.PostFormValue("user_code"), approve)
	if text := userText(err); text != "" {
		v := h.view(r, "Sign in the CLI")
		v.Error = text
		v.Data = deviceData{}
		h.renderStatus(w, h.acct.device, "layout", v, http.StatusUnprocessableEntity)
		return
	}
	if err != nil {
		h.fail(w, "answering a CLI sign-in failed", err)
		return
	}
	if approve {
		seeOther(w, r, "/device?notice=cli-approved")
		return
	}
	seeOther(w, r, "/device?notice=cli-denied")
}

type passwordData struct {
	HasPassword, Forced bool
	MinLen              int
}

func (h *handler) passwordView(r *http.Request) view {
	user, _ := auth.UserFrom(r.Context())
	v := h.view(r, "Password")
	v.Data = passwordData{HasPassword: user.HasPassword, Forced: user.MustChangePassword, MinLen: auth.MinPasswordLen}
	return v
}

func (h *handler) servePassword(w http.ResponseWriter, r *http.Request) {
	h.render(w, h.acct.password, "layout", h.passwordView(r))
}

func (h *handler) postPassword(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	user, _ := auth.UserFrom(r.Context())
	next := r.PostFormValue("new")

	var err error
	if next != r.PostFormValue("confirm") {
		err = &auth.PasswordError{Reason: "The two new passwords are not the same."}
	} else {
		var keep *auth.Session
		if sess, ok := auth.SessionFrom(r.Context()); ok {
			keep = &sess
		}
		err = h.opts.Auth.ChangePassword(r.Context(), user.ID, r.PostFormValue("current"), next, keep)
	}
	if text := userText(err); text != "" {
		v := h.passwordView(r)
		v.Error = text
		h.renderStatus(w, h.acct.password, "layout", v, http.StatusUnprocessableEntity)
		return
	}
	if err != nil {
		h.fail(w, "changing a password failed", err)
		return
	}
	h.log.Info("password changed", "user", user.Username)
	seeOther(w, r, "/account?notice=password")
}

func (h *handler) postCloseOthers(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFrom(r.Context())
	if sess, ok := auth.SessionFrom(r.Context()); ok {
		if err := h.opts.Auth.CloseOtherSessions(r.Context(), user.ID, sess); err != nil {
			h.fail(w, "closing sessions failed", err)
			return
		}
	}
	seeOther(w, r, "/account?notice=sessions")
}

// The users pages, for administrators.

type userForm struct {
	Username, DisplayName string
	Admin                 bool
}

type usersData struct {
	Users []auth.User
	// Query and Role are the filter as given. Filtered is true when either
	// narrows the list.
	Query, Role string
	Filtered    bool
	Pager       pager
	Form        userForm
	MinLen      int
}

// usersPerPage is how many accounts one page of the users list shows.
const usersPerPage = 20

// renderUsers shows the list, with the new-user form as it was posted when
// the post was refused.
func (h *handler) renderUsers(w http.ResponseWriter, r *http.Request, form userForm, problem string) {
	q := r.URL.Query()
	data := usersData{Query: strings.TrimSpace(q.Get("q")), Form: form, MinLen: auth.MinPasswordLen}
	if role := q.Get("role"); role == auth.RoleAdmin || role == auth.RoleUser {
		data.Role = role
	}
	data.Filtered = data.Query != "" || data.Role != ""
	page := pageNumber(q.Get("page"))

	find := func() (total int, err error) {
		data.Users, total, err = h.opts.Auth.FindUsers(r.Context(), auth.UserFilter{
			Query: data.Query, Role: data.Role, Limit: usersPerPage, Offset: (page - 1) * usersPerPage,
		})
		return total, err
	}
	total, err := find()
	if last := lastPage(total, usersPerPage); err == nil && page > last {
		// A page past the end, from an old link or a shrunken list: show the
		// last one there is.
		page = last
		total, err = find()
	}
	if err != nil {
		h.fail(w, "listing users failed", err)
		return
	}
	data.Pager = newPager("/admin/users", url.Values{"q": {data.Query}, "role": {data.Role}}, page, usersPerPage, total)

	v := h.adminView(r, "Users", "/admin/users")
	v.Data = data
	code := http.StatusOK
	if problem != "" {
		v.Error, code = problem, http.StatusUnprocessableEntity
	}
	h.renderStatus(w, h.acct.users, "layout", v, code)
}

func (h *handler) serveUsers(w http.ResponseWriter, r *http.Request) {
	h.renderUsers(w, r, userForm{}, "")
}

func (h *handler) postUser(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	actor, _ := auth.UserFrom(r.Context())
	form := userForm{
		Username:    r.PostFormValue("username"),
		DisplayName: r.PostFormValue("display_name"),
		Admin:       r.PostFormValue("admin") == "1",
	}
	var (
		created auth.User
		err     error
	)
	// CreateUser allows an empty password, for accounts that sign in through
	// a provider. This form does not make those.
	if r.PostFormValue("password") == "" {
		err = &auth.PasswordError{Reason: "A new user needs a temporary password."}
	} else {
		created, err = h.createUser(r, form)
	}
	if text := userText(err); text != "" {
		h.renderUsers(w, r, form, text)
		return
	}
	if err != nil {
		h.fail(w, "creating a user failed", err)
		return
	}
	h.log.Info("user created", "by", actor.Username, "username", created.Username, "admin", created.IsAdmin)
	seeOther(w, r, "/admin/users/"+strconv.FormatInt(created.ID, 10)+"?notice=created")
}

type userData struct {
	Subject auth.User
	Created string
	MinLen  int
	// Tokens are the subject's live access tokens.
	Tokens []tokenRow
}

// subject returns the user a /admin/users/{id} request is about, or answers
// 404 and returns false.
func (h *handler) subject(w http.ResponseWriter, r *http.Request) (auth.User, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return auth.User{}, false
	}
	u, err := h.opts.Auth.UserByID(r.Context(), id)
	if errors.Is(err, auth.ErrNotFound) {
		http.NotFound(w, r)
		return auth.User{}, false
	}
	if err != nil {
		h.fail(w, "reading a user failed", err)
		return auth.User{}, false
	}
	return u, true
}

func (h *handler) renderUser(w http.ResponseWriter, r *http.Request, u auth.User, problem string) {
	tokens, err := h.opts.Auth.Tokens(r.Context(), u.ID)
	if err != nil {
		h.fail(w, "listing a user's tokens failed", err)
		return
	}
	v := h.adminView(r, u.Username, "/admin/users")
	v.Data = userData{Subject: u, Created: u.CreatedAt.UTC().Format(timeLayout), MinLen: auth.MinPasswordLen, Tokens: tokenRows(tokens)}
	code := http.StatusOK
	if problem != "" {
		v.Error, code = problem, http.StatusUnprocessableEntity
	}
	h.renderStatus(w, h.acct.user, "layout", v, code)
}

func (h *handler) serveUser(w http.ResponseWriter, r *http.Request) {
	if u, ok := h.subject(w, r); ok {
		h.renderUser(w, r, u, "")
	}
}

// change runs one administrative change to the user in the address and
// answers the request: back to the user's page when it worked, the page with
// the reason when it was refused.
func (h *handler) change(w http.ResponseWriter, r *http.Request, what, notice string, apply func(u auth.User) error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	u, ok := h.subject(w, r)
	if !ok {
		return
	}
	actor, _ := auth.UserFrom(r.Context())
	err := apply(u)
	if text := userText(err); text != "" {
		h.renderUser(w, r, u, text)
		return
	}
	if err != nil {
		h.fail(w, what+" failed", err)
		return
	}
	h.log.Info(what, "by", actor.Username, "username", u.Username, "value", r.PostFormValue("value"))
	seeOther(w, r, "/admin/users/"+strconv.FormatInt(u.ID, 10)+"?notice="+notice)
}

// errOwnAccount refuses an administrator's change to their own access. It
// would take effect on the request that made it, and there is no way back
// from the page.
const errOwnAccount = auth.UserError("You cannot remove your own access. Ask another administrator.")

// errNoSuchToken answers a revocation of a token that is not a live token
// of the user in the address.
const errNoSuchToken = auth.UserError("That is not one of this user's access tokens. It may already be revoked.")

func (h *handler) postUserAdmin(w http.ResponseWriter, r *http.Request) {
	h.change(w, r, "administrator grant changed", "updated", func(u auth.User) error {
		if actor, _ := auth.UserFrom(r.Context()); actor.ID == u.ID && r.PostFormValue("value") != "1" {
			return errOwnAccount
		}
		return h.opts.Auth.SetAdmin(r.Context(), u.ID, r.PostFormValue("value") == "1")
	})
}

func (h *handler) postUserDisabled(w http.ResponseWriter, r *http.Request) {
	h.change(w, r, "user disabled state changed", "updated", func(u auth.User) error {
		if actor, _ := auth.UserFrom(r.Context()); actor.ID == u.ID && r.PostFormValue("value") == "1" {
			return errOwnAccount
		}
		return h.opts.Auth.SetDisabled(r.Context(), u.ID, r.PostFormValue("value") == "1")
	})
}

func (h *handler) postUserPassword(w http.ResponseWriter, r *http.Request) {
	h.change(w, r, "password reset", "password-reset", func(u auth.User) error {
		return h.opts.Auth.SetPassword(r.Context(), u.ID, r.PostFormValue("password"), true)
	})
}

// postUserTokens revokes every access token of a user.
func (h *handler) postUserTokens(w http.ResponseWriter, r *http.Request) {
	h.change(w, r, "access tokens revoked", "tokens-revoked", func(u auth.User) error {
		_, err := h.opts.Auth.RevokeTokens(r.Context(), u.ID)
		return err
	})
}

// postUserToken revokes one access token of a user.
func (h *handler) postUserToken(w http.ResponseWriter, r *http.Request) {
	h.change(w, r, "access token revoked", "token-revoked", func(u auth.User) error {
		id, err := strconv.ParseInt(chi.URLParam(r, "token"), 10, 64)
		if err != nil {
			return errNoSuchToken
		}
		// RevokeToken takes the owner too, so the token in the address must
		// be this user's.
		if err := h.opts.Auth.RevokeToken(r.Context(), u.ID, id); !errors.Is(err, auth.ErrNotFound) {
			return err
		}
		return errNoSuchToken
	})
}

func (h *handler) createUser(r *http.Request, form userForm) (auth.User, error) {
	return h.opts.Auth.CreateUser(r.Context(), auth.NewUser{
		Username:    form.Username,
		DisplayName: form.DisplayName,
		Password:    r.PostFormValue("password"),
		Admin:       form.Admin,
		// The administrator chose this password, so it is only good once.
		MustChangePassword: true,
	})
}
