package config_test

import (
	"testing"

	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/config"
)

func TestLoadDefaultsAndOverride(t *testing.T) {
	rt, err := toolkit.NewTestRuntime(t.TempDir(), "/home/tester", "tester")
	require.NoError(t, err)

	cfg, err := config.Load(rt)
	require.NoError(t, err)
	require.Equal(t, config.DefaultListen, cfg.Listen)

	require.NoError(t, rt.Set("TOOLRACK_LISTEN", "127.0.0.1:9999"))
	cfg, err = config.Load(rt)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1:9999", cfg.Listen)
}
