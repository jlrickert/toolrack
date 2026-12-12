package core

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jlrickert/toolrack/internal/auth"
)

// Signing in and out, and a person's own account.

// SignIn checks a username and password and opens a browser session, whose
// value it returns for the browser to keep. remoteAddr is the client's
// address, which failed attempts are counted under. A browser that was
// already signed in gets a new session, not a second one: current's is
// closed.
func (s *Service) SignIn(ctx context.Context, current Actor, username, password, remoteAddr string) (string, error) {
	value, err := s.accounts.Login(ctx, username, password, remoteAddr)
	if err != nil {
		return "", err
	}
	s.closeSession(ctx, current)
	return value, nil
}

// closeSession ends the browser session an actor came with, if any. The
// session is being replaced or left, so a failure is logged and no more.
func (s *Service) closeSession(ctx context.Context, a Actor) {
	if a.Session == nil {
		return
	}
	if err := s.accounts.CloseSession(ctx, *a.Session); err != nil {
		s.log.Warn("closing a session failed", "error", err)
	}
}

// SignedOut is what signing out leaves to do.
type SignedOut struct {
	// ProviderSignOut is where the person can end their session at the
	// provider, when they signed in through it. Empty otherwise.
	ProviderSignOut string
}

// SignOut ends the browser session the actor came with. Signing out with no
// session is not an error.
func (s *Service) SignOut(ctx context.Context, a Actor) (SignedOut, error) {
	if a.Session == nil {
		return SignedOut{}, nil
	}
	if err := s.accounts.CloseSession(ctx, *a.Session); err != nil {
		return SignedOut{}, err
	}
	var out SignedOut
	if a.Session.Method == auth.MethodOIDC && s.provider != nil {
		out.ProviderSignOut = s.provider.LogoutURL(ctx)
	}
	return out, nil
}

// BeginProviderSignIn starts a sign-in through the provider. It returns the
// provider's address to send the browser to, and a value the browser keeps
// until it comes back. next is where the person goes afterwards.
func (s *Service) BeginProviderSignIn(ctx context.Context, next string) (to, browser string, err error) {
	if s.provider == nil {
		return "", "", ErrNotFound
	}
	return s.provider.Begin(ctx, next)
}

// ProviderSignIn is how a sign-in the provider sent back ended.
type ProviderSignIn struct {
	// Session is the new session's value, and Next where the person was
	// going. Session is empty for a person seen for the first time.
	Session, Next string
	// SignUp is set instead for a person seen for the first time, who has
	// a username to choose: the value their browser keeps until they have.
	SignUp string
}

// FinishProviderSignIn completes a sign-in the provider sent back. A person
// toolrack has seen before is signed in, and current's session, if any, is
// closed. A person it has not is kept, with nothing made for them, until
// ChooseUsername.
func (s *Service) FinishProviderSignIn(ctx context.Context, current Actor, state, code, browser string) (ProviderSignIn, error) {
	if s.provider == nil {
		return ProviderSignIn{}, ErrNotFound
	}
	done, err := s.provider.Finish(ctx, state, code, browser)
	if err != nil {
		return ProviderSignIn{}, err
	}
	if done.SignUp == "" {
		s.closeSession(ctx, current)
	}
	return ProviderSignIn{Session: done.Session, Next: done.Next, SignUp: done.SignUp}, nil
}

// SignUp returns the username a person who is choosing one starts from:
// the provider's, made to fit the rule, or none. signUp is the value
// FinishProviderSignIn gave their browser, and one that is unknown, used or
// expired is refused.
func (s *Service) SignUp(ctx context.Context, signUp string) (suggested string, err error) {
	if s.provider == nil {
		return "", ErrNotFound
	}
	return s.provider.SignUp(ctx, signUp)
}

// ChooseUsername makes the account of a person seen for the first time,
// under the username they chose, and signs them in: it returns the new
// session's value and where they were going. current's session, if any, is
// closed. A username that does not fit the rule or is taken is refused, and
// they may choose again.
func (s *Service) ChooseUsername(ctx context.Context, current Actor, signUp, username string) (session, next string, err error) {
	if s.provider == nil {
		return "", "", ErrNotFound
	}
	session, next, err = s.provider.Choose(ctx, signUp, username)
	if err != nil {
		return "", "", err
	}
	s.closeSession(ctx, current)
	return session, next, nil
}

