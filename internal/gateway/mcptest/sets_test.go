package mcptest_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
)

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b != "" {
		r.Header.Set("Authorization", "Bearer "+string(b))
	}
	return http.DefaultTransport.RoundTrip(r)
}

func listTools(t *testing.T, endpoint string, token bearer) []*mcp.Tool {
	t.Helper()
	ctx := context.Background()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	session, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: &http.Client{Transport: token}}, nil)
	if err != nil {
		t.Fatalf("connect %s: %v", endpoint, err)
	}
	defer func() { _ = session.Close() }()
	res, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list %s: %v", endpoint, err)
	}
	return res.Tools
}

func TestEverySetHasToolsWithTitlesAndHints(t *testing.T) {
	h, err := mcptest.SetsHandler(mcptest.Sets(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	defer ts.Close()

	for _, name := range mcptest.Sets() {
		tools := listTools(t, ts.URL+"/"+name+"/mcp", "")
		if len(tools) < 3 {
			t.Errorf("%s offers %d tools, want at least 3", name, len(tools))
		}
		reads := 0
		for _, tool := range tools {
			if tool.Title == "" || tool.Description == "" || tool.Annotations == nil {
				t.Errorf("%s/%s has no title, description or hints", name, tool.Name)
				continue
			}
			if tool.Annotations.ReadOnlyHint {
				reads++
			}
		}
		if reads == 0 {
			t.Errorf("%s has no tool that only reads", name)
		}
	}
}

func TestASetBehindATokenWantsIt(t *testing.T) {
	h, err := mcptest.SetsHandler([]string{"notes", "calendar"}, map[string]string{"calendar": "example"})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	defer ts.Close()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, ts.URL+"/calendar/mcp", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("calendar without its token answered %d, want 401", res.StatusCode)
	}
	if got := listTools(t, ts.URL+"/calendar/mcp", "example"); len(got) == 0 {
		t.Error("calendar with its token lists no tools")
	}
	if got := listTools(t, ts.URL+"/notes/mcp", ""); len(got) == 0 {
		t.Error("notes, which wants no token, lists no tools")
	}
}

func TestAnUnknownSetIsRefusedByName(t *testing.T) {
	if _, err := mcptest.NewSet("nope"); err == nil || !strings.Contains(err.Error(), "notes") {
		t.Errorf("NewSet(nope) = %v, want an error that names the sets", err)
	}
	if _, err := mcptest.SetsHandler([]string{"notes"}, map[string]string{"files": "x"}); err == nil {
		t.Error("a token for a set that is not served was accepted")
	}
}
