package cli

import (
	"strings"
	"testing"

	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/stretchr/testify/require"
)

const (
	testConfig  = "/home/tester/.config/foldwise/toolrack.yaml"
	testProject = "/home/tester/work/app"
)

// rackApp is a CLI in a test filesystem, started in a project directory.
func rackApp(t *testing.T) *app {
	t.Helper()
	rt, err := toolkit.NewTestRuntime(t.TempDir(), "/home/tester", "tester")
	require.NoError(t, err)
	require.NoError(t, rt.Mkdir("/home/tester/.config/foldwise", 0o700, true))
	require.NoError(t, rt.Mkdir(testProject+"/cmd/tool", 0o755, true))
	require.NoError(t, rt.Setwd(testProject+"/cmd/tool"))
	return &app{rt: rt}
}

func write(t *testing.T, a *app, path, content string) {
	t.Helper()
	require.NoError(t, a.rt.WriteFile(path, []byte(content), 0o600))
}

// approve records a project file as its person would with `toolrack trust`.
func approve(t *testing.T, a *app) {
	t.Helper()
	wd, err := a.workingDir()
	require.NoError(t, err)
	p, err := a.findProject(wd)
	require.NoError(t, err)
	require.NotNil(t, p)
	trust, err := a.loadTrust()
	require.NoError(t, err)
	trust.Files[p.Path] = p.Sum
	require.NoError(t, a.saveTrust(trust))
}

// Rule: one function decides which rack `toolrack mcp` asks for, and the
// first of these that names one wins: the flag, the environment, a
// directory in the person's config, an approved project file, the person's
// config, and then the server's choice.
func TestTheRackIsChosenWhereTheHarnessIsOpened(t *testing.T) {
	a := rackApp(t)
	resolved := func() (string, string) {
		t.Helper()
		rack, source, err := a.resolveRack()
		require.NoError(t, err)
		return rack, source
	}

	// Nothing names one: the server chooses.
	rack, source := resolved()
	require.Empty(t, rack)
	require.Equal(t, rackFromDefault, source)

	// The person's config.
	write(t, a, testConfig, "rack: everyday\n")
	rack, source = resolved()
	require.Equal(t, "everyday", rack)
	require.Equal(t, rackFromConfig, source)

	// An approved project file is above it, found from a directory below.
	write(t, a, testProject+"/"+ProjectFile, "rack: \"@pat/review\"\n")
	approve(t, a)
	rack, source = resolved()
	require.Equal(t, "@pat/review", rack)
	require.Contains(t, source, testProject+"/"+ProjectFile)

	// The person's own directories are above the project: a person can
	// always overrule a repository. The deepest directory wins, and one
	// that only starts with the same letters is another directory.
	write(t, a, testConfig, "rack: everyday\ndirectories:\n  ~/work: work\n  /home/tester/work/app/cmd: narrow\n  /home/tester/work/ap: wrong\n  relative/path: wrong\n")
	rack, source = resolved()
	require.Equal(t, "narrow", rack)
	require.Contains(t, source, "/work/app/cmd")
	require.NoError(t, a.rt.Setwd(testProject))
	rack, _ = resolved()
	require.Equal(t, "work", rack)

	// The environment, then the flag, above everything.
	require.NoError(t, a.rt.Set(EnvRack, "from-env"))
	rack, source = resolved()
	require.Equal(t, "from-env", rack)
	require.Equal(t, rackFromEnv, source)
	a.rack = "@pat/from-flag"
	rack, source = resolved()
	require.Equal(t, "@pat/from-flag", rack)
	require.Equal(t, rackFromFlag, source)

	// What cannot name a rack is refused wherever it was written.
	for _, bad := range []string{"Not A Rack", "@pat", "@pat/", "pat/review", "a\nb", "@pat/review/more", strings.Repeat("a", 200)} {
		a.rack = bad
		_, _, err := a.resolveRack()
		require.ErrorContains(t, err, "cannot name a rack", bad)
	}
}

// Rule: a project file is used only while its content is what its person
// approved. One that was never approved, or has changed since, stops
// `toolrack mcp`: it never falls back to another rack. It holds a rack and
// nothing else, and can never name a server.
func TestAProjectFileIsUsedOnlyWhileApproved(t *testing.T) {
	a := rackApp(t)
	file := testProject + "/" + ProjectFile
	// The config has a rack to fall back to, which must not be used.
	write(t, a, testConfig, "rack: everyday\n")

	write(t, a, file, "rack: review\n")
	_, _, err := a.resolveRack()
	require.ErrorContains(t, err, file)
	require.ErrorContains(t, err, "you have not approved it")
	require.ErrorContains(t, err, "toolrack trust")

	approve(t, a)
	rack, _, err := a.resolveRack()
	require.NoError(t, err)
	require.Equal(t, "review", rack)

	// A change, even one that names the same rack, needs approving again.
	write(t, a, file, "rack: review # the same rack\n")
	_, _, err = a.resolveRack()
	require.ErrorContains(t, err, "has changed since you approved it")
	write(t, a, file, "rack: everything\n")
	_, _, err = a.resolveRack()
	require.ErrorContains(t, err, "now names the rack everything")
	approve(t, a)
	rack, _, err = a.resolveRack()
	require.NoError(t, err)
	require.Equal(t, "everything", rack)

	// The nearest file is the project's: one further up is not looked at.
	write(t, a, "/home/tester/work/"+ProjectFile, "rack: above\n")
	rack, _, err = a.resolveRack()
	require.NoError(t, err)
	require.Equal(t, "everything", rack)

	// The person overrules an unapproved file without approving it.
	write(t, a, file, "rack: unread\n")
	a.rack = "mine"
	rack, _, err = a.resolveRack()
	require.NoError(t, err)
	require.Equal(t, "mine", rack)
	a.rack = ""

	// It names a rack and nothing else.
	for content, want := range map[string]string{
		"server: https://mcp.example.com\nrack: review\n": "cannot name a server",
		"rack: review\ndirectories:\n  /: all\n":          "nothing else",
		"# nothing\n":                                     "names no rack",
		"rack: Not A Rack\n":                              "cannot name a rack",
		"rack: [a, b]\n":                                  "nothing else",
	} {
		write(t, a, file, content)
		_, _, err = a.resolveRack()
		require.ErrorContains(t, err, want, content)
		require.ErrorContains(t, err, file, content)
	}

	// A trust record that cannot be read approves nothing.
	write(t, a, file, "rack: review\n")
	approve(t, a)
	path, err := a.statePath(trustFile)
	require.NoError(t, err)
	require.Equal(t, "/home/tester/.local/state/foldwise/toolrack/trust.json", path)
	write(t, a, path, "not json")
	_, _, err = a.resolveRack()
	require.ErrorContains(t, err, "you have not approved it")
}

// Rule: the person's config file is read strictly, with its new keys.
func TestTheConfigFileNamesARackAndDirectories(t *testing.T) {
	a := rackApp(t)
	write(t, a, testConfig, "server: mcp.example.com\nrack: everyday\ndirectories:\n  ~/work: work\n")
	cfg, err := a.loadConfig()
	require.NoError(t, err)
	require.Equal(t, userConfig{Server: "mcp.example.com", Rack: "everyday", Directories: map[string]string{"~/work": "work"}}, cfg)
	write(t, a, testConfig, "racks: everyday\n")
	_, _, err = a.resolveRack()
	require.Error(t, err)
}
