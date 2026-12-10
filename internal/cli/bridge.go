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
	"sync"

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

func (a *app) mcpCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Connect an agent to your tools over stdio",
		Long: `Connect an agent to your tools over stdio.

An agent that starts MCP servers as programs runs this command. It passes
each message to the toolrack server you are signed in to and returns the
answer, so the agent sees the tools you turned on there. Sign in first with
"toolrack login", or set ` + EnvToken + `.`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{quietAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			c, _, err := a.client()
			if err != nil {
				return err
			}
			if err := c.Require(ctx, api.CapGateway); err != nil {
				return err
			}
			if c.Credential == "" {
				return fmt.Errorf("not signed in to %s. Run `toolrack login`", c.Server)
			}
			return bridge(ctx, c, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
}

// bridge carries MCP between an agent on in and out, one JSON message a
// line, and the server. It changes nothing in either direction. It returns
// when in ends.
func bridge(ctx context.Context, c *api.Client, in io.Reader, out io.Writer) error {
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex // guards out and version
		version string
	)
	write := func(line []byte) {
		mu.Lock()
		defer mu.Unlock()
		_, _ = out.Write(append(bytes.TrimSpace(line), '\n'))
	}
	defer wg.Wait()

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

		send := func() {
			mu.Lock()
			v := version
			mu.Unlock()
			status, answer, err := c.MCP(ctx, message, v)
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
				}
				write(answer)
			case len(head.ID) == 0 || head.Method == "":
				// Nothing is waiting for an answer to this one.
			default:
				write(failure(head.ID, c.Server, status, err))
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
func failure(id json.RawMessage, server string, status int, err error) []byte {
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
