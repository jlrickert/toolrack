package ui

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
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

func userRowOf(u core.Person) userRow {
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

// accountsPart is the id of the list of accounts, which a filter or a pager
// replaces alone.
const accountsPart = "accounts"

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
	if given := q.Get("role"); given == core.RoleAdmin || given == core.RoleUser {
		role = given
	}
	users, page, total, err := fetchPage(pageNumber(q.Get("page")), usersPerPage, func(limit, offset int) ([]core.Person, int, error) {
		return h.core.People(r.Context(), actor(r), core.PersonFilter{Query: query, Role: role, Limit: limit, Offset: offset})
	})
	if !h.answer(w, r, "listing users failed", err) {
		return
	}
	data := usersData{
		Filter: filterForm{
			Action: usersPath, Label: "Username or name", Query: query, Filtered: query != "" || role != "", Target: accountsPart,
			Select: selectField{Name: "role", Label: "Role", Options: options(role,
				"", "Any", core.RoleAdmin, "Administrator", core.RoleUser, "User")},
		},
		Pager:  newPager(usersPath, url.Values{"q": {query}, "role": {role}}, page, usersPerPage, total),
		Form:   form,
		MinLen: core.MinPasswordLen,
	}
	data.Pager.Target = accountsPart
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
	// The core allows an empty password, for accounts that sign in through
	// a provider. This form does not make those.
	password := r.PostFormValue("password")
	if password == "" {
		h.renderUsers(w, r, form, "A new user needs a temporary password.")
		return
	}
	created, err := h.core.CreatePerson(r.Context(), actor(r), core.NewPerson{
		Username: form.Username, DisplayName: form.DisplayName, Password: password, Admin: form.Admin,
		// The administrator chose this password, so it is only good once.
		MustChangePassword: true,
	})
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

// subject returns the account a /admin/users/{id} request is about, with
// its tokens and sign-ins, or answers 404 and returns false.
func (h *handler) subject(w http.ResponseWriter, r *http.Request) (core.PersonView, bool) {
	id, ok := pathID(r, "id")
	if !ok {
		http.NotFound(w, r)
		return core.PersonView{}, false
	}
	p, err := h.core.Person(r.Context(), actor(r), id)
	return p, h.answer(w, r, "reading a user failed", err)
}

func (h *handler) renderUser(w http.ResponseWriter, r *http.Request, p core.PersonView, problem string) {
	u := p.Person
	row := userRowOf(u)
	if u.Admin() && u.OIDCAdmin {
		row.Role += " (from the identity provider)"
	}
	v := h.adminView(r, u.Username, usersPath)
	v.Crumb, v.Error = &crumb{Title: "Users", URL: usersPath}, problem
	show(h, w, h.t.user, v, userData{
		Subject: row,
		Created: u.CreatedAt.UTC().Format(timeLayout),
		Own:     u.ID == actor(r).Person.ID,
		MinLen:  core.MinPasswordLen,
		Tokens:  tokenRows(p.Tokens, row.URL+"/tokens"),
		CLI:     cliRows(p.SignIns, row.URL+"/cli"),
	})
}

func (h *handler) serveUser(w http.ResponseWriter, r *http.Request) {
	if p, ok := h.subject(w, r); ok {
		h.renderUser(w, r, p, "")
	}
}

// changeUser runs one change to the user in the address and answers the
// request: back to the user's page when it worked, the page with the reason
// when it was refused.
func (h *handler) changeUser(w http.ResponseWriter, r *http.Request, what string, n notice, apply func(id int64) error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	p, ok := h.subject(w, r)
	if !ok {
		return
	}
	u := p.Person
	h.settle(w, r, apply(u.ID), change{
		what:  what,
		attrs: []any{"username", u.Username, "value", r.PostFormValue("value")},
		again: func(problem string) { h.renderUser(w, r, p, problem) },
		to:    userURL(u.ID), notice: n,
	})
}

func (h *handler) postUserAdmin(w http.ResponseWriter, r *http.Request) {
	h.changeUser(w, r, "administrator grant changed", noticeUserUpdated, func(id int64) error {
		return h.core.SetAdmin(r.Context(), actor(r), id, r.PostFormValue("value") == "1")
	})
}

func (h *handler) postUserDisabled(w http.ResponseWriter, r *http.Request) {
	h.changeUser(w, r, "user disabled state changed", noticeUserUpdated, func(id int64) error {
		return h.core.SetDisabled(r.Context(), actor(r), id, r.PostFormValue("value") == "1")
	})
}

func (h *handler) postUserPassword(w http.ResponseWriter, r *http.Request) {
	h.changeUser(w, r, "password reset", noticePasswordReset, func(id int64) error {
		return h.core.ResetPassword(r.Context(), actor(r), id, r.PostFormValue("password"))
	})
}

// postUserCLI signs one machine of a user's CLI out. An id that is not a
// number is no sign-in of theirs, which is what id 0 is too.
func (h *handler) postUserCLI(w http.ResponseWriter, r *http.Request) {
	h.changeUser(w, r, "CLI signed out", noticeCLIClosed, func(id int64) error {
		signIn, _ := pathID(r, "cli")
		return h.core.ClosePersonSignIn(r.Context(), actor(r), id, signIn)
	})
}

// postUserTokens revokes every access token of a user, and signs their
// command line out.
func (h *handler) postUserTokens(w http.ResponseWriter, r *http.Request) {
	h.changeUser(w, r, "access tokens revoked", noticeTokensRevoked, func(id int64) error {
		return h.core.RevokeCredentials(r.Context(), actor(r), id)
	})
}

// postUserToken revokes one access token of a user.
func (h *handler) postUserToken(w http.ResponseWriter, r *http.Request) {
	h.changeUser(w, r, "access token revoked", noticeTokenRevoked, func(id int64) error {
		token, _ := pathID(r, "token")
		return h.core.RevokePersonToken(r.Context(), actor(r), id, token)
	})
}
