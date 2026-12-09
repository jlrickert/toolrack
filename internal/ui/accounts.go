package ui

import (
	"errors"
	"html/template"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/auth"
)

// maxFormBytes bounds a posted form.
const maxFormBytes = 1 << 20

// notices are the messages a page shows after a change. A redirect names one
// by key, so the address never carries text to display.
var notices = map[string]string{
	"created":        "The user was created.",
	"updated":        "The change was saved.",
	"password-reset": "The password was reset. The user was signed out everywhere.",
	"password":       "Your password was changed. Your other browsers were signed out.",
	"sessions":       "Your other browsers were signed out.",
}

// accountTemplates holds the pages that exist only with sign-in.
type accountTemplates struct {
	login, password, account, users, user *template.Template
}

func parseAccountTemplates(parse func(files ...string) *template.Template) accountTemplates {
	return accountTemplates{
		login:    parse("templates/layout.html", "templates/login.html"),
		password: parse("templates/layout.html", "templates/password.html"),
		account:  parse("templates/layout.html", "templates/account.html"),
		users:    parse("templates/layout.html", "templates/users.html"),
		user:     parse("templates/layout.html", "templates/user.html"),
	}
}

// mountAccounts registers sign-in, the account pages, and the users pages.
// admin is the router group that already requires an administrator.
func (h *handler) mountAccounts(r, admin chi.Router) {
	r.Get(auth.LoginPath, h.serveLogin)
	r.Post(auth.LoginPath, h.postLogin)
	r.Post("/logout", h.postLogout)

	r.Group(func(r chi.Router) {
		r.Use(auth.RequireUser)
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

type loginData struct{ Next, Username string }

func (h *handler) serveLogin(w http.ResponseWriter, r *http.Request) {
	next := auth.SafeNext(r.URL.Query().Get("next"))
	if _, ok := auth.UserFrom(r.Context()); ok {
		seeOther(w, r, next)
		return
	}
	v := h.view(r, "Sign in")
	v.Data = loginData{Next: next}
	h.render(w, h.acct.login, "layout", v)
}

func (h *handler) postLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	username := r.PostFormValue("username")
	next := auth.SafeNext(r.PostFormValue("next"))

	value, err := h.opts.Auth.Login(r.Context(), username, r.PostFormValue("password"), h.opts.Auth.ClientAddr(r))
	if text := userText(err); text != "" {
		v := h.view(r, "Sign in")
		v.Error = text
		v.Data = loginData{Next: next, Username: username}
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

func (h *handler) postLogout(w http.ResponseWriter, r *http.Request) {
	if sess, ok := auth.SessionFrom(r.Context()); ok {
		if err := h.opts.Auth.CloseSession(r.Context(), sess); err != nil {
			h.fail(w, "sign-out failed", err)
			return
		}
	}
	h.opts.Auth.ClearSessionCookie(w)
	seeOther(w, r, auth.LoginPath)
}

// The signed-in user's own account.

type sessionRow struct {
	CreatedAt, LastSeen, Method string
	Current                     bool
}

type accountData struct {
	Sessions []sessionRow
	// Others is true when the user is signed in somewhere else as well.
	Others bool
}

func (h *handler) serveAccount(w http.ResponseWriter, r *http.Request) {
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
	var data accountData
	for _, s := range sessions {
		data.Sessions = append(data.Sessions, sessionRow{
			CreatedAt: s.CreatedAt.UTC().Format(timeLayout),
			LastSeen:  s.LastSeen.UTC().Format(timeLayout),
			Method:    s.Method,
			Current:   s.Current,
		})
		data.Others = data.Others || !s.Current
	}
	v := h.view(r, "Your account")
	v.Data = data
	h.render(w, h.acct.account, "layout", v)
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
	Users  []auth.User
	Form   userForm
	MinLen int
}

// renderUsers shows the list, with the new-user form as it was posted when
// the post was refused.
func (h *handler) renderUsers(w http.ResponseWriter, r *http.Request, form userForm, problem string) {
	users, err := h.opts.Auth.Users(r.Context())
	if err != nil {
		h.fail(w, "listing users failed", err)
		return
	}
	v := h.adminView(r, "Users", "/admin/users")
	v.Data = usersData{Users: users, Form: form, MinLen: auth.MinPasswordLen}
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
	v := h.adminView(r, u.Username, "/admin/users")
	v.Data = userData{Subject: u, Created: u.CreatedAt.UTC().Format(timeLayout), MinLen: auth.MinPasswordLen}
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
