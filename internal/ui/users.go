package ui

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/auth"
)

// The pages where an administrator keeps people's accounts. They show no
// one's connections, tools, or calls.

const usersPath = adminPath + "/users"

// usersPerPage is how many accounts one page of the users list shows.
const usersPerPage = 20

// mountUsers registers the users pages on a router that already requires
// an administrator.
func (h *handler) mountUsers(admin chi.Router) {
	admin.Get(usersPath, h.serveUsers)
	admin.Post(usersPath, h.postUser)
	admin.Get(usersPath+"/{id}", h.serveUser)
	admin.Post(usersPath+"/{id}/admin", h.postUserAdmin)
	admin.Post(usersPath+"/{id}/disabled", h.postUserDisabled)
	admin.Post(usersPath+"/{id}/password", h.postUserPassword)
	admin.Post(usersPath+"/{id}/tokens/revoke", h.postUserTokens)
	admin.Post(usersPath+"/{id}/tokens/{token}/revoke", h.postUserToken)
	admin.Post(usersPath+"/{id}/cli/{cli}/close", h.postUserCLI)
}

func userURL(id int64) string {
	return usersPath + "/" + strconv.FormatInt(id, 10)
}

// userRow is an account as the pages show it.
type userRow struct {
	ID                 int64
	URL                string
	Username, Name     string
	Role, SignsIn      string
	State, StateClass  string
	Disabled, HasGrant bool
}

func userRowOf(u auth.User) userRow {
	row := userRow{
		ID: u.ID, URL: userURL(u.ID), Username: u.Username, Name: u.DisplayName,
		Role: roleName(u.Admin()), SignsIn: "provider",
		State: "active", StateClass: "ok",
		Disabled: u.Disabled(), HasGrant: u.IsAdmin,
	}
	if u.HasPassword {
		row.SignsIn = "password"
	}
	switch {
	case u.Disabled():
		row.State, row.StateClass = "disabled", "err"
	case u.MustChangePassword:
		row.State, row.StateClass = "must change password", "warn"
	}
	return row
}

// userForm is the new-user form as posted, without the password.
type userForm struct {
	Username, DisplayName string
	Admin                 bool
}

type usersData struct {
	Users  []userRow
	Filter filterForm
	Pager  pager
	Form   userForm
	MinLen int
}

// renderUsers shows the list, with the new-user form as it was posted when
// the post was refused.
func (h *handler) renderUsers(w http.ResponseWriter, r *http.Request, form userForm, problem string) {
	q := r.URL.Query()
	query, role := strings.TrimSpace(q.Get("q")), ""
	if given := q.Get("role"); given == auth.RoleAdmin || given == auth.RoleUser {
		role = given
	}
	users, page, total, err := fetchPage(pageNumber(q.Get("page")), usersPerPage, func(limit, offset int) ([]auth.User, int, error) {
		return h.opts.Auth.FindUsers(r.Context(), auth.UserFilter{Query: query, Role: role, Limit: limit, Offset: offset})
	})
	if err != nil {
		h.fail(w, "listing users failed", err)
		return
	}
	data := usersData{
		Filter: filterForm{
			Action: usersPath, Label: "Username or name", Query: query, Filtered: query != "" || role != "",
			Select: selectField{Name: "role", Label: "Role", Options: options(role,
				"", "Any", auth.RoleAdmin, "Administrator", auth.RoleUser, "User")},
		},
		Pager:  newPager(usersPath, url.Values{"q": {query}, "role": {role}}, page, usersPerPage, total),
		Form:   form,
		MinLen: auth.MinPasswordLen,
	}
	for _, u := range users {
		data.Users = append(data.Users, userRowOf(u))
	}
	v := h.adminView(r, "Users", usersPath)
	v.Error = problem
	show(h, w, h.t.users, v, data)
}

func (h *handler) serveUsers(w http.ResponseWriter, r *http.Request) {
	h.renderUsers(w, r, userForm{}, "")
}

func (h *handler) postUser(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	form := userForm{
		Username:    r.PostFormValue("username"),
		DisplayName: r.PostFormValue("display_name"),
		Admin:       r.PostFormValue("admin") == "1",
	}
	// CreateUser allows an empty password, for accounts that sign in through
	// a provider. This form does not make those.
	var created auth.User
	var err error = &auth.PasswordError{Reason: "A new user needs a temporary password."}
	if password := r.PostFormValue("password"); password != "" {
		created, err = h.opts.Auth.CreateUser(r.Context(), auth.NewUser{
			Username: form.Username, DisplayName: form.DisplayName, Password: password, Admin: form.Admin,
			// The administrator chose this password, so it is only good once.
			MustChangePassword: true,
		})
	}
	h.settle(w, r, err, change{
		what:  "user created",
		attrs: []any{"username", created.Username, "admin", created.IsAdmin},
		again: func(problem string) { h.renderUsers(w, r, form, problem) },
		to:    userURL(created.ID), notice: noticeUserCreated,
	})
}

