package update_test

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jlrickert/cli-toolkit/clock"
	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/update"
	"github.com/jlrickert/toolrack/internal/update/updatetest"
)

func newReleases(t *testing.T, version string) *updatetest.Releases {
	t.Helper()
	return updatetest.New(t, version, "linux", "amd64")
}

func archive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	return updatetest.Archive(t, files)
}

func TestLatestAndDownload(t *testing.T) {
	f := newReleases(t, "1.4.0")
	rel, err := f.Source.Latest(t.Context())
	require.NoError(t, err)
	require.Equal(t, "1.4.0", rel.Version)

	files, err := f.Source.Download(t.Context(), rel, "linux", "amd64")
	require.NoError(t, err)
	require.Equal(t, "new toolrack 1.4.0", string(files["toolrack"]))
	require.Equal(t, "new toolrackd 1.4.0", string(files["toolrackd"]))
	require.NotContains(t, files, "README.md")

	_, err = f.Source.Download(t.Context(), rel, "plan9", "amd64")
	require.ErrorContains(t, err, "no build for plan9/amd64")
}

func TestSpecificVersion(t *testing.T) {
	f := newReleases(t, "1.4.0")
	rel, err := f.Source.Version(t.Context(), "v1.4.0")
	require.NoError(t, err)
	require.Equal(t, "1.4.0", rel.Version)

	_, err = f.Source.Version(t.Context(), "1.3.0")
	require.ErrorContains(t, err, "not found")
	_, err = f.Source.Version(t.Context(), "latest")
	require.ErrorContains(t, err, "not a release version")

	// A genuine release served in place of the one asked for is refused.
	f.Files["download/v1.3.0/checksums.txt"] = f.Files["latest/download/checksums.txt"]
	f.Files["download/v1.3.0/checksums.txt.sig"] = f.Files["latest/download/checksums.txt.sig"]
	_, err = f.Source.Version(t.Context(), "1.3.0")
	require.ErrorContains(t, err, "asked for release 1.3.0")
}

func TestTamperingIsRefused(t *testing.T) {
	t.Run("checksums changed", func(t *testing.T) {
		f := newReleases(t, "1.4.0")
		f.Files["latest/download/checksums.txt"] = append(f.Files["latest/download/checksums.txt"], "extra\n"...)
		_, err := f.Source.Latest(t.Context())
		require.ErrorContains(t, err, "signature does not match")
	})
	t.Run("signed by another key", func(t *testing.T) {
		f := newReleases(t, "1.4.0")
		other, _, err := update.GenerateKey()
		require.NoError(t, err)
		f.Source.Key, err = update.ParsePublicKey(other)
		require.NoError(t, err)
		_, err = f.Source.Latest(t.Context())
		require.ErrorContains(t, err, "signature does not match")
	})
	t.Run("no signature", func(t *testing.T) {
		f := newReleases(t, "1.4.0")
		delete(f.Files, "latest/download/checksums.txt.sig")
		_, err := f.Source.Latest(t.Context())
		require.ErrorContains(t, err, "no signature")
	})
	t.Run("archive changed", func(t *testing.T) {
		f := newReleases(t, "1.4.0")
		rel, err := f.Source.Latest(t.Context())
		require.NoError(t, err)
		f.Files["download/v1.4.0/toolrack_1.4.0_linux_amd64.tar.gz"] = archive(t, map[string]string{"toolrack": "evil"})
		_, err = f.Source.Download(t.Context(), rel, "linux", "amd64")
		require.ErrorContains(t, err, "does not match its signed checksum")
	})
	t.Run("no key in this build", func(t *testing.T) {
		f := newReleases(t, "1.4.0")
		f.Source.Key = nil
		_, err := f.Source.Latest(t.Context())
		require.ErrorIs(t, err, update.ErrNoKey)
		require.Zero(t, f.Fetches.Load(), "nothing is downloaded without a key to check it against")
	})
}

