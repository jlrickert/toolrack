package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/relay"
	"github.com/jlrickert/toolrack/internal/relayclient"
	"github.com/jlrickert/toolrack/internal/shape"
)

// A project can have MCP servers of its own: programs that make sense only
// in that directory, with its files and its environment. The project's
// file lists them, and `toolrack mcp` forwards them while it serves an
// agent there, the way `toolrack relay` forwards a machine's. Their tools
// are offered only to an agent that works in the project, with the modes
// the file gives.
//
// The file is followed as written, with no approval: it is the person's
// own, or came with a repository they chose to work in. It can reach the
// project's own servers and nothing else of the person's. The servers a
// .mcp.json lists are another matter: that file is written for another
// program, so it is forwarded only after `toolrack trust`.

// projectServer is one server in a project file: what the relay's file
// says of a server, and the modes of its tools.
type projectServer struct {
	relayclient.Server `yaml:",inline"`
	toolModes          `yaml:",inline"`
}

// toolModes is the mode of a server's tools: Mode for every tool, draft
// when it is left out, and Modes for a tool by its exact name.
type toolModes struct {
	Mode  string              `yaml:"mode"`
	Modes map[string]toolMode `yaml:"modes"`
}

// toolMode is one tool's mode as a file writes it: off, direct or draft,
// or a rule, which makes the tool custom.
type toolMode struct {
	Mode, Rule string
}

func (m *toolMode) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		m.Mode = strings.TrimSpace(node.Value)
		return nil
	case yaml.MappingNode:
		if len(node.Content) == 2 && node.Content[0].Value == "rule" && node.Content[1].Kind == yaml.ScalarNode {
			m.Mode, m.Rule = relay.ModeCustom, strings.TrimSpace(node.Content[1].Value)
			return nil
		}
	}
	return fmt.Errorf("line %d: a tool's mode is off, direct or draft, or {rule: ...}", node.Line)
}

// mcpJSONChoice is what a project file says of the servers in the
// project's .mcp.json: the mode of their tools, and which of them to
// forward. With no servers named, every one is forwarded.
type mcpJSONChoice struct {
	Mode    string               `yaml:"mode"`
	Servers map[string]toolModes `yaml:"servers"`
}

// forwards reports whether the file lists anything to forward.
func (p *project) forwards() bool {
	return p != nil && (len(p.Servers) > 0 || p.MCPJSON != nil)
}

func checkModes(where string, m toolModes) error {
	switch m.Mode {
	case "", relay.ModeOff, relay.ModeDirect, relay.ModeDraft:
	default:
		return fmt.Errorf("%s: mode is off, direct or draft; a rule goes with one tool, under modes", where)
	}
	if len(m.Modes) > relay.MaxDeclaredTools {
		return fmt.Errorf("%s: modes names more than %d tools", where, relay.MaxDeclaredTools)
	}
	for tool, tm := range m.Modes {
		switch {
		case tool == "" || len(tool) > relay.MaxToolLen:
			return fmt.Errorf("%s: %q is not a tool's name", where, tool)
		case tm.Mode == relay.ModeCustom && (tm.Rule == "" || utf8.RuneCountInString(tm.Rule) > relay.MaxRuleLen):
			return fmt.Errorf("%s: the rule of %s is empty, or longer than %d characters", where, tool, relay.MaxRuleLen)
		case tm.Mode != relay.ModeOff && tm.Mode != relay.ModeDirect && tm.Mode != relay.ModeDraft && tm.Mode != relay.ModeCustom:
			return fmt.Errorf("%s: the mode of %s is off, direct or draft, or {rule: ...}", where, tool)
		}
	}
	return nil
}

// check reports whether the file's servers are ones that can be forwarded.
// Whether a rule can be used is found out when it is declared.
func (p *project) check() error {
	if len(p.Servers) > relay.MaxProjectServers {
		return fmt.Errorf("%d servers: a project forwards at most %d", len(p.Servers), relay.MaxProjectServers)
	}
	cfg := relayclient.Config{Servers: map[string]relayclient.Server{}}
	for name, s := range p.Servers {
		cfg.Servers[name] = s.Server
		if err := checkModes("server "+name, s.toolModes); err != nil {
			return err
		}
		if err := keepsToken(s.Server); err != nil {
			return fmt.Errorf("server %s: %w", name, err)
		}
	}
	if err := cfg.Check(); err != nil {
		return err
	}
	if p.MCPJSON != nil {
		if err := checkModes("mcp_json", toolModes{Mode: p.MCPJSON.Mode}); err != nil {
			return err
		}
		for name, m := range p.MCPJSON.Servers {
			if err := checkModes("mcp_json: server "+name, m); err != nil {
				return err
			}
		}
	}
	return nil
}

