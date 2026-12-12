package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/api"
)

// JSON-RPC error codes the bridge answers with.
const (
	// codeInvalidRequest is JSON-RPC's own code for a message that cannot
	// be taken.
	codeInvalidRequest = -32600
	// codeServer is in the range JSON-RPC leaves to implementations.
	codeServer = -32000
)

// watchEvery is how often `toolrack mcp` looks whether the rack it is to
// serve has changed while its agent says nothing.
const watchEvery = 2 * time.Second

// listChanged tells an agent to ask for its tools again.
const listChanged = `{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}`

func (a *app) mcpCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Connect an agent to your tools over stdio",
		Long: `Connect an agent to your tools over stdio.

An agent that starts MCP servers as programs runs this command. It passes
each message to the toolrack server you are signed in to and returns the
answer, so the agent sees the tools you turned on there. Sign in first with
"toolrack login", or set ` + EnvToken + `.

The agent is given one rack at a time. The first of these that names one
decides: --rack, ` + EnvRack + `, a directories: entry in your config file,
this project's ` + ProjectFile + `, and rack: in your config file. When none
does, the server gives your default rack, or the rack an access token that
cannot manage was made for.

When you change which rack that is, with "toolrack use" or in a file, the
agent is told its tools changed and is given the new rack's, with no
restart. No message the agent sends changes it. An agent that can write
files where it runs can write ` + ProjectFile + `: to hold one to a rack,
give it an access token made for that rack, which the server serves no
other.`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{quietAnnotation: "true", unattendedAnnotation: "true"},
		RunE:        func(cmd *cobra.Command, _ []string) error { return a.runBridge(cmd) },
	}
	cmd.Flags().StringVar(&a.rack, "rack", "",
		"the rack to give the agent, as @namespace/rack or a rack of your own by name (overrides "+EnvRack+", the config file, and the project's "+ProjectFile+")")
	_ = cmd.RegisterFlagCompletionFunc("rack", a.completeRackFlag)
	return cmd
}

// runBridge is `toolrack mcp`.
func (a *app) runBridge(cmd *cobra.Command) error {
	ctx := cmd.Context()
	c, _, err := a.client()
	if err != nil {
		return err
	}
	if err := c.Require(ctx, api.CapGateway); err != nil {
		return err
	}
	// A project's own servers are forwarded beside the bridge, for as
	// long as it runs.
	forward := a.newForwarder(ctx, cmd.ErrOrStderr())
	defer forward.close()
	serve := a.serving(forward)
	// What stops an agent at its start stops the command, so the
	// harness shows why.
	if _, err := serve(ctx); err != nil {
		return err
	}
	every := a.opts.WatchInterval
	if every == 0 {
		every = watchEvery
	}
	return bridge(ctx, serve, cmd.InOrStdin(), cmd.OutOrStdout(), every)
}

// served is what one message is sent with: a client that holds the
// credential and names the rack, as they are now.
type served struct {
	c *api.Client
	// tools changes when the tools a project forwards may have.
	tools int64
}

// key names what an agent is being served, to tell when it changes.
func (s served) key() string {
	return s.c.Server + "\x00" + s.c.ServeRack + "\x00" + s.c.Credential +
		"\x00" + s.c.ServeProject + "\x00" + strconv.FormatInt(s.tools, 10)
}

// serving returns the function `toolrack mcp` asks, for every message,
// what to send it with. The rack is resolved each time, so a file or a
// sign-in that changes is followed while the agent runs. So is the
// project: forward is kept in step with its file, and the agent is served
// the project's servers beside its rack.
func (a *app) serving(forward *forwarder) func(context.Context) (served, error) {
	var (
		mu    sync.Mutex
		racks = map[string]bool{} // the servers known to offer racks
	)
	return func(ctx context.Context) (served, error) {
		c, _, err := a.client()
		if err != nil {
			return served{}, err
		}
		rack, err := a.resolveRack()
		if err != nil {
			return served{}, err
		}
		if c.Credential == "" {
			return served{}, fmt.Errorf("not signed in to %s. Run `toolrack login`", c.Server)
		}
		if rack.Rack != "" {
			mu.Lock()
			known := racks[c.Server]
			mu.Unlock()
			if !known {
				// A server that knows no racks would serve everything.
				if err := c.Require(ctx, api.CapRacks); err != nil {
					return served{}, err
				}
				mu.Lock()
				racks[c.Server] = true
				mu.Unlock()
			}
			c.ServeRack = rack.Rack
		}
		// A project file that cannot be read stopped the rack above, when
		// the rack is the file's to name. When it is not, the file's
		// servers are left out and the agent keeps its rack.
		project, err := a.projectHere()
		if err != nil {
			forward.mu.Lock()
			forward.say(err.Error() + ". Its servers are not forwarded.")
			forward.mu.Unlock()
			project = nil
		}
		out := served{c: c}
		c.ServeProject, out.tools = forward.follow(ctx, c, project)
		return out, nil
	}
}

