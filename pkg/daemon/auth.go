package daemon

import (
	"context"
	"net/http"

	"github.com/jlrickert/toolrack/internal/httpauth"
)

// User is the person a request comes from.
type User struct {
	// ID is stable for the life of the account. Usernames are unique, and
	// an extension that stores a reference to a user should store ID.
	ID       int64
	Username string
	// Name is what to call the user on a page.
	Name string
	// Admin reports whether the user is an administrator.
	Admin bool
	// ByCredential is true when the request presented a credential a
	// program holds (an access token or the CLI's sign-in) and false for a
	// person signed in with a browser. It can be true only under /api/. A
	// script or an agent may hold a credential, so an action there that
	// only a person should take must check this.
	ByCredential bool
}

// UserFrom returns the signed-in user for a request's context. It is false
// for a request nobody is signed in on.
func UserFrom(ctx context.Context) (User, bool) {
	a, ok := httpauth.ActorFrom(ctx)
	if !ok {
		return User{}, false
	}
	u := a.Person
	return User{ID: u.ID, Username: u.Username, Name: u.Name(), Admin: u.Admin(), ByCredential: a.ByCredential()}, true
}

// FormTokenField is the name of the hidden field a form on an extension's
// page carries FormToken in.
const FormTokenField = httpauth.CSRFField

// FormToken returns the token a form must send back, in a field named
// FormTokenField, for toolrackd to accept a request from a browser that
// changes state. It is the signed-in session's, and empty when the request
// is not from a browser session. toolrackd checks it before a request that
// is not a GET reaches an extension's route, so a route checks nothing
// itself: a form without the field is refused.
func FormToken(ctx context.Context) string { return httpauth.CSRFToken(ctx) }

// Auth guards an extension's own routes. toolrackd passes one to Init in Env.
//
// Every request already passes through toolrackd's sign-in handling before
// it reaches an extension's route: a signed-in browser's user is in the
// request's context, and a request that changes state has been checked
// against cross-site forgery. These decide who may go further. An
// extension's admin pages need neither; they are administrators-only
// already.
//
// An access token, and the CLI's sign-in like it, works only under /api/. A
// request that presents one to any other address is refused before it
// reaches a route, so an extension puts a route there when a program may
// call it. A page stays outside /api/, behind RequireSession or
// RequireAdmin: a page is made for a browser.
type Auth struct{}

// RequireUser lets a request through only when someone is signed in: with a
// browser, or under /api/ with an access token. A browser that is not is
// sent to the sign-in page; another client gets 401.
func (*Auth) RequireUser(next http.Handler) http.Handler { return httpauth.RequireUser(next) }

// RequireSession lets a request through only for a person signed in with a
// browser: what a page sits behind. An access token and the CLI's sign-in
// are refused.
func (*Auth) RequireSession(next http.Handler) http.Handler { return httpauth.RequireSession(next) }

// RequireAdmin lets a request through only for an administrator signed in
// with a browser: what a page under /admin sits behind. An access token and
// the CLI's sign-in are refused.
func (*Auth) RequireAdmin(next http.Handler) http.Handler { return httpauth.RequireAdmin(next) }