// StartCLISignIn begins a CLI sign-in for a machine that calls itself
// clientName, from remoteAddr.
func (s *Service) StartCLISignIn(ctx context.Context, clientName, remoteAddr string) (SignInStart, error) {
	return s.accounts.StartDevice(ctx, clientName, remoteAddr)
}

// SignedInCLI is a CLI sign-in that was approved: its secret, shown this
// once, and who it now acts for.
type SignedInCLI struct {
	Secret string
	SignIn CLISignIn
	Person Person
}

// PollCLISignIn asks whether a CLI sign-in was approved. Until it is, the
// error is a SignInError. Once it is, the answer holds the secret and the
// person, so the CLI needs no second request to learn who it is.
func (s *Service) PollCLISignIn(ctx context.Context, deviceCode string) (SignedInCLI, error) {
	secret, signIn, err := s.accounts.PollDevice(ctx, deviceCode)
	if err != nil {
		return SignedInCLI{}, err
	}
	person, err := s.accounts.UserByID(ctx, signIn.UserID)
	if err != nil {
		return SignedInCLI{}, err
	}
	return SignedInCLI{Secret: secret, SignIn: signIn, Person: person}, nil
}

// LookupCLISignIn shows the person who typed a code which sign-in it is
// for. It changes nothing.
func (s *Service) LookupCLISignIn(ctx context.Context, a Actor, userCode string) (PendingSignIn, error) {
	if err := s.allow(a, Account); err != nil {
		return PendingSignIn{}, err
	}
	return s.accounts.LookupDevice(ctx, a.Person.ID, userCode)
}

// DecideCLISignIn approves or denies the sign-in a code is for. Approving
// gives a machine the person's own standing, so only the person does it.
func (s *Service) DecideCLISignIn(ctx context.Context, a Actor, userCode string, approve bool) error {
	if err := s.allow(a, Account); err != nil {
		return err
	}
	return s.accounts.DecideDevice(ctx, a.Person.ID, userCode, approve)
}

// AccountView is a person's own account: where they are signed in and the
// tokens they made.
type AccountView struct {
	Person   Person
	Sessions []SessionInfo
	SignIns  []CLISignIn
	Tokens   []Token
	// Racks are the racks a new token can be made for: those of the
	// person's own namespace, the default first, then those of the shared
	// namespaces they are in. Empty on a server without a gateway.
	Racks []TokenRack
}

// TokenRack is a rack a token can be made for.
type TokenRack struct {
	// Namespace is the rack's namespace, and Own whether it is the
	// person's own.
	Namespace string
	Own       bool
	Name      string
}

// Address is the rack as a person writes it: @namespace/rack.
func (r TokenRack) Address() string { return "@" + r.Namespace + "/" + r.Name }

// Account returns the actor's own account.
func (s *Service) Account(ctx context.Context, a Actor) (AccountView, error) {
	if err := s.allow(a, Account); err != nil {
		return AccountView{}, err
	}
	v, err := s.accountOf(ctx, a.Person, a.Session)
	if err != nil || s.gateway == nil {
		return v, err
	}
	in := []Namespace{{ID: a.Person.NamespaceID, Name: a.Person.Username, Personal: true}}
	for _, m := range a.Person.Shared {
		ns := Namespace{ID: m.NamespaceID, Name: m.Name, Role: m.Role}
		if !ns.Runs() {
			ns.Given = m.Racks
		}
		in = append(in, ns)
	}
	ids := make([]int64, len(in))
	for i, ns := range in {
		ids[i] = ns.ID
	}
	racks, err := s.gateway.RacksOf(ctx, ids)
	if err != nil {
		return AccountView{}, err
	}
	for _, ns := range in {
		for _, r := range racks[ns.ID] {
			if !ns.Uses(r.Name) {
				continue
			}
			v.Racks = append(v.Racks, TokenRack{Namespace: ns.Name, Own: ns.Personal, Name: r.Name})
		}
	}
	return v, nil
}

