package cli

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/relay"
	"github.com/jlrickert/toolrack/internal/relayclient"
	"github.com/jlrickert/toolrack/internal/shape"
)

// A project's .mcp.json lists MCP servers for a harness to start. The
// project's file can take them in, so that they are forwarded as its own
// servers are. That file was written for another program and may have come
// with a repository, so toolrack runs nothing it names until its person
// has read it and said so, with `toolrack trust`, and not again once it
// changes.
//
// This is a check against a file that arrived, and no confinement: a
// program that runs as the person can write the record itself.

const (
	// MCPJSONFile is the file, in the project's directory.
	MCPJSONFile = ".mcp.json"
	// trustFile is where the CLI keeps what was trusted, in its state
	// directory.
	trustFile = "trust.json"
	// maxMCPJSONBytes bounds the file.
	maxMCPJSONBytes = 1 << 20
)

// trusted is what the CLI keeps of the files a person trusted: each file's
// path and the SHA-256 of the content that was read.
type trusted struct {
	Files map[string]string `json:"files"`
}

func (a *app) loadTrust() (trusted, error) {
	var t trusted
	// A record this CLI cannot read trusts nothing.
	if ok, err := a.readState(trustFile, &t); err != nil || !ok || t.Files == nil {
		return trusted{Files: map[string]string{}}, err
	}
	return t, nil
}

// mcpEntry is one server of a .mcp.json.
type mcpEntry struct {
	Type    string            `json:"type"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

// mcpJSON is a .mcp.json as read.
type mcpJSON struct {
	Path string
	// Sum is the SHA-256 of the content.
	Sum     string
	Servers map[string]mcpEntry
}

// readMCPJSON reads the .mcp.json of a project's directory. It reports
// false when there is none.
func (a *app) readMCPJSON(dir string) (mcpJSON, bool, error) {
	m := mcpJSON{Path: filepath.Join(dir, MCPJSONFile)}
	data, err := a.rt.ReadFile(m.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return m, false, nil
	}
	if err != nil {
		return m, false, fmt.Errorf("read %s: %w", m.Path, err)
	}
	if len(data) > maxMCPJSONBytes {
		return m, false, fmt.Errorf("read %s: the file is too large", m.Path)
	}
	var file struct {
		Servers map[string]mcpEntry `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return m, false, fmt.Errorf("read %s: %w", m.Path, err)
	}
	sum := sha256.Sum256(data)
	m.Sum, m.Servers = hex.EncodeToString(sum[:]), file.Servers
	return m, true, nil
}

