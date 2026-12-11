package cli

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/jlrickert/toolrack/internal/api"
)

// Which rack `toolrack mcp` serves is decided by the person, where the
// harness runs: in a flag, the environment, a pin made with `toolrack use`,
// their own config file, or a file in the project that the person has read
// and approved. An agent's messages never choose it.

const (
	// EnvRack names the rack `toolrack mcp` serves.
	EnvRack = "TOOLRACK_RACK"
	// ProjectFile is the file a project names its rack in. It is found in
	// the working directory or the nearest directory above it.
	ProjectFile = ".toolrack.yaml"
	// trustFile holds the project files a person has approved, beside the
	// saved sign-ins.
	trustFile = "trust.json"
)

// Where a rack came from, most binding first. Each is worded to follow the
// rack in brackets.
const (
	rackFromFlag    = "from --rack"
	rackFromEnv     = "from " + EnvRack
	rackFromConfig  = "from the config file"
	rackFromDefault = "the server's choice: the rack a token was made for, or your default"
)

func rackFromPin(dir string) string       { return "pinned with `toolrack use`, for " + dir }
func rackFromDirectory(dir string) string { return "from the config file, for " + dir }
func rackFromProject(path string) string  { return "from " + path }

// rackAddress is what can name a rack: @namespace/rack, or a rack's name
// alone for one of the person's own.
var rackAddress = regexp.MustCompile(`^(@[A-Za-z0-9._-]{1,64}/)?[a-z0-9]+(-[a-z0-9]+)*$`)

// checkRack reports whether rack can name one, with where it was written.
func checkRack(rack, where string) error {
	if len(rack) > 128 || !rackAddress.MatchString(rack) {
		return fmt.Errorf("%q, %s, cannot name a rack. A rack is written @namespace/rack, or as its name alone for one of your own", rack, where)
	}
	return nil
}

// chosen is the rack `toolrack mcp` asks the server for, and where it came
// from. An empty rack leaves the choice to the server.
type chosen struct {
	Rack, Source string
	// Token is the access token a pin was made with, when a pin decided.
	// `toolrack mcp` runs on it in place of the person's sign-in, so the
	// server gives the agent that rack and no other.
	Token string
	// PinnedAt is the directory the pin is for.
	PinnedAt string
}

// resolveRack returns the rack `toolrack mcp` asks the server for. It is
// the only place that decides. First match wins: the flag, the environment,
// a pin made with `toolrack use`, a directory in the person's config file,
// an approved project file, the person's config file, and then nothing,
// which leaves the choice to the server.
//
// What the person says for themselves is above the project file, so a
// person can always overrule a repository. A project file that was not
// approved, or has changed since, is an error and never a fall to the next
// source: quietly serving a different set of tools is worse than serving
// none.
func (a *app) resolveRack() (chosen, error) {
	if a.rack != "" {
		return chosen{Rack: a.rack, Source: rackFromFlag}, checkRack(a.rack, rackFromFlag)
	}
	if r := strings.TrimSpace(a.rt.Get(EnvRack)); r != "" {
		return chosen{Rack: r, Source: rackFromEnv}, checkRack(r, rackFromEnv)
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return chosen{}, err
	}
	wd, err := a.workingDir()
	if err != nil {
		return chosen{}, err
	}
	// A pin is a token, and a token in the environment is the credential
	// already: the two are not mixed.
	if a.rt.Get(EnvToken) == "" {
		dir, pinned, err := a.pinFor(wd)
		if err != nil {
			return chosen{}, err
		}
		if dir != "" {
			source := rackFromPin(dir)
			return chosen{Rack: pinned.Rack, Source: source, Token: pinned.Secret, PinnedAt: dir}, checkRack(pinned.Rack, source)
		}
	}
	if dir, r := a.directoryRack(cfg, wd); r != "" {
		source := rackFromDirectory(dir)
		return chosen{Rack: r, Source: source}, checkRack(r, source)
	}
	project, err := a.findProject(wd)
	if err != nil {
		return chosen{}, err
	}
	if project != nil {
		if err := a.approved(*project); err != nil {
			return chosen{}, err
		}
		return chosen{Rack: project.Rack, Source: rackFromProject(project.Path)}, nil
	}
	if cfg.Rack != "" {
		return chosen{Rack: cfg.Rack, Source: rackFromConfig}, checkRack(cfg.Rack, rackFromConfig)
	}
	return chosen{Source: rackFromDefault}, nil
}

// rackLine says which rack `toolrack mcp` would give an agent started in
// the working directory, and where that came from, for `toolrack whoami`.
func (a *app) rackLine(who api.Whoami) string {
	rack, err := a.resolveRack()
	switch {
	case err != nil:
		return "none: " + err.Error()
	case rack.Rack != "":
		return rack.Rack + " (" + rack.Source + ")"
	case who.Credential != nil && who.Credential.Rack != "":
		return who.Credential.Rack + " (the rack this token was made for)"
	}
	return "@" + who.Username + "/default (your default rack)"
}

// workingDir is the directory the command was started in, with symbolic
// links resolved, so that one directory has one name.
func (a *app) workingDir() (string, error) {
	wd, err := a.rt.Getwd()
	if err != nil {
		return "", fmt.Errorf("find the working directory: %w", err)
	}
	if resolved, err := a.rt.ResolvePath(wd, true); err == nil {
		wd = resolved
	}
	return filepath.Clean(wd), nil
}

