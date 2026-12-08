// Package config loads toolrackd's configuration from the environment.
//
// Every setting is a TOOLRACK_* environment variable. When secrets arrive they
// are read from *_FILE paths first, and the variable is removed from the
// process environment after it is read.
package config

import "github.com/jlrickert/cli-toolkit/toolkit"

// DefaultListen is the address toolrackd binds when none is configured. It is
// loopback: toolrackd speaks plain HTTP and expects a reverse proxy to
// terminate TLS.
const DefaultListen = "127.0.0.1:8080"

// Config is toolrackd's runtime configuration.
type Config struct {
	// Listen is the host:port the HTTP server binds.
	Listen string
}

// Load reads the configuration from rt's environment.
func Load(rt *toolkit.Runtime) (*Config, error) {
	return &Config{
		Listen: getDefault(rt, "TOOLRACK_LISTEN", DefaultListen),
	}, nil
}

func getDefault(rt *toolkit.Runtime, key, def string) string {
	if v := rt.Get(key); v != "" {
		return v
	}
	return def
}