// keepsToken refuses a server that would be handed the CLI's own token.
func keepsToken(s relayclient.Server) error {
	names := append([]string{}, s.EnvFrom...)
	for _, name := range s.HeadersFromEnv {
		names = append(names, name)
	}
	if contains(names, EnvToken) {
		return fmt.Errorf("%s is toolrack's own, and is not passed to a server", EnvToken)
	}
	return nil
}

// projectKey names a project to the toolrack server: the directory's name,
// made a name, and a part of the hash of the machine and the directory, so
// that two directories of one name are two projects. label is the
// directory's name as it is.
func projectKey(host, dir string) (key, label string) {
	label = filepath.Base(dir)
	var b strings.Builder
	for _, r := range strings.ToLower(label) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	slug := b.String()
	if len(slug) > 16 {
		slug = slug[:16]
	}
	if slug = strings.Trim(slug, "-"); slug == "" {
		slug = "project"
	}
	sum := sha256.Sum256([]byte(host + "\x00" + dir))
	// The label is the server's to show, and is held to its bounds.
	label = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.ToValidUTF8(label, ""))
	if runes := []rune(label); len(runes) > relay.MaxLabelLen {
		label = string(runes[:relay.MaxLabelLen])
	}
	return slug + "-" + hex.EncodeToString(sum[:5]), label
}

// forwarded is what a project forwards, worked out from its files.
type forwarded struct {
	Key, Label string
	Config     relayclient.Config
	Modes      map[string]relayclient.Modes
	// Environ is added to the environment the servers are run from: the
	// values of the headers a .mcp.json gives.
	Environ []string
	// notes are things the person is to be told, once.
	notes []string
	// sum names all of it, to tell when it changes.
	sum string
}

// declared turns a file's modes into what the relay declares. A rule that
// cannot be used makes its tool draft, and is noted.
func declared(rules *shape.Rules, where string, m toolModes, fallback string, notes *[]string) relayclient.Modes {
	out := relayclient.Modes{Mode: m.Mode}
	if out.Mode == "" {
		out.Mode = fallback
	}
	if out.Mode == "" {
		out.Mode = relay.ModeDraft
	}
	names := make([]string, 0, len(m.Modes))
	for name := range m.Modes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		tm := m.Modes[name]
		if tm.Mode == relay.ModeCustom {
			if err := rules.Check(tm.Rule); err != nil {
				*notes = append(*notes, fmt.Sprintf("%s: the rule of %s cannot be used (%v). The tool is draft until the rule is fixed.", where, name, err))
				tm = toolMode{Mode: relay.ModeDraft}
			}
		}
		out.Tools = append(out.Tools, relay.DeclaredTool{Name: name, Mode: tm.Mode, Rule: tm.Rule})
	}
	return out
}

// forwardedBy works out what a project forwards: the servers its file
// lists, and those of its .mcp.json that the file takes in and the person
// trusted.
func (a *app) forwardedBy(p *project) forwarded {
	host, _ := os.Hostname()
	f := forwarded{Config: relayclient.Config{Servers: map[string]relayclient.Server{}}, Modes: map[string]relayclient.Modes{}}
	f.Key, f.Label = projectKey(host, p.Dir)
	rules := shape.New()
	for name, s := range p.Servers {
		server := s.Server
		// The file's own directory is where its commands are meant.
		switch {
		case server.Command == "":
		case server.Cwd == "":
			server.Cwd = p.Dir
		case !filepath.IsAbs(server.Cwd) && !strings.HasPrefix(server.Cwd, "~"):
			server.Cwd = filepath.Join(p.Dir, server.Cwd)
		}
		server.Cwd = a.onHost(server.Cwd)
		f.Config.Servers[name] = server
		f.Modes[name] = declared(rules, p.Path+": server "+name, s.toolModes, "", &f.notes)
	}
	if p.MCPJSON != nil {
		a.addMCPJSON(p, &f, rules)
	}
	for len(f.Config.Servers) > relay.MaxProjectServers {
		// Only a .mcp.json can take the list past the file's own bound.
		names := f.Config.Names()
		last := names[len(names)-1]
		delete(f.Config.Servers, last)
		delete(f.Modes, last)
		f.notes = append(f.notes, fmt.Sprintf("a project forwards at most %d servers: %s is left out", relay.MaxProjectServers, last))
	}
	all, _ := json.Marshal(struct {
		Key     string
		Config  relayclient.Config
		Modes   map[string]relayclient.Modes
		Environ []string
	}{f.Key, f.Config, f.Modes, f.Environ})
	sum := sha256.Sum256(all)
	f.sum = hex.EncodeToString(sum[:])
	return f
}

