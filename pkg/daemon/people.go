package daemon

import (
	"context"
	"errors"

	"github.com/jlrickert/toolrack/internal/auth"
)

// People looks accounts up for an extension. toolrackd passes one to Init
// in Env.
//
// It answers whoever asks. An extension shows a person only to someone who
// may see them: an administrator, or the person themselves.
type People struct {
	accounts *auth.Service
}

// Person is an account, as an extension may know it.
type Person struct {
	// ID is stable for the life of the account, and is what an extension
	// stores to refer to it.
	ID       int64
	Username string
	// Name is what to call the person on a page.
	Name string
	// Admin reports whether the person is an administrator, and Disabled
	// whether the account has been disabled.
	Admin, Disabled bool
}

// ByID returns the account with an id. It is false when there is none.
func (p *People) ByID(ctx context.Context, id int64) (Person, bool, error) {
	return p.one(p.accounts.UserByID(ctx, id))
}

// ByUsername returns the account with a username, as its person types it.
// It is false when there is none.
func (p *People) ByUsername(ctx context.Context, username string) (Person, bool, error) {
	return p.one(p.accounts.UserByUsername(ctx, username))
}

func (*People) one(u auth.User, err error) (Person, bool, error) {
	switch {
	case errors.Is(err, auth.ErrNotFound):
		return Person{}, false, nil
	case err != nil:
		return Person{}, false, err
	}
	return Person{ID: u.ID, Username: u.Username, Name: u.Name(), Admin: u.Admin(), Disabled: u.Disabled()}, true, nil
}
