// Package relayclient is the relay: the part of the toolrack CLI a person
// runs on their own machine to offer the MCP servers there to their agents
// through a toolrack server.
//
// The relay reads a file that lists local servers, starts or reaches each
// one as an MCP client, and keeps one outgoing connection to the toolrack
// server. Over it the server may ask for a listed server's tools, or for one
// of those tools to be called. It cannot ask for anything else: what to run
// and where is in the file, and nothing in a message changes it.
package relayclient

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/jlrickert/toolrack/internal/relay"
)

// ConfigFile is the name of the relay's file in the CLI's configuration
// directory.
const ConfigFile = "toolrack-relay.yaml"

const (
	// defaultConcurrent is how many calls one server runs at once unless
	// the file says otherwise, and maxConcurrent the most it may say.
	defaultConcurrent = 4
	maxConcurrent     = 64
	// maxConfigBytes bounds the file.
	maxConfigBytes = 1 << 20
)

// Config is the relay's file.
type Config struct {
	// Name tells this relay from the person's others. Empty means the
	// machine's host name.
	Name string `yaml:"name"`
	// Servers are the local MCP servers to offer, by the name the toolrack
	// server will know each one by.
	Servers map[string]Server `yaml:"servers"`
}

// Server is one local MCP server: either a command the relay starts and
// speaks to over its standard input and output, or the address of one that
// is already running.
type Server struct {
	// Command and Args start the server. Cwd is the directory to start it
	// in; empty means the relay's own.
	Command string   `yaml:"command"`
	Args    []string `yaml:"args"`
	Cwd     string   `yaml:"cwd"`
	// Env gives the command variables by value, and EnvFrom names
	// variables of the relay's own environment to pass on. The command
	// gets these and a few ordinary ones (PATH, HOME, and the like), and
	// nothing else the relay was started with.
	Env     map[string]string `yaml:"env"`
	EnvFrom []string          `yaml:"env_from"`

	// URL is the address of a server that is already running, which speaks
	// MCP over streamable HTTP. HeadersFromEnv names, for each header to
	// send, the variable that holds its value.
	URL            string            `yaml:"url"`
	HeadersFromEnv map[string]string `yaml:"headers_from_env"`

	// Tools narrows which of the server's tools are offered.
	Tools Filter `yaml:"tools"`
	// MaxConcurrent is how many calls run at once. Zero means 4.
	MaxConcurrent int `yaml:"max_concurrent"`
}

// Filter narrows a server's tools by name. A pattern is a name, or a name
// with * for any run of characters. With Allow set, only a tool that
// matches one of its patterns is offered. A tool that matches a pattern in
// Deny never is.
type Filter struct {
	Allow []string `yaml:"allow"`
	Deny  []string `yaml:"deny"`
}

// Offers reports whether a tool of that name passes the filter.
func (f Filter) Offers(tool string) bool {
	matches := func(patterns []string) bool {
		for _, p := range patterns {
			if ok, _ := path.Match(p, tool); ok {
				return true
			}
		}
		return false
	}
	return !matches(f.Deny) && (len(f.Allow) == 0 || matches(f.Allow))
}

// concurrent returns how many calls the server runs at once.
func (s Server) concurrent() int {
	if s.MaxConcurrent == 0 {
		return defaultConcurrent
	}
	return s.MaxConcurrent
}

var variableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Parse reads and checks a relay's file. A key it does not know is an
// error: a setting that is silently ignored is worse than one refused.
func Parse(data []byte) (Config, error) {
	var c Config
	if len(data) > maxConfigBytes {
		return c, errors.New("the file is too large")
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return c, err
	}
	if c.Name != "" && !relay.ValidName(c.Name) {
		return c, fmt.Errorf("name %q: %s", c.Name, nameRule)
	}
	if len(c.Servers) == 0 {
		return c, errors.New("no servers: list at least one under servers")
	}
	return c, c.Check()
}

// Check reports whether the servers are ones a relay can run: what Parse
// checks of them, for a list that came from another file.
func (c Config) Check() error {
	if len(c.Servers) > relay.MaxServers {
		return fmt.Errorf("%d servers: a relay offers at most %d", len(c.Servers), relay.MaxServers)
	}
	for _, name := range c.Names() {
		if err := c.Servers[name].check(); err != nil {
			return fmt.Errorf("server %q: %w", name, err)
		}
		if !relay.ValidName(name) {
			return fmt.Errorf("server %q: %s", name, nameRule)
		}
	}
	return nil
}

const nameRule = "a name is lower-case letters and digits, in groups joined by single hyphens, at most 32 characters"

