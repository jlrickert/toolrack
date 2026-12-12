package cli_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/cli"
	"github.com/jlrickert/toolrack/internal/update"
	"github.com/jlrickert/toolrack/internal/update/updatetest"
)

// harness runs the CLI as version `version`, installed at /opt/bin/toolrack
// inside a test filesystem.
type harness struct {
	t       *testing.T
	rt      *toolkit.Runtime
	version string
	opts    cli.Options
}

func newHarness(t *testing.T, version string) *harness {
	t.Helper()
	rt, err := toolkit.NewTestRuntime(t.TempDir(), "/home/tester", "tester")
	require.NoError(t, err)
	require.NoError(t, rt.Mkdir("/opt/bin", 0o755, true))
	require.NoError(t, rt.WriteFile("/opt/bin/toolrack", []byte("old toolrack"), 0o755))
	return &harness{t: t, rt: rt, version: version, opts: cli.Options{
		Executable: func() (string, error) { return "/opt/bin/toolrack", nil },
		Terminal:   func() bool { return false },
		// A person runs it, unless a test says an agent or a script does.
		Interactive: func() bool { return true },
		GOOS:        "linux",
		GOARCH:      "amd64",
	}}
}

// run returns what the command wrote to standard output and standard error.
func (h *harness) run(args ...string) (stdout, stderr string, err error) {
	h.t.Helper()
	root := cli.NewRootCmd(h.rt, h.version, h.opts)
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	err = root.ExecuteContext(h.t.Context())
	return out.String(), errOut.String(), err
}

// unattended makes h a CLI that a program runs: nobody is at a terminal.
func (h *harness) unattended() *harness {
	h.opts.Interactive = func() bool { return false }
	return h
}

func (h *harness) installed() string {
	h.t.Helper()
	data, err := h.rt.ReadFile("/opt/bin/toolrack")
	require.NoError(h.t, err)
	return string(data)
}

