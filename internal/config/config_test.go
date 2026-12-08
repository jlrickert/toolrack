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
