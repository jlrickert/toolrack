package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"

	"github.com/jlrickert/cli-toolkit/toolkit"
)

// EnvToken names an access token that overrides the saved sign-in. It is
// how a script, or an agent running `toolrack mcp`, is given a credential.
const EnvToken = "TOOLRACK_TOKEN" //nolint:gosec // a variable's name, not a credential

// credentials is the saved sign-in for each server, keyed by address.
type credentials struct {
	Servers map[string]credential `json:"servers"`
}

type credential struct {
	Token    string `json:"token"`
	Username string `json:"username"`
}

// credentialsPath is where sign-ins are saved: readable only by the user,
// under their state directory.
func (a *app) credentialsPath() (string, error) {
	state, err := toolkit.UserStatePath(a.rt.Env())
	if err != nil {
		return "", err
	}
	return filepath.Join(state, "toolrack", "credentials.json"), nil
}

func (a *app) loadCredentials() (credentials, error) {
	creds := credentials{Servers: map[string]credential{}}
	path, err := a.credentialsPath()
	if err != nil {
		return creds, err
	}
	data, err := a.rt.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return creds, nil
	}
	if err != nil {
		return creds, err
	}
	// A file this CLI cannot read is treated as empty: signing in again
	// replaces it.
	if json.Unmarshal(data, &creds) != nil || creds.Servers == nil {
		creds = credentials{Servers: map[string]credential{}}
	}
	return creds, nil
}

func (a *app) saveCredentials(creds credentials) error {
	path, err := a.credentialsPath()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return err
	}
	if err := a.rt.Mkdir(filepath.Dir(path), 0o700, true); err != nil {
		return err
	}
	return a.rt.AtomicWriteFile(path, append(data, '\n'), 0o600)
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
	return creds.Servers[server].Token
}
