package cli

import (
	"strings"
	"testing"

	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/api"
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

// Rule: one function decides which rack `toolrack mcp` asks for, and the
// first of these that names one wins: the flag, the environment, a
// directory in the person's config, the project file, the person's config,
// and then the server's choice.
func TestTheRackIsChosenWhereTheHarnessIsOpened(t *testing.T) {
	a := rackApp(t)
	resolved := func() (string, string) {
		t.Helper()
		got, err := a.resolveRack()
		rack, source := got.Rack, got.Source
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

	// The project file is above it, found from a directory below.
	write(t, a, testProject+"/"+ProjectFile, "rack: \"@pat/review\"\n")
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
		_, err := a.resolveRack()
		require.ErrorContains(t, err, "cannot name a rack", bad)
	}
}

// Rule: a project file is followed as it is written, with nobody's
// approval, and a change to it is followed too. The nearest one is the
// project's. One that cannot be read as a project file stops `toolrack
// mcp`: it never falls back to another rack. It holds a rack and nothing
// else, and can never name a server. What an older CLI kept of approvals
// and pins is not read.
func TestAProjectFileIsFollowedAsWritten(t *testing.T) {
	a := rackApp(t)
	file := testProject + "/" + ProjectFile
	// The config has a rack to fall back to, which must not be used.
	write(t, a, testConfig, "rack: everyday\n")

	for _, rack := range []string{"review", "everything"} {
		write(t, a, file, "rack: "+rack+"\n")
		got, err := a.resolveRack()
		require.NoError(t, err)
		require.Equal(t, chosen{Rack: rack, Source: "from " + file}, got)
	}

	// The nearest file is the project's: one further up is not looked at.
	write(t, a, "/home/tester/work/"+ProjectFile, "rack: above\n")
	got, err := a.resolveRack()
	require.NoError(t, err)
	require.Equal(t, "everything", got.Rack)

	// The person overrules the file.
	a.rack = "mine"
	got, err = a.resolveRack()
	require.NoError(t, err)
	require.Equal(t, "mine", got.Rack)
	a.rack = ""

	// It names a rack and nothing else.
	for content, want := range map[string]string{
		"server: https://mcp.example.com\nrack: review\n": "cannot name a toolrack server",
		"rack: review\ndirectories:\n  /: all\n":          "nothing else",
		"# nothing\n":                                     "names no rack",
		"rack: Not A Rack\n":                              "cannot name a rack",
		"rack: [a, b]\n":                                  "nothing else",
	} {
		write(t, a, file, content)
		_, err = a.resolveRack()
		require.ErrorContains(t, err, want, content)
		require.ErrorContains(t, err, file, content)
	}

	// Records an older CLI left beside the sign-ins decide nothing: not a
	// pin for this directory, and not a missing approval.
	write(t, a, file, "rack: review\n")
	state, err := a.statePath("")
	require.NoError(t, err)
	require.NoError(t, a.rt.Mkdir(state, 0o700, true))
	write(t, a, state+"/pins.json", `{"servers":{"`+api.DefaultServer+`":{"`+testProject+`":{"rack":"pinned","token":1,"secret":"trk_pinned"}}}}`)
	write(t, a, state+"/trust.json", `{"files":{}}`)
	got, err = a.resolveRack()
	require.NoError(t, err)
	require.Equal(t, "review", got.Rack)
}

// Rule: the person's config file is read strictly, with its new keys.
func TestTheConfigFileNamesARackAndDirectories(t *testing.T) {
	a := rackApp(t)
	write(t, a, testConfig, "server: mcp.example.com\nrack: everyday\ndirectories:\n  ~/work: work\n")
	cfg, err := a.loadConfig()
	require.NoError(t, err)
	require.Equal(t, userConfig{Server: "mcp.example.com", Rack: "everyday", Directories: map[string]string{"~/work": "work"}}, cfg)
	write(t, a, testConfig, "racks: everyday\n")
	_, err = a.resolveRack()
	require.Error(t, err)
}