// bridge carries MCP between an agent on in and out, one JSON message a
// line, and the server. It asks serve what to send each message with, and
// tells the agent its tools changed when that changes: the one message it
// sends unasked, which is why it says so in the answer to initialize. It
// returns when in ends.
func bridge(ctx context.Context, serve func(context.Context) (served, error), in io.Reader, out io.Writer, every time.Duration) error {
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex // guards out, version, ready and serving
		version string
		ready   bool   // the agent has been answered its initialize
		serving string // what the agent was last served, or why nothing
	)
	write := func(line []byte) {
		mu.Lock()
		defer mu.Unlock()
		_, _ = out.Write(append(bytes.TrimSpace(line), '\n'))
	}
	// current asks what to serve now, and tells the agent when that is not
	// what it was served before.
	current := func() (served, error) {
		now, err := serve(ctx)
		key := "\x00"
		if err != nil {
			key += err.Error()
		} else {
			key = now.key()
		}
		mu.Lock()
		defer mu.Unlock()
		changed := serving != "" && serving != key
		serving = key
		if changed && ready {
			_, _ = out.Write([]byte(listChanged + "\n"))
		}
		return now, err
	}
	watch, stop := context.WithCancel(ctx)
	var watching sync.WaitGroup
	if every > 0 {
		watching.Add(1)
		go func() {
			defer watching.Done()
			tick := time.NewTicker(every)
			defer tick.Stop()
			for {
				select {
				case <-watch.Done():
					return
				case <-tick.C:
					_, _ = current()
				}
			}
		}()
	}
	defer func() {
		wg.Wait()
		stop()
		watching.Wait()
	}()

	reader := bufio.NewReader(in)
	for {
		message, tooLong, err := readLine(reader, api.MaxMCPRequest)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read from the agent: %w", err)
		}
		if tooLong {
			// Its id was not read, so the answer cannot name the request.
			write(rpcError(nil, codeInvalidRequest, fmt.Sprintf("toolrack: a message of more than %d MiB cannot be sent", api.MaxMCPRequest>>20)))
			continue
		}
		if len(message) == 0 {
			continue
		}
		var head struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(message, &head)
		asked := len(head.ID) > 0 && head.Method != ""

		send := func() {
			with, err := current()
			if err != nil {
				if asked {
					write(rpcError(head.ID, codeServer, "toolrack: "+err.Error()))
				}
				return
			}
			mu.Lock()
			v := version
			mu.Unlock()
			status, answer, err := with.c.MCP(ctx, message, v)
			switch {
			case err == nil && answer != nil:
				if head.Method == "initialize" {
					var init struct {
						Result struct {
							ProtocolVersion string `json:"protocolVersion"`
						} `json:"result"`
					}
					if json.Unmarshal(answer, &init) == nil {
						mu.Lock()
						version = init.Result.ProtocolVersion
						mu.Unlock()
					}
					answer = tellsOfChanges(answer)
				}
				write(answer)
				if head.Method == "initialize" {
					mu.Lock()
					ready = true
					mu.Unlock()
				}
			case !asked:
				// Nothing is waiting for an answer to this one.
			default:
				write(failure(head.ID, with, status, err))
			}
		}
		// The first exchange settles the version the rest are sent with, so
		// it finishes before anything else starts.
		if head.Method == "initialize" {
			wg.Wait()
			send()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			send()
		}()
	}
}

// tellsOfChanges returns the server's answer to initialize saying that the
// tool list may change and the agent will be told. The server sends no such
// notice, since it keeps no connection to send one on; the bridge does. An
// answer that is not a result with capabilities is returned as it came.
func tellsOfChanges(answer []byte) []byte {
	var message map[string]json.RawMessage
	if json.Unmarshal(answer, &message) != nil || message["result"] == nil {
		return answer
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(message["result"], &result) != nil {
		return answer
	}
	capabilities := map[string]json.RawMessage{}
	if result["capabilities"] != nil && json.Unmarshal(result["capabilities"], &capabilities) != nil {
		return answer
	}
	tools := map[string]json.RawMessage{}
	if capabilities["tools"] != nil && json.Unmarshal(capabilities["tools"], &tools) != nil {
		return answer
	}
	tools["listChanged"] = json.RawMessage("true")
	var err error
	if capabilities["tools"], err = json.Marshal(tools); err != nil {
		return answer
	}
	if result["capabilities"], err = json.Marshal(capabilities); err != nil {
		return answer
	}
	if message["result"], err = json.Marshal(result); err != nil {
		return answer
	}
	out, err := json.Marshal(message)
	if err != nil {
		return answer
	}
	return out
}

// readLine reads one line of at most limit bytes, without its end and the
// space around it. A longer line is read to its end and reported as too
// long. The last line of the input is returned before io.EOF is.
func readLine(r *bufio.Reader, limit int) (line []byte, tooLong bool, err error) {
	for {
		part, err := r.ReadSlice('\n')
		if !tooLong {
			line = append(line, part...)
		}
		if len(line) > limit+1 {
			line, tooLong = nil, true
		}
		// The input may end without ending its last line.
		lastLine := errors.Is(err, io.EOF) && (len(line) > 0 || tooLong)
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case err != nil && !lastLine:
			return nil, false, err
		}
		line = bytes.TrimSpace(line)
		if len(line) > limit {
			return nil, true, nil
		}
		return line, tooLong, nil
	}
}

// failure is the answer to a request the server did not answer in MCP.
func failure(id json.RawMessage, with served, status int, err error) []byte {
	server := with.c.Server
	var text string
	switch {
	case errors.Is(err, api.ErrNotSignedIn):
		text = fmt.Sprintf("toolrack is not signed in to %s, or its sign-in has ended. Run `toolrack login`.", server)
	case err != nil:
		text = "toolrack: " + err.Error()
	default:
		text = fmt.Sprintf("toolrack: the server at %s answered %d %s", server, status, http.StatusText(status))
	}
	return rpcError(id, codeServer, text)
}

// rpcError is a JSON-RPC error answer. A nil id is written as null, which
// is what JSON-RPC asks for when the request's id is not known.
func rpcError(id json.RawMessage, code int, text string) []byte {
	out, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": text},
	})
	return out
}