// onHost is a directory as the operating system knows it, which is where
// a command is started.
func (a *app) onHost(dir string) string {
	if dir == "" || strings.HasPrefix(dir, "~") {
		return dir
	}
	if host, err := a.rt.HostPath(dir); err == nil {
		return host
	}
	return dir
}

// forwarder runs the relay that forwards a project's servers, beside the
// bridge, and keeps it in step with the project's files.
type forwarder struct {
	a   *app
	ctx context.Context
	out io.Writer

	mu sync.Mutex
	// running names what is forwarded now and with which credential, and
	// stop ends it.
	running string
	stop    func()
	// said is the notes already written, so each is written once.
	said map[string]bool
	// offers is, by server, whether it forwards projects, once asked.
	offers map[string]bool
	// listed counts the listings the toolrack server was given: the tools
	// an agent is offered may have changed with each.
	listed atomic.Int64
}

func (a *app) newForwarder(ctx context.Context, out io.Writer) *forwarder {
	return &forwarder{a: a, ctx: ctx, out: out, said: map[string]bool{}, offers: map[string]bool{}}
}

func (f *forwarder) say(text string) {
	if !f.said[text] {
		f.said[text] = true
		_, _ = fmt.Fprintln(f.out, "toolrack: "+text)
	}
}

// follow brings what is forwarded in step with the project p, for the
// agent c serves, and returns the project's key to serve the agent with,
// and a number that changes when the agent's tools may have. A nil p, or
// one that lists no servers, forwards nothing and has no key.
//
// It is asked for every message, so it does nothing when nothing changed.
// Nothing here stops the agent's own rack from being served: what cannot
// be forwarded is said on standard error, once.
func (f *forwarder) follow(ctx context.Context, c *api.Client, p *project) (key string, changed int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !p.forwards() {
		f.end()
		return "", 0
	}
	offers, asked := f.offers[c.Server]
	if !asked {
		err := c.Require(ctx, api.CapProjects)
		if err != nil && ctx.Err() != nil {
			return "", 0
		}
		offers = err == nil
		f.offers[c.Server] = offers
		if !offers {
			f.say(fmt.Sprintf("%s lists servers to forward, and the server at %s does not take a project's servers. They are not forwarded.", p.Path, c.Server))
		}
	}
	if !offers {
		f.end()
		return "", 0
	}
	plan := f.a.forwardedBy(p)
	for _, note := range plan.notes {
		f.say(note)
	}
	// A command that holds no credential forwards nothing itself. Its
	// agent is still served what another forwards for the project.
	if c.Credential == "" || len(plan.Config.Servers) == 0 {
		f.end()
		return plan.Key, f.listed.Load()
	}
	credential := sha256.Sum256([]byte(c.Credential))
	running := plan.sum + "\x00" + c.Server + "\x00" + hex.EncodeToString(credential[:])
	if running == f.running {
		return plan.Key, f.listed.Load()
	}
	f.end()

	home, _ := f.a.rt.GetHome()
	opts := relayclient.Options{
		Server: c.Server, Credential: c.Credential, UserAgent: f.a.userAgent(), Version: f.a.version,
		Name: plan.Key, Config: plan.Config, Modes: plan.Modes,
		Project: &relay.Project{Key: plan.Key, Label: plan.Label},
		Environ: append(f.a.rt.Environ(), plan.Environ...), Home: home,
		// Standard output is the agent's: everything said goes to standard
		// error, and only what a person has to act on.
		Logger:         slog.New(slog.NewTextHandler(f.out, &slog.HandlerOptions{Level: slog.LevelWarn})),
		Times:          f.a.opts.ForwardTimes,
		StartOnConnect: true,
		OnListed:       func(string) { f.listed.Add(1) },
	}
	run, cancel := context.WithCancel(f.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := relayclient.New(opts).Run(run)
		if err != nil && run.Err() == nil {
			_, _ = fmt.Fprintf(f.out, "toolrack: this project's servers are no longer forwarded: %v\n", err)
		}
	}()
	f.running = running
	f.stop = func() {
		cancel()
		<-done
	}
	return plan.Key, f.listed.Load()
}

// end stops what is forwarded. f.mu is held.
func (f *forwarder) end() {
	if f.stop != nil {
		f.stop()
		f.stop, f.running = nil, ""
	}
}

// close stops what is forwarded, for good.
func (f *forwarder) close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.end()
}

// projectHere returns the project file that applies in the working
// directory, or nil. A file that cannot be read forwards nothing, and why
// is the caller's to say.
func (a *app) projectHere() (*project, error) {
	wd, err := a.workingDir()
	if err != nil {
		return nil, err
	}
	return a.findProject(wd)
}

// errNoProject is said by a command that needs a project file and found
// none.
var errNoProject = errors.New("there is no " + ProjectFile + " here or above")
