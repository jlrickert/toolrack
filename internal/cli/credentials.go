package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"

	"github.com/jlrickert/cli-toolkit/toolkit"

	"github.com/jlrickert/toolrack/internal/boot"
)

// EnvToken names an access token that overrides the saved sign-in. It is
// how a script, or an agent running `toolrack mcp`, is given a credential.
const EnvToken = "TOOLRACK_TOKEN" //nolint:gosec // a variable's name, not a credential

// credentials is what the CLI keeps between runs: the saved sign-in for
// each server, keyed by address, and the server last signed in to, which is
// the one a command talks to when nothing else names one.
type credentials struct {
	Server  string                `json:"server,omitempty"`
	Servers map[string]credential `json:"servers"`
}

type credential struct {
	Secret   string `json:"secret"`
	Username string `json:"username"`
}

// credentialsFile holds the saved sign-ins.
const credentialsFile = "credentials.json"

// statePath is where the CLI keeps a file of its own between runs: under
// the user's state directory, readable only by them.
func (a *app) statePath(name string) (string, error) {
	state, err := toolkit.UserStatePath(a.rt.Env())
	if err != nil {
		return "", err
	}
	return filepath.Join(state, boot.VendorDir, "toolrack", name), nil
}

// readState fills v from one of those files. It reports false when the
// file is not there or cannot be read as v, and v is then not to be used.
func (a *app) readState(name string, v any) (bool, error) {
	path, err := a.statePath(name)
	if err != nil {
		return false, err
	}
	data, err := a.rt.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return json.Unmarshal(data, v) == nil, nil
}

// writeState replaces one of those files with v, whole or not at all.
func (a *app) writeState(name string, v any) error {
	path, err := a.statePath(name)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := a.rt.Mkdir(filepath.Dir(path), 0o700, true); err != nil {
		return err
	}
	return a.rt.AtomicWriteFile(path, append(data, '\n'), 0o600)
}

func (a *app) loadCredentials() (credentials, error) {
	var creds credentials
	// A file this CLI cannot read is treated as empty: signing in again
	// replaces it.
	if ok, err := a.readState(credentialsFile, &creds); err != nil || !ok || creds.Servers == nil {
		return credentials{Servers: map[string]credential{}}, err
	}
	// An address is kept in one form, whatever form an older file used.
	servers := make(map[string]credential, len(creds.Servers))
	for address, saved := range creds.Servers {
		servers[normalizeServer(address)] = saved
	}
	creds.Server, creds.Servers = normalizeServer(creds.Server), servers
	return creds, nil
}

func (a *app) saveCredentials(creds credentials) error {
	return a.writeState(credentialsFile, creds)
}

// token returns the access token for server: TOOLRACK_TOKEN when set, and
// the saved sign-in otherwise. It is "" when there is neither.
func (a *app) token(server string) string {
	if t := a.rt.Get(EnvToken); t != "" {
		return t
	}
	creds, err := a.loadCredentials()
	if err != nil {
		return ""
	}
	return creds.Servers[server].Secret
}
