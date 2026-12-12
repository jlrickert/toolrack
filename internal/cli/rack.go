package cli

import (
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

	"go.yaml.in/yaml/v3"

	"github.com/jlrickert/toolrack/internal/api"
)

// Which rack `toolrack mcp` serves is decided where the harness runs: in a
// flag, the environment, the person's own config file, or the project's
// file, which `toolrack use` writes. An agent's messages never choose it.
// The project's file does, and whoever can write in the project can write
// that file.

const (
	// EnvRack names the rack `toolrack mcp` serves.
	EnvRack = "TOOLRACK_RACK"
	// ProjectFile is the file a project names its rack in. It is found in
	// the working directory or the nearest directory above it.
	ProjectFile = ".toolrack.yaml"
)

// Where a rack came from, most binding first. Each is worded to follow the
// rack in brackets.
const (
	rackFromFlag    = "from --rack"
	rackFromEnv     = "from " + EnvRack
	rackFromConfig  = "from the config file"
	rackFromDefault = "the server's choice: the rack a token was made for, or your default"
)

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
}

// resolveRack returns the rack `toolrack mcp` asks the server for. It is
// the only place that decides. First match wins: the flag, the environment,
// a directory in the person's config file, the project file, the person's
// config file, and then nothing, which leaves the choice to the server.
//
// What the person says for themselves is above the project file, so a
// person can always overrule a repository. A project file that cannot be
// read as one is an error and never a fall to the next source: quietly
// serving a different set of tools is worse than serving none.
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
	if dir, r := a.directoryRack(cfg, wd); r != "" {
		source := rackFromDirectory(dir)
		return chosen{Rack: r, Source: source}, checkRack(r, source)
	}
	project, err := a.findProject(wd)
	if err != nil {
		return chosen{}, err
	}
	// A project file may list servers and name no rack.
	if project != nil && project.Rack != "" {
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
	// Path is the file, and Rack the rack it names, or empty when it
	// names none and only lists servers.
	Path, Rack string
	// Dir is the directory the file is in: the project.
	Dir string
	// Servers are the project's own MCP servers to forward, and MCPJSON
	// what the file says of the servers in the project's .mcp.json, or nil.
	Servers map[string]projectServer
	MCPJSON *mcpJSONChoice
	// sum is the SHA-256 of the file as it was read.
	sum string
}

// findProject returns the project file of the working directory: the one
// in it or in the nearest directory above it. Nil means there is none.
//
// The file names a rack, and may list MCP servers of the project's own for
// `toolrack mcp` to forward. It can never name a toolrack server or carry
// a credential: a repository must not be able to send a person's agent
// somewhere else.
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
		Rack    string                   `yaml:"rack"`
		Servers map[string]projectServer `yaml:"servers"`
		MCPJSON *mcpJSONChoice           `yaml:"mcp_json"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&file); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read %s: %w. A project file holds rack:, servers: and mcp_json:, and nothing else; it cannot name a toolrack server", path, err)
	}
	p := &project{Path: path, Dir: filepath.Dir(path), Rack: strings.TrimSpace(file.Rack), Servers: file.Servers, MCPJSON: file.MCPJSON}
	if p.Rack == "" && !p.forwards() {
		return nil, fmt.Errorf("read %s: it names no rack", path)
	}
	if p.Rack != "" {
		if err := checkRack(p.Rack, "in "+path); err != nil {
			return nil, err
		}
	}
	if err := p.check(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	sum := sha256.Sum256(data)
	p.sum = hex.EncodeToString(sum[:])
	return p, nil
}
