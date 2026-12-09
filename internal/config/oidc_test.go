package config_test

import (
	"testing"

	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/config"
)

func load(t *testing.T, env map[string]string) (*config.Config, error) {
	t.Helper()
	rt, err := toolkit.NewTestRuntime(t.TempDir(), "/home/tester", "tester")
	require.NoError(t, err)
	for k, v := range env {
		require.NoError(t, rt.Set(k, v))
	}
	return config.Load(rt)
}

func TestOIDCIsOffByDefault(t *testing.T) {
	cfg, err := load(t, nil)
	require.NoError(t, err)
	require.False(t, cfg.OIDC.Enabled())
}

func TestOIDCSettings(t *testing.T) {
	on := map[string]string{
		"TOOLRACK_BASE_URL":       "https://mcp.example.com/",
		"TOOLRACK_OIDC_ISSUER":    "https://id.example.com/realms/example/",
		"TOOLRACK_OIDC_CLIENT_ID": "toolrack",
	}
	cfg, err := load(t, on)
	require.NoError(t, err)
	require.True(t, cfg.OIDC.Enabled())
	require.Equal(t, "https://mcp.example.com", cfg.BaseURL)
	require.Equal(t, "https://id.example.com/realms/example", cfg.OIDC.Issuer)
	require.Equal(t, "Single sign-on", cfg.OIDC.Label)
	require.Equal(t, "roles", cfg.OIDC.RolesClaim)
	require.True(t, cfg.OIDC.ClientSecret.Empty(), "a public client has no secret")
	require.Empty(t, cfg.OIDC.AdminRole)

	with := func(extra map[string]string, without ...string) map[string]string {
		env := map[string]string{}
		for k, v := range on {
			env[k] = v
		}
		for k, v := range extra {
			env[k] = v
		}
		for _, k := range without {
			delete(env, k)
		}
		return env
	}

	cfg, err = load(t, with(map[string]string{
		"TOOLRACK_OIDC_CLIENT_SECRET": "s3cret-value",
		"TOOLRACK_OIDC_LABEL":         "Company sign-on",
		"TOOLRACK_OIDC_ROLES_CLAIM":   "realm_access.roles",
		"TOOLRACK_OIDC_ADMIN_ROLE":    "toolrack-admin",
		"TOOLRACK_OIDC_REQUIRED_ROLE": "toolrack",
	}))
	require.NoError(t, err)
	require.Equal(t, "s3cret-value", cfg.OIDC.ClientSecret.Reveal())
	require.Equal(t, "Company sign-on", cfg.OIDC.Label)
	require.Equal(t, "realm_access.roles", cfg.OIDC.RolesClaim)
	require.Equal(t, "toolrack-admin", cfg.OIDC.AdminRole)
	require.Equal(t, "toolrack", cfg.OIDC.RequiredRole)

	// Half a configuration is an error, not a quiet "off".
	_, err = load(t, with(nil, "TOOLRACK_OIDC_CLIENT_ID"))
	require.ErrorContains(t, err, "TOOLRACK_OIDC_CLIENT_ID")
	_, err = load(t, with(nil, "TOOLRACK_OIDC_ISSUER"))
	require.ErrorContains(t, err, "TOOLRACK_OIDC_ISSUER")
	_, err = load(t, with(nil, "TOOLRACK_BASE_URL"))
	require.ErrorContains(t, err, "TOOLRACK_BASE_URL")
	_, err = load(t, map[string]string{"TOOLRACK_OIDC_ADMIN_ROLE": "toolrack-admin"})
	require.ErrorContains(t, err, "TOOLRACK_OIDC_ISSUER")
	_, err = load(t, with(map[string]string{"TOOLRACK_OIDC_ISSUER": "id.example.com"}))
	require.ErrorContains(t, err, "http or https")

	// A secret in the error would be a leak.
	_, err = load(t, map[string]string{"TOOLRACK_OIDC_CLIENT_SECRET": "s3cret-value"})
	require.Error(t, err)
	require.NotContains(t, err.Error(), "s3cret-value")
}
