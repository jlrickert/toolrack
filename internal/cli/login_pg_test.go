package cli_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/cli"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/httpauth"
	"github.com/jlrickert/toolrack/internal/server"
)

// lockedBuffer is a buffer a test can read while a command writes to it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// accountServer runs the account API on a real listener. Its accounts use
// the real clock, because the CLI waits in real time.
func accountServer(t *testing.T) (*auth.Service, auth.User, string) {
	t.Helper()
	return accountServerAt(t, "")
}

// accountServerAt is accountServer for a server that says people reach it
// at baseURL.
func accountServerAt(t *testing.T, baseURL string) (*auth.Service, auth.User, string) {
	t.Helper()
	env := authtest.New(t)
	svc, err := auth.New(env.Pool, auth.Options{Hash: authtest.FastHash, DeviceInterval: time.Millisecond})
	require.NoError(t, err)
	user, err := svc.CreateUser(t.Context(), auth.NewUser{Username: "ada", Password: authtest.Password, Admin: true})
	require.NoError(t, err)
	lib := core.New(core.Options{Accounts: svc})
	guard := authtest.Guard(t, lib, httpauth.Options{})
	asked := &requestLog{}
	srv := httptest.NewServer(server.New(server.Options{
		Middleware: []func(http.Handler) http.Handler{asked.note, guard.Middleware},
		Mounts: []func(chi.Router){
			api.Mount(api.ServerInfo{Name: "toolrack", Version: "9.9.9", Capabilities: api.Core}),
			api.MountAccount(api.AccountOptions{Core: lib, Guard: guard, BaseURL: baseURL}),
		},
	}))
	t.Cleanup(srv.Close)
	requestLogs.Store(srv.URL, asked)
	t.Cleanup(func() { requestLogs.Delete(srv.URL) })
	return svc, user, srv.URL
}

// requestLog keeps what a test server was asked, so a test can say how
// many trips to the server a command makes.
type requestLog struct {
	mu    sync.Mutex
	asked []string
}

// requestLogs holds each account server's log, by the server's address.
var requestLogs sync.Map

func (l *requestLog) note(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		l.asked = append(l.asked, r.Method+" "+r.URL.Path)
		l.mu.Unlock()
		next.ServeHTTP(w, r)
	})
}

// askedDuring returns what the server at url was asked while do ran, with
// a run of the same request counted once: how often the CLI asks whether a
// sign-in was approved depends on how long the answer takes.
func askedDuring(t *testing.T, url string, do func()) []string {
	t.Helper()
	found, ok := requestLogs.Load(url)
	require.True(t, ok, "no account server at %s", url)
	l := found.(*requestLog)
	l.mu.Lock()
	l.asked = nil
	l.mu.Unlock()
	do()
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, a := range l.asked {
		if len(out) == 0 || out[len(out)-1] != a {
			out = append(out, a)
		}
	}
	return out
}

// Rule: a command that works asks the server only for what it came for.
// What the server offers is asked when something fails, to say why, and
// never on the way to an answer the server would have given anyway.
func TestACommandThatWorksAsksTheServerOnce(t *testing.T) {
	svc, user, url := accountServer(t)
	h := newHarness(t, "1.0.0")
	require.NoError(t, h.rt.Set(cli.EnvServer, url))

	// Signing in: start, then ask until it is approved. The approval's
	// answer says who the sign-in is for, so nothing is asked after it.
	var err error
	asked := askedDuring(t, url, func() { _, _, err = login(t, h, svc, user, true) })
	require.NoError(t, err)
	require.Equal(t, []string{"POST " + api.DeviceAuthorizationPath, "POST " + api.DeviceTokenPath}, asked)

	asked = askedDuring(t, url, func() { _, _, err = h.run("whoami") })
	require.NoError(t, err)
	require.Equal(t, []string{"GET " + api.WhoamiPath}, asked)

	asked = askedDuring(t, url, func() { _, _, err = h.run("logout") })
	require.NoError(t, err)
	require.Equal(t, []string{"DELETE " + api.CredentialPath}, asked)

	// Not signed in any more: now the CLI asks nothing of the server but
	// what it offers, to be sure that signing in is the answer.
	asked = askedDuring(t, url, func() { _, _, err = h.run("whoami") })
	require.ErrorContains(t, err, "toolrack login")
	require.Equal(t, []string{"GET " + api.ServerInfoPath}, asked)
}

var shownCode = regexp.MustCompile(`\n  ([A-Z]{4}-[A-Z]{4})\n`)

// login runs `toolrack login` and answers it as user would in a browser.
func login(t *testing.T, h *harness, svc *auth.Service, user auth.User, approve bool) (string, string, error) {
	t.Helper()
	return loginAt(t, h, svc, user, approve, nil)
}