// Names returns the servers' names in order.
func (c Config) Names() []string {
	names := make([]string, 0, len(c.Servers))
	for name := range c.Servers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (s Server) check() error {
	switch {
	case s.Command == "" && s.URL == "":
		return errors.New("give either command or url")
	case s.Command != "" && s.URL != "":
		return errors.New("give either command or url, not both")
	case s.Command != "" && len(s.HeadersFromEnv) > 0:
		return errors.New("headers_from_env goes with url")
	case s.URL != "" && (len(s.Args) > 0 || s.Cwd != "" || len(s.Env) > 0 || len(s.EnvFrom) > 0):
		return errors.New("args, cwd, env and env_from go with command")
	case s.MaxConcurrent < 0 || s.MaxConcurrent > maxConcurrent:
		return fmt.Errorf("max_concurrent is between 1 and %d", maxConcurrent)
	}
	if s.URL != "" {
		u, err := url.Parse(s.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			return errors.New("url must be an http or https address, without a username or password")
		}
	}
	for name := range s.Env {
		if !variableName.MatchString(name) {
			return fmt.Errorf("env: %q is not a variable's name", name)
		}
	}
	for _, name := range s.EnvFrom {
		if !variableName.MatchString(name) {
			return fmt.Errorf("env_from: %q is not a variable's name", name)
		}
	}
	for header, name := range s.HeadersFromEnv {
		if header == "" || strings.ContainsAny(header, " :\r\n") || !variableName.MatchString(name) {
			return fmt.Errorf("headers_from_env: %q: %q is not a header and a variable's name", header, name)
		}
	}
	for _, p := range append(append([]string{}, s.Tools.Allow...), s.Tools.Deny...) {
		if _, err := path.Match(p, ""); err != nil || p == "" {
			return fmt.Errorf("tools: %q is not a pattern", p)
		}
	}
	return nil
}

// inherited are the variables every command gets from the relay's own
// environment: what a program needs to run at all, and nothing that is
// likely to be a secret.
var inherited = []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "TMP", "TEMP", "LANG", "TERM", "TZ"}

// environment returns what a command is started with: the inherited
// variables and those named in EnvFrom, as far as environ has them, then
// the values Env gives. environ is in the form os.Environ returns.
func (s Server) environment(environ []string) []string {
	have := make(map[string]string, len(environ))
	for _, kv := range environ {
		if name, value, ok := strings.Cut(kv, "="); ok {
			have[name] = value
		}
	}
	out := map[string]string{}
	for name, value := range have {
		if strings.HasPrefix(name, "LC_") {
			out[name] = value
		}
	}
	for _, name := range append(append([]string{}, inherited...), s.EnvFrom...) {
		if value, ok := have[name]; ok {
			out[name] = value
		}
	}
	for name, value := range s.Env {
		out[name] = value
	}
	names := make([]string, 0, len(out))
	for name := range out {
		names = append(names, name)
	}
	sort.Strings(names)
	env := make([]string, 0, len(names))
	for _, name := range names {
		env = append(env, name+"="+out[name])
	}
	return env
}

// directory returns the directory to start the command in, with a leading
// ~ replaced by home.
func (s Server) directory(home string) string {
	switch {
	case s.Cwd == "~":
		return home
	case strings.HasPrefix(s.Cwd, "~/"):
		return filepath.Join(home, s.Cwd[2:])
	}
	return s.Cwd
}

// Hostname turns a machine's host name into a relay's name: its first
// label, in lower case, with anything a name cannot hold made a hyphen.
// It is "relay" when nothing usable is left.
func Hostname(host string) string {
	host, _, _ = strings.Cut(strings.ToLower(host), ".")
	var b strings.Builder
	for _, r := range host {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	name := strings.Trim(b.String(), "-")
	if len(name) > relay.MaxNameLen {
		name = strings.Trim(name[:relay.MaxNameLen], "-")
	}
	if name == "" {
		return "relay"
	}
	return name
}

// Times the relay keeps. Tests shorten them.
type Times struct {
	// RestartMin and RestartMax bound the wait before a local server that
	// stopped is started again. The wait doubles each time, and starts over
	// once a server has stayed up for RestartMax.
	RestartMin, RestartMax time.Duration
	// RedialMin and RedialMax bound the wait before connecting to the
	// toolrack server again.
	RedialMin, RedialMax time.Duration
	// Call bounds one call to a local server.
	Call time.Duration
}

func (t Times) orDefault() Times {
	def := Times{RestartMin: time.Second, RestartMax: time.Minute, RedialMin: time.Second, RedialMax: 30 * time.Second, Call: 2 * time.Minute}
	if t.RestartMin <= 0 {
		t.RestartMin = def.RestartMin
	}
	if t.RestartMax <= 0 {
		t.RestartMax = def.RestartMax
	}
	if t.RedialMin <= 0 {
		t.RedialMin = def.RedialMin
	}
	if t.RedialMax <= 0 {
		t.RedialMax = def.RedialMax
	}
	if t.Call <= 0 {
		t.Call = def.Call
	}
	return t
}