func (s *Service) accountOf(ctx context.Context, p Person, current *Session) (AccountView, error) {
	v := AccountView{Person: p}
	var err error
	if v.Sessions, err = s.accounts.Sessions(ctx, p.ID, current); err != nil {
		return AccountView{}, err
	}
	if v.Tokens, err = s.accounts.Tokens(ctx, p.ID); err != nil {
		return AccountView{}, err
	}
	if v.SignIns, err = s.accounts.CLISessions(ctx, p.ID); err != nil {
		return AccountView{}, err
	}
	return v, nil
}

// NewToken describes an access token to make.
type NewToken struct {
	Name string
	// Lifetime is how long it lasts. Zero is until it is revoked.
	Lifetime time.Duration
	// Manage lets the token change what a namespace holds. Without it the
	// token reads and calls.
	Manage bool
	// Rack names the rack an agent holding the token is served: a rack of
	// the maker's own namespace by its name, or one of a shared namespace
	// they are in by its address, @namespace/rack. Empty is the maker's own
	// default.
	Rack string
}

// CreateToken makes an access token for the actor and returns its secret,
// which is shown this once. Making a credential is a widening: a person
// does it, or a token they let manage, and nothing that came through a
// rack. A token that cannot manage is for one rack, of the maker's own
// namespace or of a shared one they are in, and is served no other. One that manages is served whichever of the person's racks is
// named, so it is made for none: naming one would promise a limit that
// does not hold.
func (s *Service) CreateToken(ctx context.Context, a Actor, n NewToken) (string, Token, error) {
	in, name, ok := rackAddress(n.Rack)
	if !ok {
		// Nothing is said of a namespace to somebody who may not ask.
		if err := s.allow(a, Widen); err != nil {
			return "", Token{}, err
		}
		return "", Token{}, ErrNotFound
	}
	// Making a credential is the widening, which the actor may or may not
	// do. Which rack it is for is a question of being in the namespace: a
	// member makes a token for a rack they are given.
	if err := s.allow(a, Widen); err != nil {
		return "", Token{}, err
	}
	ns, err := s.authorize(a, Use, in)
	if err != nil {
		return "", Token{}, err
	}
	if ns.Frozen {
		return "", Token{}, ErrFrozen
	}
	if !ns.Uses(name) {
		// A rack a member is not given is, to them, not there.
		return "", Token{}, ErrNotFound
	}
	named := name != "" && name != DefaultRack
	if n.Manage && (named || ns.Shared()) {
		return "", Token{}, refusal("A token that may manage is not held to one rack: it is given whichever of your racks is named where it is used. Leave the rack at your own default, or make a token that cannot manage for the rack.")
	}
	// Zero is the maker's own default rack, which the engine finds itself.
	var rack int64
	if named || ns.Shared() {
		if s.gateway == nil {
			return "", Token{}, ErrNoGateway
		}
		if name == "" {
			name = DefaultRack
		}
		r, err := s.gateway.Rack(ctx, ns.ID, name)
		if err != nil {
			return "", Token{}, found(err)
		}
		rack = r.ID
	}
	return s.accounts.MakeToken(ctx, a.Person.ID, auth.NewToken{Name: n.Name, Lifetime: n.Lifetime, Manage: n.Manage, RackID: rack})
}

// Tokens lists the actor's access tokens that still work, the newest
// first, without their secrets. Whoever may make a token may see them: a
// program that hands tokens out has to find the ones to take back. The
// rest of an account (its browsers and its machines) stays the person's.
func (s *Service) Tokens(ctx context.Context, a Actor) ([]Token, error) {
	if _, err := s.authorize(a, Widen, Own); err != nil {
		return nil, err
	}
	return s.accounts.Tokens(ctx, a.Person.ID)
}