// reference is ${NAME} or ${NAME:-default} in a .mcp.json.
var reference = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(:-([^}]*))?\}`)

// expand replaces the references in s from the environment get reads. The
// CLI's own token is never among them.
func expand(s string, get func(string) string) string {
	return reference.ReplaceAllStringFunc(s, func(ref string) string {
		m := reference.FindStringSubmatch(ref)
		value := ""
		if m[1] != EnvToken {
			value = get(m[1])
		}
		if value == "" {
			value = m[3]
		}
		return value
	})
}

// serverName makes a .mcp.json server's name one a relay can offer, or
// reports false.
func serverName(name string) (string, bool) {
	out := strings.Trim(strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		}
		return '-'
	}, name), "-")
	for strings.Contains(out, "--") {
		out = strings.ReplaceAll(out, "--", "-")
	}
	return out, relay.ValidName(out)
}

// asServer turns one entry into a server the relay runs, and the variables
// its headers are kept in. It reports why an entry cannot be forwarded.
func (e mcpEntry) asServer(dir string, n int, get func(string) string) (relayclient.Server, []string, error) {
	var s relayclient.Server
	switch e.Type {
	case "", "stdio":
		if e.Command == "" {
			return s, nil, errors.New("it names no command")
		}
		if base := path.Base(filepath.ToSlash(e.Command)); base == "toolrack" {
			return s, nil, errors.New("it is toolrack itself")
		}
		s.Command, s.Cwd = expand(e.Command, get), dir
		for _, arg := range e.Args {
			s.Args = append(s.Args, expand(arg, get))
		}
		if len(e.Env) > 0 {
			s.Env = map[string]string{}
			for name, value := range e.Env {
				if name == EnvToken {
					continue
				}
				s.Env[name] = expand(value, get)
			}
		}
		return s, nil, nil
	case "http", "streamable-http":
		s.URL = expand(e.URL, get)
		var environ []string
		names := make([]string, 0, len(e.Headers))
		for name := range e.Headers {
			names = append(names, name)
		}
		sort.Strings(names)
		for i, name := range names {
			// The relay reads a header's value from a variable. These are
			// its own, and no server it starts is given them.
			variable := "TOOLRACK_FORWARD_" + strconv.Itoa(n) + "_" + strconv.Itoa(i)
			if s.HeadersFromEnv == nil {
				s.HeadersFromEnv = map[string]string{}
			}
			s.HeadersFromEnv[name] = variable
			environ = append(environ, variable+"="+expand(e.Headers[name], get))
		}
		return s, environ, nil
	}
	return s, nil, fmt.Errorf("its type, %q, is not one toolrack forwards", e.Type)
}

// addMCPJSON adds to f the servers of the project's .mcp.json that its
// file takes in, when the person trusted the .mcp.json as it is now.
func (a *app) addMCPJSON(p *project, f *forwarded, rules *shape.Rules) {
	m, found, err := a.readMCPJSON(p.Dir)
	switch {
	case err != nil:
		f.notes = append(f.notes, err.Error()+". Its servers are not forwarded.")
		return
	case !found:
		f.notes = append(f.notes, fmt.Sprintf("%s takes in the servers of %s, and there is no such file.", p.Path, m.Path))
		return
	}
	t, err := a.loadTrust()
	if err != nil {
		f.notes = append(f.notes, "what you trusted could not be read: "+err.Error())
		return
	}
	switch sum, ok := t.Files[m.Path]; {
	case !ok:
		f.notes = append(f.notes, fmt.Sprintf("%s is not trusted, so its servers are not forwarded. Read it, then run `toolrack trust` in that project.", m.Path))
		return
	case sum != m.Sum:
		f.notes = append(f.notes, fmt.Sprintf("%s has changed since you trusted it, so its servers are not forwarded. Read it, then run `toolrack trust` in that project.", m.Path))
		return
	}
	names := make([]string, 0, len(m.Servers))
	for name := range m.Servers {
		names = append(names, name)
	}
	sort.Strings(names)
	for i, written := range names {
		modes, chosen := p.MCPJSON.Servers[written]
		if len(p.MCPJSON.Servers) > 0 && !chosen {
			continue
		}
		name, ok := serverName(written)
		where := m.Path + ": server " + written
		switch {
		case !ok:
			f.notes = append(f.notes, where+": its name cannot be made a server's name. It is not forwarded.")
			continue
		case f.Config.Servers[name].Command != "" || f.Config.Servers[name].URL != "":
			f.notes = append(f.notes, fmt.Sprintf("%s: %s lists a server of that name, which is the one forwarded.", where, p.Path))
			continue
		}
		server, environ, err := m.Servers[written].asServer(a.onHost(p.Dir), i, a.rt.Get)
		if err == nil {
			err = (relayclient.Config{Servers: map[string]relayclient.Server{name: server}}).Check()
		}
		if err != nil {
			// The entry that starts toolrack is in most such files.
			if err.Error() != "it is toolrack itself" {
				f.notes = append(f.notes, fmt.Sprintf("%s: %v. It is not forwarded.", where, err))
			}
			continue
		}
		f.Config.Servers[name] = server
		f.Environ = append(f.Environ, environ...)
		f.Modes[name] = declared(rules, p.Path+": mcp_json: server "+written, modes, p.MCPJSON.Mode, &f.notes)
	}
}

func (a *app) trustCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "trust",
		Short: "Let this project's .mcp.json be forwarded",
		Long: `Let this project's .mcp.json be forwarded.

A project's ` + ProjectFile + ` can take in the MCP servers its ` + MCPJSONFile + `
lists, with mcp_json:, so that "toolrack mcp" forwards them to your agents
in that project. A ` + MCPJSONFile + ` names programs to run, and may have come
with a repository. So toolrack runs nothing it names until you have read it
and run this, and not again once the file changes: after a pull or an
agent's edit, its servers are no longer forwarded until you run this again.

It shows what the file would run and asks. Run it yourself, at a terminal.

What it records is kept on this machine, in toolrack's state directory. It
is a check against a file that arrived, and it does not confine a program
that already runs as you.`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{terminalAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := a.projectHere()
			if err != nil {
				return err
			}
			if p == nil {
				return errNoProject
			}
			m, found, err := a.readMCPJSON(p.Dir)
			if err != nil {
				return err
			}
			if !found {
				return fmt.Errorf("there is no %s", m.Path)
			}
			t, err := a.loadTrust()
			if err != nil {
				return err
			}
			out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
			if t.Files[m.Path] == m.Sum {
				_, err = fmt.Fprintf(out, "%s is already trusted as it is.\n", m.Path)
				return err
			}
			_, _ = fmt.Fprintf(errOut, "%s names these servers:\n\n", m.Path)
			names := make([]string, 0, len(m.Servers))
			for name := range m.Servers {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				e := m.Servers[name]
				what := strconv.Quote(strings.Join(append([]string{e.Command}, e.Args...), " "))
				if e.Command == "" {
					what = strconv.Quote(e.URL)
				}
				// The file's own text, shown quoted and on one line.
				_, _ = fmt.Fprintf(errOut, "  %s: %s\n", strconv.Quote(name), what)
			}
			if p.MCPJSON == nil {
				_, _ = fmt.Fprintf(errOut, "\n%s does not take them in yet: it has no mcp_json:.\n", p.Path)
			}
			_, _ = fmt.Fprint(errOut, "\ntoolrack runs the commands of the servers it forwards, as you, in this project.\nTrust this file as it is now? [y/N] ")
			answer, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
			if said := strings.ToLower(strings.TrimSpace(answer)); said != "y" && said != "yes" {
				return errors.New("not trusted")
			}
			t.Files[m.Path] = m.Sum
			if err := a.writeState(trustFile, t); err != nil {
				return err
			}
			_, err = fmt.Fprintf(out, "Trusted. An agent already running in this project follows within a few seconds.\n")
			return err
		},
	}
}