// loginAt is login with extra flags, and with before run once the code is
// shown and before the answer: it is given what the command reads as
// standard input, and what it has written to standard error so far.
func loginAt(t *testing.T, h *harness, svc *auth.Service, user auth.User, approve bool, before func(stdin io.Writer, shown func() string), flags ...string) (string, string, error) {
	t.Helper()
	h.opts.PollInterval = 10 * time.Millisecond
	root := cli.NewRootCmd(h.rt, h.version, h.opts)
	var out bytes.Buffer
	errOut := &lockedBuffer{}
	stdin, typed := io.Pipe()
	t.Cleanup(func() { _ = typed.Close() })
	root.SetIn(stdin)
	root.SetOut(&out)
	root.SetErr(errOut)
	root.SetArgs(append([]string{"login", "--name", "test machine"}, flags...))
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(t.Context()) }()

	var code string
	require.Eventually(t, func() bool {
		m := shownCode.FindStringSubmatch(errOut.String())
		if m != nil {
			code = m[1]
		}
		return m != nil
	}, 5*time.Second, 5*time.Millisecond, "the command never showed a code")
	if before != nil {
		before(typed, errOut.String)
	}
	pending, err := svc.LookupDevice(t.Context(), user.ID, code)
	require.NoError(t, err)
	require.Equal(t, "test machine", pending.ClientName)
	require.NoError(t, svc.DecideDevice(t.Context(), user.ID, code, approve))

	select {
	case err := <-done:
		return out.String(), errOut.String(), err
	case <-time.After(10 * time.Second):
		t.Fatal("login did not finish after the answer")
		return "", "", nil
	}
}

func TestLoginWhoamiLogout(t *testing.T) {
	svc, user, url := accountServer(t)
	h := newHarness(t, "1.0.0")
	require.NoError(t, h.rt.Set(cli.EnvServer, url+"/"))

	_, _, err := h.run("whoami")
	require.ErrorContains(t, err, "Run `toolrack login`")

	out, errOut, err := login(t, h, svc, user, true)
	require.NoError(t, err)
	require.Equal(t, "Signed in to "+url+" as ada.\n", out)
	require.Contains(t, errOut, "\n  "+url+"/device\n")
	require.NotContains(t, errOut, "user_code", "the code is never part of an address")

	// The sign-in is saved where only the user can read it, and its secret
	// is never printed.
	info, err := h.rt.Stat("/home/tester/.local/state/foldwise/toolrack/credentials.json", false)
	require.NoError(t, err)
	require.Equal(t, "-rw-------", info.Mode().Perm().String())
	saved, err := h.rt.ReadFile("/home/tester/.local/state/foldwise/toolrack/credentials.json")
	require.NoError(t, err)
	token := regexp.MustCompile(`trc_[0-9a-f]{64}`).FindString(string(saved))
	require.NotEmpty(t, token)
	require.NotContains(t, out+errOut, token)

	out, _, err = h.run("whoami")
	require.NoError(t, err)
	require.Contains(t, out, "username: ada\n")
	require.Contains(t, out, "role:     administrator\n")
	require.Contains(t, out, "sign-in:  test machine (trc_")
	out, _, err = h.run("whoami", "--json")
	require.NoError(t, err)
	require.Contains(t, out, `"kind": "cli"`)

	// Signing in again replaces the sign-in and ends the old one. It makes
	// no access token.
	_, _, err = login(t, h, svc, user, true)
	require.NoError(t, err)
	signIns, err := svc.CLISessions(t.Context(), user.ID)
	require.NoError(t, err)
	require.Len(t, signIns, 1)
	require.Equal(t, "test machine", signIns[0].Name)
	tokens, err := svc.Tokens(t.Context(), user.ID)
	require.NoError(t, err)
	require.Empty(t, tokens)

	// TOOLRACK_TOKEN wins over the saved sign-in.
	require.NoError(t, h.rt.Set(cli.EnvToken, "trk_not-a-real-token"))
	_, _, err = h.run("whoami")
	require.ErrorContains(t, err, cli.EnvToken)
	h.rt.Unset(cli.EnvToken)

	out, _, err = h.run("logout")
	require.NoError(t, err)
	require.Equal(t, "Signed out of "+url+".\n", out)
	signIns, err = svc.CLISessions(t.Context(), user.ID)
	require.NoError(t, err)
	require.Empty(t, signIns, "the server ended the sign-in")
	_, _, err = h.run("whoami")
	require.ErrorContains(t, err, "Run `toolrack login`")
	out, _, err = h.run("logout")
	require.NoError(t, err)
	require.Contains(t, out, "Not signed in")
}