func TestPublicKeyFile(t *testing.T) {
	public, _, err := update.GenerateKey()
	require.NoError(t, err)
	_, err = update.ParsePublicKey("# a comment\n\n" + public + "\n")
	require.NoError(t, err)
	_, err = update.ParsePublicKey("# only a comment\n")
	require.ErrorIs(t, err, update.ErrNoKey)
	_, err = update.ParsePublicKey("not-base64!\n")
	require.Error(t, err)
	_, err = update.ParsePublicKey(public + "\n" + public + "\n")
	require.ErrorContains(t, err, "more than one")
}

func TestSignErrorsDoNotEchoTheKey(t *testing.T) {
	_, _, err := update.Sign("definitely-not-a-key", []byte("data"))
	require.Error(t, err)
	require.NotContains(t, err.Error(), "definitely-not-a-key")
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"1.2.4", "1.2.3", true},
		{"1.10.0", "1.9.9", true},
		{"v2.0.0", "1.9.9", true},
		{"1.2.3", "1.2.3", false},
		{"1.2.3", "1.2.4", false},
		{"1.2.3", "1.2.3-rc.1", true},
		{"1.2.3-rc.1", "1.2.3", false},
		{"1.2.3-rc.2", "1.2.3-rc.1", true},
		{"1.2.3-rc.10", "1.2.3-rc.9", true},
		{"1.2.3-rc.1", "1.2.3-beta.5", true},
		{"1.2.3", "dev", false},
		{"dev", "1.2.3", false},
		{"1.2", "1.1.0", false},
	} {
		require.Equal(t, c.want, update.Newer(c.a, c.b), "%s newer than %s", c.a, c.b)
	}
	require.True(t, update.Released("0.1.0"))
	require.False(t, update.Released("dev"))
	require.False(t, update.Released("1.02.3"))
}

func newRuntime(t *testing.T) *toolkit.Runtime {
	t.Helper()
	rt, err := toolkit.NewTestRuntime(t.TempDir(), "/home/tester", "tester")
	require.NoError(t, err)
	return rt
}

func TestInstall(t *testing.T) {
	rt := newRuntime(t)
	require.NoError(t, rt.Mkdir("/opt/bin", 0o755, true))
	require.NoError(t, rt.WriteFile("/opt/bin/toolrack", []byte("old"), 0o755))
	files := map[string][]byte{"toolrack": []byte("new cli"), "toolrackd": []byte("new daemon")}

	// With no toolrackd installed there, only the CLI is replaced.
	replaced, err := update.Install(rt, "/opt/bin/toolrack", files)
	require.NoError(t, err)
	require.Equal(t, []string{"/opt/bin/toolrack"}, replaced)
	got, err := rt.ReadFile("/opt/bin/toolrack")
	require.NoError(t, err)
	require.Equal(t, "new cli", string(got))
	_, err = rt.Stat("/opt/bin/toolrackd", false)
	require.Error(t, err)

	// A toolrackd beside it is kept in step.
	require.NoError(t, rt.WriteFile("/opt/bin/toolrackd", []byte("old"), 0o755))
	replaced, err = update.Install(rt, "/opt/bin/toolrack", files)
	require.NoError(t, err)
	require.Len(t, replaced, 2)
	got, err = rt.ReadFile("/opt/bin/toolrackd")
	require.NoError(t, err)
	require.Equal(t, "new daemon", string(got))

	info, err := rt.Stat("/opt/bin/toolrack", false)
	require.NoError(t, err)
	require.NotZero(t, info.Mode().Perm()&0o100, "the new binary is executable")
	entries, err := rt.ReadDir("/opt/bin")
	require.NoError(t, err)
	require.Len(t, entries, 2, "no temporary files are left behind")
}

