package boot_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/boot"
)

func TestNewLoggerFormats(t *testing.T) {
	var buf bytes.Buffer
	boot.NewLogger(&buf, "json", "").Info("hello")
	require.Contains(t, buf.String(), `"level":"INFO"`)

	buf.Reset()
	boot.NewLogger(&buf, "", "").Info("hello")
	require.Contains(t, buf.String(), "level=INFO")
}

func TestNewLoggerLevel(t *testing.T) {
	var buf bytes.Buffer
	boot.NewLogger(&buf, "", "").Debug("quiet")
	require.Empty(t, buf.String())
	boot.NewLogger(&buf, "", "debug").Debug("loud")
	require.Contains(t, buf.String(), "loud")

	buf.Reset()
	warn := boot.NewLogger(&buf, "", "warn")
	warn.Info("routine")
	require.Empty(t, buf.String())
	warn.Warn("careful")
	require.Contains(t, buf.String(), "careful")

	buf.Reset()
	boot.NewLogger(&buf, "", "nonsense").Info("fallback")
	require.Contains(t, buf.String(), "fallback", "an unknown level means info")
}

func TestVersionCmd(t *testing.T) {
	var out bytes.Buffer
	cmd := boot.VersionCmd("toolrackd", "1.2.3")
	cmd.SetOut(&out)
	cmd.SetArgs(nil)
	require.NoError(t, cmd.Execute())
	require.Equal(t, "toolrackd 1.2.3\n", out.String())
}