// The server never puts the code in an address: not in the one it names, and
// not in an optional second one.
func TestSignInAddressNeverCarriesTheCode(t *testing.T) {
	_, _, url := accountServer(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+api.DeviceAuthorizationPath, strings.NewReader("client_name=laptop"))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var answer map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&answer))
	code, _ := answer["user_code"].(string)
	require.NotEmpty(t, code)
	require.Equal(t, url+"/device", answer["verification_uri"])
	for name, value := range answer {
		if text, ok := value.(string); ok && name != "user_code" {
			require.NotContains(t, text, code, name)
		}
	}
	require.NotContains(t, answer, "verification_uri_complete")
}

func TestLoginDenied(t *testing.T) {
	svc, user, url := accountServer(t)
	h := newHarness(t, "1.0.0")
	require.NoError(t, h.rt.Set(cli.EnvServer, url))
	_, _, err := login(t, h, svc, user, false)
	require.ErrorContains(t, err, "denied")
	_, err = h.rt.Stat("/home/tester/.local/state/foldwise/toolrack/credentials.json", false)
	require.Error(t, err, "nothing is saved")
}

func TestLoginNeedsAServerThatOffersIt(t *testing.T) {
	// A server from before sign-in existed.
	srv := httptest.NewServer(server.New(server.Options{Mounts: []func(chi.Router){
		api.Mount(api.ServerInfo{Name: "toolrack", Version: "0.1.0"}),
	}}))
	t.Cleanup(srv.Close)
	h := newHarness(t, "1.0.0")
	require.NoError(t, h.rt.Set(cli.EnvServer, srv.URL))
	_, _, err := h.run("login")
	require.ErrorContains(t, err, `does not offer "device-login"`)
	_, _, err = h.run("whoami")
	require.ErrorContains(t, err, `does not offer "tokens"`)
}

// browser stands in for the person's browser: it records what it was asked
// to open.
type browser struct {
	mu     sync.Mutex
	opened []string
}

func (b *browser) open(address string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.opened = append(b.opened, address)
	return nil
}

func (b *browser) seen() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string{}, b.opened...)
}

// atTerminal makes h a CLI with a person at the terminal and b as their
// browser.
func atTerminal(h *harness) *browser {
	b := &browser{}
	h.opts.Interactive = func() bool { return true }
	h.opts.OpenBrowser = b.open
	return b
}

const credentialsFile = "/home/tester/.local/state/foldwise/toolrack/credentials.json"

func TestLoginAtATerminalOpensTheBrowserOnEnter(t *testing.T) {
	svc, user, url := accountServer(t)
	h := newHarness(t, "1.0.0")
	b := atTerminal(h)

	out, errOut, err := loginAt(t, h, svc, user, true, func(stdin io.Writer, shown func() string) {
		require.Contains(t, shown(), "Press Enter to open "+strings.TrimPrefix(url, "http://")+" in your browser")
		require.Empty(t, b.seen(), "nothing is opened before Enter")
		_, err := stdin.Write([]byte("\n"))
		require.NoError(t, err)
		require.Eventually(t, func() bool { return len(b.seen()) == 1 }, 5*time.Second, 5*time.Millisecond)
		require.Eventually(t, func() bool { return strings.Contains(shown(), "Waiting for approval") },
			5*time.Second, 5*time.Millisecond)
	}, "--server", url)
	require.NoError(t, err)
	require.Equal(t, "Signed in to "+url+" as ada.\n", out)
	require.Len(t, b.seen(), 1)
	require.Equal(t, []string{url + "/device"}, b.seen(), "the address opened never carries the code")
	require.NotContains(t, errOut, "user_code")
	require.Contains(t, errOut, "Opened your browser.")
	require.Contains(t, errOut, `Your account page lists this machine as "test machine"`)

	// The server is remembered: nothing names it now.
	out, _, err = h.run("whoami")
	require.NoError(t, err)
	require.Contains(t, out, "server:   "+url+" (remembered from the last sign-in)\n")
	require.Contains(t, out, "username: ada\n")

	// The person's config file wins over what was remembered, the
	// environment over the file, and the flag over both.
	require.NoError(t, h.rt.Mkdir("/home/tester/.config/foldwise", 0o700, true))
	require.NoError(t, h.rt.WriteFile("/home/tester/.config/foldwise/toolrack.yaml", []byte("server: http://127.0.0.1:1\n"), 0o600))
	_, _, err = h.run("whoami")
	require.ErrorContains(t, err, "reach the server at http://127.0.0.1:1")
	require.NoError(t, h.rt.Set(cli.EnvServer, url))
	out, _, err = h.run("whoami")
	require.NoError(t, err)
	require.Contains(t, out, "(from "+cli.EnvServer+")")
	_, _, err = h.run("whoami", "--server", "http://127.0.0.1:2")
	require.ErrorContains(t, err, "reach the server at http://127.0.0.1:2")
	h.rt.Unset(cli.EnvServer)

	// A file the CLI cannot read is an error that names it, not a guess.
	require.NoError(t, h.rt.WriteFile("/home/tester/.config/foldwise/toolrack.yaml", []byte("sever: x\n"), 0o600))
	_, _, err = h.run("whoami")
	require.ErrorContains(t, err, "toolrack.yaml")
	require.NoError(t, h.rt.Remove("/home/tester/.config/foldwise/toolrack.yaml", false))

	// Signing out forgets the server too.
	out, _, err = h.run("logout")
	require.NoError(t, err)
	require.Equal(t, "Signed out of "+url+".\n", out)
	saved, err := h.rt.ReadFile(credentialsFile)
	require.NoError(t, err)
	require.NotContains(t, string(saved), url)
}

