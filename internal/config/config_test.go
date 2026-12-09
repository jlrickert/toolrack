package config_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"

	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/config"
)

// Made-up connection strings for a host that does not exist.
const (
	testURL  = "postgres://app:app-password@db.example.internal/toolrack"     //nolint:gosec // example value, not a credential
	ownerURL = "postgres://owner:owner-password@db.example.internal/toolrack" //nolint:gosec // example value, not a credential
)

func newRuntime(t *testing.T) *toolkit.Runtime {
	t.Helper()
	rt, err := toolkit.NewTestRuntime(t.TempDir(), "/home/tester", "tester")
	require.NoError(t, err)
	return rt
}

func TestLoadDefaultsAndOverride(t *testing.T) {
	rt := newRuntime(t)

	cfg, err := config.Load(rt)
	require.NoError(t, err)
	require.Equal(t, config.DefaultListen, cfg.Listen)
	require.True(t, cfg.DatabaseURL.Empty())
	require.True(t, cfg.MigrateDatabaseURL.Empty())

	require.NoError(t, rt.Set("TOOLRACK_LISTEN", "127.0.0.1:9999"))
	cfg, err = config.Load(rt)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1:9999", cfg.Listen)
}

func TestDatabaseURLFromEnvIsUnset(t *testing.T) {
	rt := newRuntime(t)
	require.NoError(t, rt.Set(config.EnvDatabaseURL, testURL))

	cfg, err := config.Load(rt)
	require.NoError(t, err)
	require.Equal(t, testURL, cfg.DatabaseURL.Reveal())
	require.Empty(t, rt.Get(config.EnvDatabaseURL), "the variable is removed once read")
}

func TestMigrateURLFallsBackToDatabaseURL(t *testing.T) {
	rt := newRuntime(t)
	require.NoError(t, rt.Set(config.EnvDatabaseURL, testURL))
	cfg, err := config.Load(rt)
	require.NoError(t, err)
	require.Equal(t, testURL, cfg.MigrateDatabaseURL.Reveal())

	require.NoError(t, rt.Set(config.EnvDatabaseURL, testURL))
	require.NoError(t, rt.Set(config.EnvMigrateDatabaseURL, ownerURL))
	cfg, err = config.Load(rt)
	require.NoError(t, err)
	require.Equal(t, testURL, cfg.DatabaseURL.Reveal())
	require.Equal(t, ownerURL, cfg.MigrateDatabaseURL.Reveal())
}

func TestDatabaseURLFromFile(t *testing.T) {
	rt := newRuntime(t)
	require.NoError(t, rt.WriteFile("db-url", []byte(testURL+"\n"), 0o600))
	require.NoError(t, rt.Set(config.EnvDatabaseURL+"_FILE", "db-url"))

	cfg, err := config.Load(rt)
	require.NoError(t, err)
	require.Equal(t, testURL, cfg.DatabaseURL.Reveal(), "surrounding whitespace is trimmed")
	require.Empty(t, rt.Get(config.EnvDatabaseURL+"_FILE"))
}

func TestDatabaseURLBothFormsIsAnError(t *testing.T) {
	rt := newRuntime(t)
	require.NoError(t, rt.WriteFile("db-url", []byte(testURL), 0o600))
	require.NoError(t, rt.Set(config.EnvDatabaseURL+"_FILE", "db-url"))
	require.NoError(t, rt.Set(config.EnvDatabaseURL, testURL))

	_, err := config.Load(rt)
	require.ErrorContains(t, err, "not both")
	require.NotContains(t, err.Error(), "app-password")
}

func TestDatabaseURLFileErrors(t *testing.T) {
	rt := newRuntime(t)
	require.NoError(t, rt.Set(config.EnvDatabaseURL+"_FILE", "missing"))
	_, err := config.Load(rt)
	require.ErrorContains(t, err, config.EnvDatabaseURL+"_FILE")

	require.NoError(t, rt.WriteFile("empty", []byte("\n"), 0o600))
	require.NoError(t, rt.Set(config.EnvDatabaseURL+"_FILE", "empty"))
	_, err = config.Load(rt)
	require.ErrorContains(t, err, "empty")
}

func TestLoadDatabaseReadsNothingElse(t *testing.T) {
	rt := newRuntime(t)
	require.NoError(t, rt.Set(config.EnvDatabaseURL, testURL))
	require.NoError(t, rt.Set(config.EnvBaseURL, "not an address"))

	db, err := config.LoadDatabase(rt)
	require.NoError(t, err)
	require.Equal(t, testURL, db.URL.Reveal())
	require.Equal(t, testURL, db.MigrateURL.Reveal(), "the migrate URL falls back to the runtime URL")
	require.Empty(t, rt.Get(config.EnvDatabaseURL), "the secret is removed from the environment")

	_, err = config.Load(rt)
	require.ErrorContains(t, err, config.EnvBaseURL)
}