// directoryRack returns the rack the person's config gives the working
// directory: the entry for it or for the nearest directory above it.
func (a *app) directoryRack(cfg userConfig, wd string) (dir, rack string) {
	for written, r := range cfg.Directories {
		d := a.expand(written)
		if d == "" || !within(wd, d) {
			continue
		}
		if len(d) > len(dir) {
			dir, rack = d, strings.TrimSpace(r)
		}
	}
	return dir, rack
}

// expand turns a directory as a person writes it into the form workingDir
// gives: absolute, without a leading ~, with symbolic links resolved. A
// path that is not absolute after that names nothing.
func (a *app) expand(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		home, err := a.rt.GetHome()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, strings.TrimPrefix(dir, "~"))
	}
	if !filepath.IsAbs(dir) {
		return ""
	}
	if resolved, err := a.rt.ResolvePath(dir, true); err == nil {
		dir = resolved
	}
	return filepath.Clean(dir)
}

// within reports whether path is dir or below it.
func within(path, dir string) bool {
	if path == dir {
		return true
	}
	if !strings.HasSuffix(dir, string(filepath.Separator)) {
		dir += string(filepath.Separator)
	}
	return strings.HasPrefix(path, dir)
}

// project is a project file as found.
type project struct {
	// Path is the file, and Rack the rack it names.
	Path, Rack string
	// Sum is the SHA-256 of the file's content, in hex.
	Sum string
}

// findProject returns the project file of the working directory: the one
// in it or in the nearest directory above it. Nil means there is none.
//
// The file holds rack: and nothing else. It can never name a server: a
// repository must not be able to send a person's agent somewhere else.
func (a *app) findProject(wd string) (*project, error) {
	for dir := wd; ; dir = filepath.Dir(dir) {
		path := filepath.Join(dir, ProjectFile)
		data, err := a.rt.ReadFile(path)
		switch {
		case err == nil:
			return readProject(path, data)
		case !errors.Is(err, fs.ErrNotExist):
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		if dir == filepath.Dir(dir) {
			return nil, nil
		}
	}
}

func readProject(path string, data []byte) (*project, error) {
	if len(data) > maxConfigBytes {
		return nil, fmt.Errorf("read %s: the file is too large", path)
	}
	var file struct {
		Rack string `yaml:"rack"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&file); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read %s: %w. A project file holds rack: and nothing else; it cannot name a server", path, err)
	}
	rack := strings.TrimSpace(file.Rack)
	if rack == "" {
		return nil, fmt.Errorf("read %s: it names no rack", path)
	}
	if err := checkRack(rack, "in "+path); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	return &project{Path: path, Rack: rack, Sum: hex.EncodeToString(sum[:])}, nil
}

// trusted is what the CLI keeps of the project files a person approved:
// each file's path and the SHA-256 of the content that was read.
type trusted struct {
	Files map[string]string `json:"files"`
}

func (a *app) loadTrust() (trusted, error) {
	var t trusted
	// A record this CLI cannot read approves nothing.
	if ok, err := a.readState(trustFile, &t); err != nil || !ok || t.Files == nil {
		return trusted{Files: map[string]string{}}, err
	}
	return t, nil
}

// approved reports whether a project file is the one its person approved.
// The error says which file, and what to run.
func (a *app) approved(p project) error {
	t, err := a.loadTrust()
	if err != nil {
		return err
	}
	switch sum, ok := t.Files[p.Path]; {
	case !ok:
		return fmt.Errorf("%s names the rack %s, and you have not approved it. Read it, then run `toolrack trust` in that project. Until then toolrack serves no tools there", p.Path, p.Rack)
	case sum != p.Sum:
		return fmt.Errorf("%s has changed since you approved it, and now names the rack %s. Read it, then run `toolrack trust` in that project. Until then toolrack serves no tools there", p.Path, p.Rack)
	}
	return nil
}

func (a *app) trustCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "trust",
		Short: "Approve the rack this project's file names",
		Long: `Approve the rack this project's file names.

A project can carry a file, ` + ProjectFile + `, that names the rack an agent
opened in it is given. The file is used only after you approve it here, and
only while its content stays what you approved: when it changes, by a pull or
by an agent's edit, "toolrack mcp" serves no tools in the project until you
run this again.

Run it yourself, at a terminal, after reading the file.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Approving is a person's decision, and the root command has
			// seen that one is at the terminal: a program that runs this
			// for them has decided nothing.
			wd, err := a.workingDir()
			if err != nil {
				return err
			}
			p, err := a.findProject(wd)
			if err != nil {
				return err
			}
			if p == nil {
				return fmt.Errorf("there is no %s in %s or above it", ProjectFile, wd)
			}
			errOut := cmd.ErrOrStderr()
			if a.approved(*p) == nil {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s is already approved. It names the rack %s.\n", p.Path, p.Rack)
				return err
			}
			_, _ = fmt.Fprintf(errOut, "%s\n\n  names the rack %s\n\nAn agent you open in this project is given that rack's tools.\nApprove? [y/N] ", p.Path, p.Rack)
			answer, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
			if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
				return errors.New("not approved")
			}
			t, err := a.loadTrust()
			if err != nil {
				return err
			}
			t.Files[p.Path] = p.Sum
			if err := a.saveTrust(t); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Approved. `toolrack mcp` in this project serves the rack %s.\n", p.Rack)
			return err
		},
	}
}

func (a *app) saveTrust(t trusted) error {
	return a.writeState(trustFile, t)
}