func TestLoginAtATerminalNeedsNoEnter(t *testing.T) {
	svc, user, url := accountServer(t)
	h := newHarness(t, "1.0.0")
	b := atTerminal(h)
	_, errOut, err := loginAt(t, h, svc, user, true, nil, "--server", url)
	require.NoError(t, err)
	require.Empty(t, b.seen(), "approved elsewhere: nothing was opened")
	require.Contains(t, errOut, "Press Enter")

	// Denied reads as denied, and saves nothing new.
	_, _, err = loginAt(t, h, svc, user, false, nil, "--server", url)
	require.ErrorContains(t, err, "denied")
}

func TestLoginNeverOpensAnAddressElsewhere(t *testing.T) {
	// The server names an address that is not its own.
	svc, user, url := accountServerAt(t, "https://elsewhere.example")
	h := newHarness(t, "1.0.0")
	b := atTerminal(h)
	_, errOut, err := loginAt(t, h, svc, user, true, func(stdin io.Writer, _ func() string) {
		go func() { _, _ = stdin.Write([]byte("\n")) }()
	}, "--server", url)
	require.NoError(t, err)
	require.Empty(t, b.seen())
	require.NotContains(t, errOut, "Press Enter")
	require.Contains(t, errOut, "Open this address in your browser:\n\n  https://elsewhere.example/device\n")
}

func TestLoginOffersNoBrowserWhenToldNotTo(t *testing.T) {
	svc, user, url := accountServer(t)
	for _, flags := range [][]string{{"--no-browser"}, nil} {
		h := newHarness(t, "1.0.0")
		b := atTerminal(h)
		if flags == nil {
			// Nobody at a terminal: a pipe, or a script.
			h.opts.Interactive = func() bool { return false }
		}
		_, errOut, err := loginAt(t, h, svc, user, true, func(stdin io.Writer, _ func() string) {
			go func() { _, _ = stdin.Write([]byte("\n")) }()
		}, append([]string{"--server", url}, flags...)...)
		require.NoError(t, err)
		require.Empty(t, b.seen())
		require.Contains(t, errOut, "To sign in, open this address in your browser:")
		require.NotContains(t, errOut, "\r", "no line is redrawn")
		require.NotContains(t, errOut, "Press Enter")
	}
}

func TestLoginWithToken(t *testing.T) {
	svc, user, url := accountServer(t)
	secret, _, err := svc.CreateToken(t.Context(), user.ID, "ci", time.Hour)
	require.NoError(t, err)
	h := newHarness(t, "1.0.0")
	give := func(stdin string, args ...string) (string, string, error) {
		root := cli.NewRootCmd(h.rt, h.version, h.opts)
		var out, errOut bytes.Buffer
		root.SetIn(strings.NewReader(stdin))
		root.SetOut(&out)
		root.SetErr(&errOut)
		root.SetArgs(append([]string{"login", "--with-token", "--server", url}, args...))
		err := root.ExecuteContext(t.Context())
		return out.String(), errOut.String(), err
	}

	// Nothing given, and a token the server refuses: nothing is saved.
	_, _, err = give("\n")
	require.ErrorContains(t, err, "no token on standard input")
	_, _, err = give("trk_not-a-real-token\n")
	require.ErrorContains(t, err, "refused the token")
	_, err = h.rt.Stat(credentialsFile, false)
	require.Error(t, err, "nothing is saved")
	_, _, err = give(secret, "--name", "x")
	require.Error(t, err, "a token sign-in is not named")

	out, errOut, err := give(secret + "\n")
	require.NoError(t, err)
	require.Equal(t, "Signed in to "+url+" as ada.\n", out)
	require.Contains(t, errOut, "cannot run a relay")
	require.NotContains(t, out+errOut, secret)

	// It is saved like a sign-in, and the server is remembered.
	out, _, err = h.run("whoami")
	require.NoError(t, err)
	require.Contains(t, out, "token:    ci (trk_")
	info, err := h.rt.Stat(credentialsFile, false)
	require.NoError(t, err)
	require.Equal(t, "-rw-------", info.Mode().Perm().String())
}
