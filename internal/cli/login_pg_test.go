package cli_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/auth/authtest"
	"github.com/jlrickert/toolrack/internal/cli"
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
	env := authtest.New(t)
	svc, err := auth.New(env.Pool, auth.Options{Hash: authtest.FastHash, DeviceInterval: time.Millisecond})
	require.NoError(t, err)
	user, err := svc.CreateUser(t.Context(), auth.NewUser{Username: "ada", Password: authtest.Password, Admin: true})
	require.NoError(t, err)
	srv := httptest.NewServer(server.New(server.Options{
		Middleware: []func(http.Handler) http.Handler{svc.Middleware},
		Mounts: []func(chi.Router){
			api.Mount(api.ServerInfo{Name: "toolrack", Version: "9.9.9", Capabilities: api.Core}),
			api.MountAccount(api.AccountOptions{Auth: svc}),
		},
	}))
	t.Cleanup(srv.Close)
	return svc, user, srv.URL
}

var shownCode = regexp.MustCompile(`\n  ([A-Z]{4}-[A-Z]{4})\n`)

// login runs `toolrack login` and answers it as user would in a browser.
func login(t *testing.T, h *harness, svc *auth.Service, user auth.User, approve bool) (string, string, error) {
	t.Helper()
	h.opts.PollInterval = 10 * time.Millisecond
	root := cli.NewRootCmd(h.rt, h.version, h.opts)
	var out bytes.Buffer
	errOut := &lockedBuffer{}
	root.SetOut(&out)
	root.SetErr(errOut)
	root.SetArgs([]string{"login", "--name", "test machine"})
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
	require.Contains(t, errOut, url+"/device?user_code=")

	// The sign-in is saved where only the user can read it, and the token
	// is never printed.
	info, err := h.rt.Stat("/home/tester/.local/state/toolrack/credentials.json", false)
	require.NoError(t, err)
	require.Equal(t, "-rw-------", info.Mode().Perm().String())
	saved, err := h.rt.ReadFile("/home/tester/.local/state/toolrack/credentials.json")
	require.NoError(t, err)
	token := regexp.MustCompile(`trk_[0-9a-f]{64}`).FindString(string(saved))
	require.NotEmpty(t, token)
	require.NotContains(t, out+errOut, token)

	out, _, err = h.run("whoami")
	require.NoError(t, err)
	require.Contains(t, out, "username: ada\n")
	require.Contains(t, out, "an access token cannot administer")
	require.Contains(t, out, "toolrack CLI on test machine")
	out, _, err = h.run("whoami", "--json")
	require.NoError(t, err)
	require.Contains(t, out, `"kind": "cli"`)

	// Signing in again replaces the token and revokes the old one.
	_, _, err = login(t, h, svc, user, true)
	require.NoError(t, err)
	tokens, err := svc.Tokens(t.Context(), user.ID)
	require.NoError(t, err)
	require.Len(t, tokens, 1)

	// TOOLRACK_TOKEN wins over the saved sign-in.
	require.NoError(t, h.rt.Set(cli.EnvToken, "trk_not-a-real-token"))
	_, _, err = h.run("whoami")
	require.ErrorContains(t, err, cli.EnvToken)
	h.rt.Unset(cli.EnvToken)

	out, _, err = h.run("logout")
	require.NoError(t, err)
	require.Equal(t, "Signed out of "+url+".\n", out)
	tokens, err = svc.Tokens(t.Context(), user.ID)
	require.NoError(t, err)
	require.Empty(t, tokens, "the server revoked the token")
	_, _, err = h.run("whoami")
	require.ErrorContains(t, err, "Run `toolrack login`")
	out, _, err = h.run("logout")
	require.NoError(t, err)
	require.Contains(t, out, "Not signed in")
}

func TestLoginDenied(t *testing.T) {
	svc, user, url := accountServer(t)
	h := newHarness(t, "1.0.0")
	require.NoError(t, h.rt.Set(cli.EnvServer, url))
	_, _, err := login(t, h, svc, user, false)
	require.ErrorContains(t, err, "denied")
	_, err = h.rt.Stat("/home/tester/.local/state/toolrack/credentials.json", false)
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
