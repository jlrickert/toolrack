package core

import (
	"context"
	"errors"

	"github.com/jlrickert/toolrack/internal/auth"
)

// Running the service: other people's accounts. An administrator sees
// accounts and how many connections, tools and calls there are, and never
// what a namespace holds.

// People lists accounts, and how many match in all.
func (s *Service) People(ctx context.Context, a Actor, f PersonFilter) ([]Person, int, error) {
	if err := s.allow(a, Administer); err != nil {
		return nil, 0, err
	}
	return s.accounts.FindUsers(ctx, f)
}

// CreatePerson makes an account. A person made with a password chooses a
// new one at their first sign-in.
func (s *Service) CreatePerson(ctx context.Context, a Actor, n NewPerson) (Person, error) {
	if err := s.allow(a, Administer); err != nil {
		return Person{}, err
	}
	return s.accounts.CreateUser(ctx, n)
}

// PersonView is an account as an administrator sees it. Its tokens name
// no rack.
type PersonView struct {
	Person  Person
	SignIns []CLISignIn
	Tokens  []Token
}

// Person returns one account, with its tokens and the machines its CLI is
// signed in on.
func (s *Service) Person(ctx context.Context, a Actor, id int64) (PersonView, error) {
	if err := s.allow(a, Administer); err != nil {
		return PersonView{}, err
	}
	p, err := s.accounts.UserByID(ctx, id)
	if err != nil {
		return PersonView{}, found(err)
	}
	v := PersonView{Person: p}
	if v.Tokens, err = s.accounts.Tokens(ctx, id); err != nil {
		return PersonView{}, err
	}
	// A rack is its namespace's, and so is its name: an administrator
	// sees that a token is there, and nothing of what it is for.
	for i := range v.Tokens {
		v.Tokens[i].RackID, v.Tokens[i].Rack, v.Tokens[i].RackNamespace = 0, "", ""
	}
	if v.SignIns, err = s.accounts.CLISessions(ctx, id); err != nil {
		return PersonView{}, err
	}
	return v, nil
}

// errOwnAccess refuses an administrator's change to their own access. The
// service also keeps its last administrator; this is the nearer guard, and
// says what to do instead.
const errOwnAccess = refusal("You cannot remove your own access. Ask another administrator.")

// SetAdmin makes a person an administrator, or stops them being one.
func (s *Service) SetAdmin(ctx context.Context, a Actor, id int64, grant bool) error {
	if err := s.allow(a, Administer); err != nil {
		return err
	}
	if !grant && id == a.Person.ID {
		return errOwnAccess
	}
	return found(s.accounts.SetAdmin(ctx, id, grant))
}

// SetDisabled disables an account, which ends everything signed in as it,
// or enables it again.
func (s *Service) SetDisabled(ctx context.Context, a Actor, id int64, disable bool) error {
	if err := s.allow(a, Administer); err != nil {
		return err
	}
	if disable && id == a.Person.ID {
		return errOwnAccess
	}
	return found(s.accounts.SetDisabled(ctx, id, disable))
}

// ResetPassword gives a person a password they must change at their next
// sign-in. They are signed out everywhere and their tokens are revoked: a
// reset is what is done when an account may be in the wrong hands.
func (s *Service) ResetPassword(ctx context.Context, a Actor, id int64, password string) error {
	if err := s.allow(a, Administer); err != nil {
		return err
	}
	return found(s.accounts.SetPassword(ctx, id, password, true))
}

// RevokeCredentials revokes every access token a person has and signs their
// CLI out everywhere.
func (s *Service) RevokeCredentials(ctx context.Context, a Actor, id int64) error {
	if err := s.allow(a, Administer); err != nil {
		return err
	}
	_, err := s.accounts.RevokeTokens(ctx, id)
	return found(err)
}

// RevokePersonToken revokes one of a person's access tokens.
func (s *Service) RevokePersonToken(ctx context.Context, a Actor, id, tokenID int64) error {
	if err := s.allow(a, Administer); err != nil {
		return err
	}
	if err := s.accounts.RevokeToken(ctx, id, tokenID); !errors.Is(err, auth.ErrNotFound) {
		return err
	}
	return errNoSuchToken
}

// ClosePersonSignIn signs one of a person's machines out.
func (s *Service) ClosePersonSignIn(ctx context.Context, a Actor, id, signInID int64) error {
	if err := s.allow(a, Administer); err != nil {
		return err
	}
	if err := s.accounts.CloseCLISession(ctx, id, signInID); !errors.Is(err, auth.ErrNotFound) {
		return err
	}
	return errNoSuchSignIn
}

// What an administrator is told when the token or sign-in in a request is
// not a live one of the person in it. It is not "not found": the person is
// there, and the page about them is shown again.
const (
	errNoSuchToken  = refusal("That is not one of this user's access tokens. It may already be revoked.")
	errNoSuchSignIn = refusal("That is not one of this user's command-line sign-ins. It may already be signed out.")
)

// Totals returns how many connections, tools and recent calls the service
// holds. A service without a gateway has none.
func (s *Service) Totals(ctx context.Context, a Actor) (Counts, error) {
	if err := s.allow(a, Administer); err != nil {
		return Counts{}, err
	}
	if s.gateway == nil {
		return Counts{}, nil
	}
	return s.gateway.Counts(ctx)
}