func TestInstallFailureKeepsTheOldBinary(t *testing.T) {
	rt := newRuntime(t)
	require.NoError(t, rt.Mkdir("/opt/bin", 0o755, true))
	require.NoError(t, rt.WriteFile("/opt/bin/toolrack", []byte("old"), 0o755))
	require.NoError(t, rt.Chmod("/opt/bin", 0o555))
	t.Cleanup(func() { _ = rt.Chmod("/opt/bin", 0o755) })

	_, err := update.Install(rt, "/opt/bin/toolrack", map[string][]byte{"toolrack": []byte("new")})
	require.ErrorContains(t, err, "cannot write to /opt/bin")
	got, err := rt.ReadFile("/opt/bin/toolrack")
	require.NoError(t, err)
	require.Equal(t, "old", string(got))

	_, err = update.Install(rt, "/opt/bin/toolrack", map[string][]byte{})
	require.ErrorContains(t, err, "no toolrack binary")
}

func TestHomebrew(t *testing.T) {
	require.True(t, update.Homebrew("/opt/homebrew/Cellar/toolrack/1.2.3/bin/toolrack"))
	require.True(t, update.Homebrew("/home/linuxbrew/.linuxbrew/Cellar/toolrack/1.2.3/bin/toolrack"))
	require.False(t, update.Homebrew("/usr/local/bin/toolrack"))
	require.False(t, update.Homebrew("/home/tester/bin/toolrack"))
}

func TestNotice(t *testing.T) {
	require.Empty(t, update.Notice("1.4.0", "1.4.0", false))
	require.Empty(t, update.Notice("1.4.0", "1.3.0", false))
	require.Empty(t, update.Notice("1.4.0", "", false))
	require.Contains(t, update.Notice("1.3.0", "1.4.0", false), "`toolrack update`")
	brew := update.Notice("1.3.0", "1.4.0", true)
	require.Contains(t, brew, "`brew upgrade toolrack`")
	require.NotContains(t, brew, "toolrack update")
}

func TestNoticeEnabled(t *testing.T) {
	rt := newRuntime(t)
	require.True(t, update.NoticeEnabled(rt, "1.3.0", true))
	require.False(t, update.NoticeEnabled(rt, "1.3.0", false), "nobody would read it")
	require.False(t, update.NoticeEnabled(rt, "dev", true), "a local build has no release to compare with")

	require.NoError(t, rt.Set("CI", "true"))
	require.False(t, update.NoticeEnabled(rt, "1.3.0", true))
	rt.Unset("CI")
	require.NoError(t, rt.Set(update.EnvNoCheck, "1"))
	require.False(t, update.NoticeEnabled(rt, "1.3.0", true))
}

func TestCheckerAsksAtMostOncePerDay(t *testing.T) {
	f := newReleases(t, "1.4.0")
	rt := newRuntime(t)
	clk := clock.NewTestClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	require.NoError(t, rt.SetClock(clk))
	c := &update.Checker{RT: rt, Source: f.Source}

	require.Equal(t, "1.4.0", c.Latest(t.Context()))
	first := f.Fetches.Load()
	require.NotZero(t, first)

	clk.Advance(23 * time.Hour)
	require.Equal(t, "1.4.0", c.Latest(t.Context()))
	require.Equal(t, first, f.Fetches.Load(), "the remembered answer is used")

	clk.Advance(2 * time.Hour)
	require.Equal(t, "1.4.0", c.Latest(t.Context()))
	require.Greater(t, f.Fetches.Load(), first)
}

func TestCheckerRemembersAFailedLook(t *testing.T) {
	f := newReleases(t, "1.4.0")
	f.Close()
	rt := newRuntime(t)
	clk := clock.NewTestClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	require.NoError(t, rt.SetClock(clk))
	var tries atomic.Int64
	f.Source.HTTP = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		tries.Add(1)
		return nil, fmt.Errorf("offline")
	})}
	c := &update.Checker{RT: rt, Source: f.Source}

	require.Empty(t, c.Latest(t.Context()))
	require.Empty(t, c.Latest(t.Context()))
	require.Equal(t, int64(1), tries.Load(), "an offline machine is not asked again until tomorrow")
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
