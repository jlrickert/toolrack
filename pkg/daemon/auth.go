package daemon

import (
	"context"
	"net/http"

	"github.com/jlrickert/toolrack/internal/auth"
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
}

// UserFrom returns the signed-in user for a request's context. It is false
// for a request nobody is signed in on.
func UserFrom(ctx context.Context) (User, bool) {
	u, ok := auth.UserFrom(ctx)
	if !ok {
		return User{}, false
	}
	return User{ID: u.ID, Username: u.Username, Name: u.Name(), Admin: u.Admin()}, true
}

// Auth guards an extension's own routes. toolrackd passes one to Init in Env.
//
// Every request already passes through toolrackd's sign-in handling before
// it reaches an extension's route: a signed-in browser's user is in the
// request's context, and a request that changes state has been checked
// against cross-site forgery. These decide who may go further. An
// extension's admin pages need neither; they are administrators-only
// already.
type Auth struct{}

// RequireUser lets a request through only when someone is signed in. A
// browser that is not is sent to the sign-in page.
func (*Auth) RequireUser(next http.Handler) http.Handler { return auth.RequireUser(next) }

// RequireAdmin lets a request through only for a signed-in administrator.
func (*Auth) RequireAdmin(next http.Handler) http.Handler { return auth.RequireAdmin(next) }