// RevokeToken ends one of the actor's access tokens. One that is not theirs
// is not found. Whoever may make a token may end one: ending a credential
// narrows what there is, and a token that manages can already end those of
// a rack by removing the rack.
func (s *Service) RevokeToken(ctx context.Context, a Actor, id int64) error {
	if _, err := s.authorize(a, Widen, Own); err != nil {
		return err
	}
	return found(s.accounts.RevokeToken(ctx, a.Person.ID, id))
}

// CloseCLISignIn signs one of the actor's machines out. One that is not
// theirs is not found.
func (s *Service) CloseCLISignIn(ctx context.Context, a Actor, id int64) error {
	if err := s.allow(a, Account); err != nil {
		return err
	}
	return found(s.accounts.CloseCLISession(ctx, a.Person.ID, id))
}

// CloseOtherSessions signs the actor out of every browser but the one the
// request came from. Without a browser session there is none to keep, and
// nothing is closed.
func (s *Service) CloseOtherSessions(ctx context.Context, a Actor) error {
	if err := s.allow(a, Account); err != nil {
		return err
	}
	if a.Session == nil {
		return nil
	}
	return s.accounts.CloseOtherSessions(ctx, a.Person.ID, *a.Session)
}

// Theme is one of the looks a person can give the interface.
type Theme struct {
	// Name is what is stored and what the stylesheet knows it by. The
	// default theme's is empty.
	Name string
	// Title is its name for a person.
	Title string
}

// Themes are the themes there are, the default first. The interface's
// stylesheet has the colors of each.
func Themes() []Theme {
	return []Theme{
		{"", "Cortex"},
		{"synapse", "Synapse"},
		{"gyrus", "Gyrus"},
		{"dendrite", "Dendrite"},
		{"myelin", "Myelin"},
		{"limbic", "Limbic"},
		{"caldera", "Caldera"},
		{"topofold", "Topofold"},
		{"kanagawa-wave", "Kanagawa Wave"},
		{"kanagawa-dragon", "Kanagawa Dragon"},
	}
}

// SetTheme chooses the theme the actor's pages are shown in, by its name.
// It is theirs alone: nobody sets another person's.
func (s *Service) SetTheme(ctx context.Context, a Actor, name string) error {
	if err := s.allow(a, Account); err != nil {
		return err
	}
	if !slices.ContainsFunc(Themes(), func(t Theme) bool { return t.Name == name }) {
		return refusal("Choose one of the themes listed.")
	}
	return s.accounts.SetTheme(ctx, a.Person.ID, name)
}

// ChangePassword sets the actor's password. current is the one they have,
// when they have one; next and confirm are the new one, typed twice. Their
// other browsers are signed out.
func (s *Service) ChangePassword(ctx context.Context, a Actor, current, next, confirm string) error {
	if err := s.allow(a, Account); err != nil {
		return err
	}
	if next != confirm {
		return errPasswordsDiffer()
	}
	return s.accounts.ChangePassword(ctx, a.Person.ID, current, next, a.Session)
}

// EndCredential ends the credential the actor presented: an access token
// or the CLI's sign-in. A credential can end itself and nothing else, and
// ending one that has already ended is not an error.
func (s *Service) EndCredential(ctx context.Context, a Actor) error {
	var err error
	switch {
	case a.Token != nil:
		err = s.accounts.RevokeToken(ctx, a.Token.UserID, a.Token.ID)
	case a.CLI != nil:
		err = s.accounts.CloseCLISession(ctx, a.CLI.UserID, a.CLI.ID)
	default:
		return errNoCredential
	}
	if errors.Is(err, auth.ErrNotFound) {
		return nil
	}
	return err
}

// errNoCredential answers a request to end a credential that presented
// none.
const errNoCredential = refusal("This ends the access token or the CLI sign-in a request presents, and this request has neither.")

// RelayStands reports whether the credential a relay connected with still
// lets it run one, and counts as a use of it. A connected relay asks from
// time to time, so one whose sign-in was closed, or whose token was revoked
// or has expired, is dropped.
func (s *Service) RelayStands(ctx context.Context, by RelayCredential) (bool, error) {
	if by.tokenID != 0 {
		return s.accounts.TouchToken(ctx, by.tokenID)
	}
	return s.accounts.TouchCLISession(ctx, by.signInID)
}