type userData struct {
	Subject userRow
	Created string
	// Own is true when the page is about the administrator reading it, who
	// cannot take their own access away.
	Own    bool
	MinLen int
	// Tokens are the subject's live access tokens, and CLI the machines
	// their CLI is signed in on.
	Tokens []tokenRow
	CLI    []cliRow
}

// subject returns the user a /admin/users/{id} request is about, or answers
// 404 and returns false.
func (h *handler) subject(w http.ResponseWriter, r *http.Request) (auth.User, bool) {
	id, ok := pathID(r, "id")
	if !ok {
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
	signIns, err := h.opts.Auth.CLISessions(r.Context(), u.ID)
	if err != nil {
		h.fail(w, "listing a user's CLI sign-ins failed", err)
		return
	}
	row := userRowOf(u)
	if u.Admin() && u.OIDCAdmin {
		row.Role += " (from the identity provider)"
	}
	v := h.adminView(r, u.Username, usersPath)
	v.Crumb, v.Error = &crumb{Title: "Users", URL: usersPath}, problem
	show(h, w, h.t.user, v, userData{
		Subject: row,
		Created: u.CreatedAt.UTC().Format(timeLayout),
		Own:     u.ID == currentUser(r).ID,
		MinLen:  auth.MinPasswordLen,
		Tokens:  tokenRows(tokens, row.URL+"/tokens"),
		CLI:     cliRows(signIns, row.URL+"/cli"),
	})
}

func (h *handler) serveUser(w http.ResponseWriter, r *http.Request) {
	if u, ok := h.subject(w, r); ok {
		h.renderUser(w, r, u, "")
	}
}

// changeUser runs one change to the user in the address and answers the
// request: back to the user's page when it worked, the page with the reason
// when it was refused.
func (h *handler) changeUser(w http.ResponseWriter, r *http.Request, what string, n notice, apply func(u auth.User) error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	u, ok := h.subject(w, r)
	if !ok {
		return
	}
	h.settle(w, r, apply(u), change{
		what:  what,
		attrs: []any{"username", u.Username, "value", r.PostFormValue("value")},
		again: func(problem string) { h.renderUser(w, r, u, problem) },
		to:    userURL(u.ID), notice: n,
	})
}

// errOwnAccount refuses an administrator's change to their own access. It
// would take effect on the request that made it, and there is no way back
// from the page.
const errOwnAccount = auth.UserError("You cannot remove your own access. Ask another administrator.")

// errNoSuchToken answers a revocation of a token that is not a live token
// of the user in the address.
const errNoSuchToken = auth.UserError("That is not one of this user's access tokens. It may already be revoked.")

func (h *handler) postUserAdmin(w http.ResponseWriter, r *http.Request) {
	h.changeUser(w, r, "administrator grant changed", noticeUserUpdated, func(u auth.User) error {
		grant := r.PostFormValue("value") == "1"
		if currentUser(r).ID == u.ID && !grant {
			return errOwnAccount
		}
		return h.opts.Auth.SetAdmin(r.Context(), u.ID, grant)
	})
}

func (h *handler) postUserDisabled(w http.ResponseWriter, r *http.Request) {
	h.changeUser(w, r, "user disabled state changed", noticeUserUpdated, func(u auth.User) error {
		disable := r.PostFormValue("value") == "1"
		if currentUser(r).ID == u.ID && disable {
			return errOwnAccount
		}
		return h.opts.Auth.SetDisabled(r.Context(), u.ID, disable)
	})
}

func (h *handler) postUserPassword(w http.ResponseWriter, r *http.Request) {
	h.changeUser(w, r, "password reset", noticePasswordReset, func(u auth.User) error {
		return h.opts.Auth.SetPassword(r.Context(), u.ID, r.PostFormValue("password"), true)
	})
}

// errNoSuchCLI answers signing out a machine that is not one the user in
// the address is signed in on.
const errNoSuchCLI = auth.UserError("That is not one of this user's command-line sign-ins. It may already be signed out.")

// postUserCLI signs one machine of a user's CLI out.
func (h *handler) postUserCLI(w http.ResponseWriter, r *http.Request) {
	h.changeUser(w, r, "CLI signed out", noticeCLIClosed, func(u auth.User) error {
		id, ok := pathID(r, "cli")
		if !ok {
			return errNoSuchCLI
		}
		// CloseCLISession takes the owner too, so the sign-in in the
		// address must be this user's.
		if err := h.opts.Auth.CloseCLISession(r.Context(), u.ID, id); !errors.Is(err, auth.ErrNotFound) {
			return err
		}
		return errNoSuchCLI
	})
}

// postUserTokens revokes every access token of a user, and signs their
// command line out.
func (h *handler) postUserTokens(w http.ResponseWriter, r *http.Request) {
	h.changeUser(w, r, "access tokens revoked", noticeTokensRevoked, func(u auth.User) error {
		_, err := h.opts.Auth.RevokeTokens(r.Context(), u.ID)
		return err
	})
}

// postUserToken revokes one access token of a user.
func (h *handler) postUserToken(w http.ResponseWriter, r *http.Request) {
	h.changeUser(w, r, "access token revoked", noticeTokenRevoked, func(u auth.User) error {
		id, ok := pathID(r, "token")
		if !ok {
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