func TestTrustedProxies(t *testing.T) {
	rt := newRuntime(t)
	cfg, err := config.Load(rt)
	require.NoError(t, err)
	require.Empty(t, cfg.TrustedProxies)

	require.NoError(t, rt.Set(config.EnvTrustedProxies, " 198.51.100.77/24, 192.0.2.7 ,, 2001:db8::/32"))
	cfg, err = config.Load(rt)
	require.NoError(t, err)
	got := make([]string, 0, len(cfg.TrustedProxies))
	for _, p := range cfg.TrustedProxies {
		got = append(got, p.String())
	}
	require.Equal(t, []string{"198.51.100.0/24", "192.0.2.7/32", "2001:db8::/32"}, got)

	require.NoError(t, rt.Set(config.EnvTrustedProxies, "198.51.100.0/24, proxy.example.internal"))
	_, err = config.Load(rt)
	require.ErrorContains(t, err, config.EnvTrustedProxies)
	require.ErrorContains(t, err, "proxy.example.internal")
}

func TestSecretNeverPrintsItsValue(t *testing.T) {
	s := config.NewSecret(testURL)
	cfg := &config.Config{DatabaseURL: s}

	var log bytes.Buffer
	slog.New(slog.NewJSONHandler(&log, nil)).Info("loaded", "url", s, "cfg", cfg)
	encoded, err := json.Marshal(map[string]any{"url": s})
	require.NoError(t, err)

	for _, out := range []string{
		s.String(),
		fmt.Sprint(s),
		fmt.Sprintf("%v %+v %#v %s %q", s, s, s, s, s),
		fmt.Sprintf("%v %+v %#v", cfg, cfg, *cfg),
		log.String(),
		string(encoded),
	} {
		require.NotContains(t, out, "app-password", out)
	}
}

func TestDevGalleryIsOffUnlessSetToOne(t *testing.T) {
	for value, want := range map[string]bool{"": false, "0": false, "true": false, " 1 ": true} {
		rt := newRuntime(t)
		require.NoError(t, rt.Set(config.EnvDevGallery, value))
		cfg, err := config.Load(rt)
		require.NoError(t, err)
		require.Equal(t, want, cfg.DevGallery, "%q", value)
	}
}

func TestUpstreamAllow(t *testing.T) {
	rt := newRuntime(t)
	cfg, err := config.Load(rt)
	require.NoError(t, err)
	require.Empty(t, cfg.UpstreamAllow, "no private address is reachable unless the operator says so")

	require.NoError(t, rt.Set(config.EnvUpstreamAllow, "127.0.0.1, 192.0.2.77/24"))
	cfg, err = config.Load(rt)
	require.NoError(t, err)
	got := make([]string, 0, len(cfg.UpstreamAllow))
	for _, p := range cfg.UpstreamAllow {
		got = append(got, p.String())
	}
	require.Equal(t, []string{"127.0.0.1/32", "192.0.2.0/24"}, got)

	// A name is not an address: what it resolves to can change.
	require.NoError(t, rt.Set(config.EnvUpstreamAllow, "db.example.internal"))
	_, err = config.Load(rt)
	require.ErrorContains(t, err, config.EnvUpstreamAllow)
}

func TestKeys(t *testing.T) {
	rt := newRuntime(t)
	keys, err := config.LoadKeys(rt)
	require.NoError(t, err)
	require.True(t, keys.Current.Empty())
	require.True(t, keys.Old.Empty())

	// The values here only have to be something; no key is parsed.
	require.NoError(t, rt.Set(config.EnvSecretKey, "the-current-one"))
	require.NoError(t, rt.Set(config.EnvSecretKeyOld, "the-one-before"))
	keys, err = config.LoadKeys(rt)
	require.NoError(t, err)
	require.Equal(t, "the-current-one", keys.Current.Reveal())
	require.Equal(t, "the-one-before", keys.Old.Reveal())
	require.Empty(t, rt.Get(config.EnvSecretKey), "a secret does not stay in the environment")
	require.Empty(t, rt.Get(config.EnvSecretKeyOld))

	// The old key only opens. Alone, it would leave nothing to seal with.
	require.NoError(t, rt.Set(config.EnvSecretKeyOld, "the-one-before"))
	_, err = config.LoadKeys(rt)
	require.ErrorContains(t, err, config.EnvSecretKey)
	require.NotContains(t, err.Error(), "the-one-before")
}
