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

// maxMessage bounds one MCP message read from the agent.
const maxMessage = 4 << 20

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
			c := a.client()
			if err := c.Require(ctx, api.CapGateway); err != nil {
				return err
			}
			if c.Token == "" {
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

	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64<<10), maxMessage)
	for scanner.Scan() {
		message := bytes.TrimSpace(scanner.Bytes())
		if len(message) == 0 {
			continue
		}
		message = append([]byte(nil), message...)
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
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("read from the agent: %w", err)
	}
	return nil
}

// failure is the answer to a request the server did not answer in MCP.
func failure(id json.RawMessage, server string, status int, err error) []byte {
	var text string
	switch {
	case errors.Is(err, api.ErrNotSignedIn):
		text = fmt.Sprintf("toolrack is not signed in to %s, or its access token has ended. Run `toolrack login`.", server)
	case err != nil:
		text = "toolrack: " + err.Error()
	default:
		text = fmt.Sprintf("toolrack: the server at %s answered %d %s", server, status, http.StatusText(status))
	}
	out, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": -32000, "message": text},
	})
	return out
}
