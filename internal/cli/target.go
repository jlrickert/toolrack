package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/jlrickert/cli-toolkit/toolkit"
	"go.yaml.in/yaml/v3"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/boot"
)

// ConfigFile is the name of the CLI's own file in boot.VendorDir under the
// configuration directory. The person writes it; the CLI only reads it.
const ConfigFile = "toolrack.yaml"

// maxConfigBytes bounds the CLI's file.
const maxConfigBytes = 1 << 16

// Where a server's address came from, most binding first. Each is worded
// to follow the address in brackets.
const (
	fromFlag       = "from --server"
	fromEnv        = "from " + EnvServer
	fromConfig     = "from the config file"
	fromRemembered = "remembered from the last sign-in"
	fromDefault    = "the default"
)

// userConfig is the CLI's file.
type userConfig struct {
	// Server is the toolrack server to talk to.
	Server string `yaml:"server"`
	// Rack is the rack `toolrack mcp` serves when nothing else says.
	Rack string `yaml:"rack"`
	// Directories gives a directory, and everything under it, a rack. The
	// deepest directory that holds the working directory wins.
	Directories map[string]string `yaml:"directories"`
}

// configPath is where the CLI's file is.
func (a *app) configPath() (string, error) {
	dir, err := toolkit.UserConfigPath(a.rt.Env())
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, boot.VendorDir, ConfigFile), nil
}

// loadConfig reads the CLI's file. A missing file is an empty one. A key
// it does not know is an error: a setting that is silently ignored is worse
// than one refused.
func (a *app) loadConfig() (userConfig, error) {
	var cfg userConfig
	path, err := a.configPath()
	if err != nil {
		return cfg, err
	}
	data, err := a.rt.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("read %s: %w", path, err)
	}
	if len(data) > maxConfigBytes {
		return cfg, fmt.Errorf("read %s: the file is too large", path)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return cfg, fmt.Errorf("read %s: %w", path, err)
	}
	return cfg, nil
}

// resolveServer returns the server every command talks to, and where its
// address came from. This is the only place that decides: the flag, then
// the environment, then the person's config file, then the server last
// signed in to, then the hosted service.
func (a *app) resolveServer() (server, source string, err error) {
	if a.server != "" {
		return normalizeServer(a.server), fromFlag, nil
	}
	if s := a.rt.Get(EnvServer); s != "" {
		return normalizeServer(s), fromEnv, nil
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return "", "", err
	}
	if cfg.Server != "" {
		return normalizeServer(cfg.Server), fromConfig, nil
	}
	creds, err := a.loadCredentials()
	if err != nil {
		return "", "", err
	}
	if creds.Server != "" {
		return normalizeServer(creds.Server), fromRemembered, nil
	}
	return api.DefaultServer, fromDefault, nil
}

// normalizeServer puts a server's address in the one form the CLI keeps:
// a scheme (https when none was written), a lower-case scheme and host, and
// no trailing slash. An address it cannot read is returned trimmed, for the
// request to refuse.
func normalizeServer(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return strings.TrimRight(s, "/")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	u.RawQuery, u.Fragment = "", ""
	return u.String()
}