// Rule: the CLI runs in a script as well as at a terminal, and does not
// decide who may run it: the server says what a credential may do. The one
// command held to a terminal is `trust`, which asks its person something
// no server can check.
func TestOnlyTrustNeedsATerminal(t *testing.T) {
	const refused = "is for a person at a terminal"
	r := chi.NewRouter()
	api.Mount(api.ServerInfo{Name: "toolrack", Version: "0.2.0"})(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	h := newHarness(t, "1.0.0")
	h.opts.Releases = updatetest.New(t, "1.0.0", "linux", "amd64").Source
	require.NoError(t, h.rt.Set(cli.EnvServer, srv.URL))

	// With nobody at a terminal, every command gets as far as its own
	// work. Most fail here for reasons of their own: this server offers
	// them nothing, and nobody is signed in.
	h.unattended()
	_, _, err := h.run("server", "info")
	require.NoError(t, err)
	for _, args := range [][]string{
		{"logout"}, {"whoami"}, {"whoami", "--json"}, {"use"}, {"use", "review"}, {"use", "--none"}, {"racks"},
		{"raise", "notes__write"}, {"raises"}, {"lower", "--all"},
		{"mcp"}, {"hook", "pre-tool-use"}, {"relay"}, {"relay", "check"}, {"update", "--check"}, {"version"},
		{"token", "create", "ci"}, {"token", "list"}, {"token", "revoke", "1"},
		{"login", "--with-token"}, {"help"}, {"help", "whoami"}, {"whoami", "--help"},
		{"completion", "zsh"}, {"__complete", "who"}, {"__complete", "use", ""}, {},
	} {
		_, _, err := h.run(args...)
		if err != nil {
			require.NotContains(t, err.Error(), refused, "toolrack %v", args)
		}
	}

	// Trusting a file is refused to a program, before anything is read.
	out, _, err := h.run("trust")
	require.ErrorContains(t, err, refused)
	require.Empty(t, out)
	_, _, err = h.run("trust", "--help")
	require.NoError(t, err)
}

func TestMCPNeedsAServerThatOffersIt(t *testing.T) {
	r := chi.NewRouter()
	api.Mount(api.ServerInfo{Name: "toolrack", Version: "0.2.0", Capabilities: []string{api.CapTokens}})(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	h := newHarness(t, "1.0.0")
	require.NoError(t, h.rt.Set(cli.EnvServer, srv.URL))

	out, _, err := h.run("mcp")
	require.ErrorContains(t, err, `does not offer "gateway"`)
	require.NotContains(t, err.Error(), "\n")
	require.Empty(t, out, "nothing but MCP goes to standard output")
}

func TestServerInfo(t *testing.T) {
	r := chi.NewRouter()
	api.Mount(api.ServerInfo{
		Name:         "toolrack",
		Version:      "1.2.3",
		Extensions:   []string{"billing"},
		Capabilities: []string{"drafts", "billing.invoices"},
	})(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	h := newHarness(t, "1.0.0")

	out, _, err := h.run("server", "info", "--server", srv.URL)
	require.NoError(t, err)
	require.Contains(t, out, "version:      1.2.3\n")
	require.Contains(t, out, "extensions:   billing\n")
	require.Contains(t, out, "capabilities: billing.invoices, drafts\n")

	// The environment variable names the server when the flag is absent.
	require.NoError(t, h.rt.Set(cli.EnvServer, srv.URL))
	out, _, err = h.run("server", "info", "--json")
	require.NoError(t, err)
	var info api.ServerInfo
	require.NoError(t, json.Unmarshal([]byte(out), &info))
	require.Equal(t, "1.2.3", info.Version)
	require.True(t, info.Offers("drafts"))

	_, _, err = h.run("server", "info", "--server", "http://127.0.0.1:1")
	require.ErrorContains(t, err, "reach the server")
}

func TestUpdateInstallsANewerRelease(t *testing.T) {
	h := newHarness(t, "1.3.0")
	h.opts.Releases = updatetest.New(t, "1.4.0", "linux", "amd64").Source
	require.NoError(t, h.rt.WriteFile("/opt/bin/toolrackd", []byte("old toolrackd"), 0o755))

	out, _, err := h.run("update")
	require.NoError(t, err)
	require.Contains(t, out, "updated /opt/bin/toolrack\n")
	require.Contains(t, out, "updated /opt/bin/toolrackd\n")
	require.Contains(t, out, "toolrack 1.3.0 -> 1.4.0\n")
	require.Equal(t, "new toolrack 1.4.0", h.installed())
}

func TestUpdateCheckChangesNothing(t *testing.T) {
	h := newHarness(t, "1.3.0")
	h.opts.Releases = updatetest.New(t, "1.4.0", "linux", "amd64").Source

	out, _, err := h.run("update", "--check")
	require.NoError(t, err)
	require.Contains(t, out, "toolrack 1.4.0 is available (this is 1.3.0); update with `toolrack update`")
	require.Equal(t, "old toolrack", h.installed())

	h.version = "1.4.0"
	out, _, err = h.run("update", "--check")
	require.NoError(t, err)
	require.Equal(t, "toolrack 1.4.0 is up to date\n", out)
}

func TestUpdateWhenCurrentOrNewer(t *testing.T) {
	releases := updatetest.New(t, "1.4.0", "linux", "amd64")
	for _, version := range []string{"1.4.0", "1.5.0"} {
		h := newHarness(t, version)
		h.opts.Releases = releases.Source
		out, _, err := h.run("update")
		require.NoError(t, err)
		require.Contains(t, out, "is up to date")
		require.Equal(t, "old toolrack", h.installed(), "the latest release never downgrades")
	}

	// Asking for an older release by number does install it.
	h := newHarness(t, "1.5.0")
	h.opts.Releases = releases.Source
	out, _, err := h.run("update", "--version", "1.4.0")
	require.NoError(t, err)
	require.Contains(t, out, "toolrack 1.5.0 -> 1.4.0\n")
	require.Equal(t, "new toolrack 1.4.0", h.installed())
}

func TestUpdateRefusals(t *testing.T) {
	releases := updatetest.New(t, "1.4.0", "linux", "amd64")

	t.Run("homebrew", func(t *testing.T) {
		h := newHarness(t, "1.3.0")
		h.opts.Releases = releases.Source
		cellar := "/opt/homebrew/Cellar/toolrack/1.3.0/bin"
		require.NoError(t, h.rt.Mkdir(cellar, 0o755, true))
		require.NoError(t, h.rt.WriteFile(cellar+"/toolrack", []byte("brewed"), 0o755))
		require.NoError(t, h.rt.Mkdir("/opt/homebrew/bin", 0o755, true))
		// Homebrew links the Cellar's file into its bin directory.
		require.NoError(t, h.rt.Symlink(cellar+"/toolrack", "/opt/homebrew/bin/toolrack"))
		h.opts.Executable = func() (string, error) { return "/opt/homebrew/bin/toolrack", nil }

		_, _, err := h.run("update")
		require.ErrorContains(t, err, "brew upgrade toolrack")
		data, err := h.rt.ReadFile(cellar + "/toolrack")
		require.NoError(t, err)
		require.Equal(t, "brewed", string(data))

		// --check still answers, and names the right command.
		out, _, err := h.run("update", "--check")
		require.NoError(t, err)
		require.Contains(t, out, "update with `brew upgrade toolrack`")
	})

	t.Run("local build", func(t *testing.T) {
		h := newHarness(t, "dev")
		h.opts.Releases = releases.Source
		_, _, err := h.run("update")
		require.ErrorContains(t, err, "local build")
		require.Equal(t, "old toolrack", h.installed())
	})

	t.Run("bad signature", func(t *testing.T) {
		tampered := updatetest.New(t, "1.4.0", "linux", "amd64")
		tampered.Files["latest/download/checksums.txt"] = append(tampered.Files["latest/download/checksums.txt"], '\n')
		h := newHarness(t, "1.3.0")
		h.opts.Releases = tampered.Source
		_, _, err := h.run("update")
		require.ErrorContains(t, err, "signature does not match")
		require.Equal(t, "old toolrack", h.installed())
	})

	t.Run("no build for this machine", func(t *testing.T) {
		h := newHarness(t, "1.3.0")
		h.opts.Releases = releases.Source
		h.opts.GOARCH = "riscv64"
		_, _, err := h.run("update")
		require.ErrorContains(t, err, "no build for linux/riscv64")
	})
}

func TestUpdateNotice(t *testing.T) {
	releases := updatetest.New(t, "1.4.0", "linux", "amd64")
	r := chi.NewRouter()
	api.Mount(api.ServerInfo{Name: "toolrack", Version: "1.2.3"})(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	// An ordinary command, to be followed by the notice or not.
	ordinary := []string{"server", "info", "--server", srv.URL}
	terminal := func(h *harness) *harness {
		h.opts.Releases = releases.Source
		h.opts.Terminal = func() bool { return true }
		return h
	}

	h := terminal(newHarness(t, "1.3.0"))
	out, errOut, err := h.run(ordinary...)
	require.NoError(t, err)
	require.NotContains(t, out, "is available", "the notice never goes to standard output")
	require.Contains(t, errOut, "toolrack 1.4.0 is available (this is 1.3.0)")
	require.Contains(t, errOut, update.EnvNoCheck)

	// Commands whose output is a protocol or already about versions stay quiet.
	for _, args := range [][]string{{"version"}, {"update", "--check"}} {
		_, errOut, err = terminal(newHarness(t, "1.3.0")).run(args...)
		require.NoError(t, err)
		require.Empty(t, errOut, args)
	}

	// So do an up-to-date CLI, a pipe, and anyone who asked not to be told.
	_, errOut, _ = terminal(newHarness(t, "1.4.0")).run(ordinary...)
	require.Empty(t, errOut)

	h = terminal(newHarness(t, "1.3.0"))
	h.opts.Terminal = func() bool { return false }
	_, errOut, _ = h.run(ordinary...)
	require.Empty(t, errOut)

	h = terminal(newHarness(t, "1.3.0"))
	require.NoError(t, h.rt.Set(update.EnvNoCheck, "1"))
	before := releases.Fetches.Load()
	_, errOut, _ = h.run(ordinary...)
	require.Empty(t, errOut)
	require.Equal(t, before, releases.Fetches.Load(), "nothing is even asked")
}
