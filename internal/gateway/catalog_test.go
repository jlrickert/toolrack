package gateway

import (
	"encoding/json"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func TestUnusableTools(t *testing.T) {
	object := json.RawMessage(`{"type":"object"}`)
	ok := Tool{FullName: "notes__search.v2-beta", Schema: object, Mode: ModeDirect}
	require.Empty(t, ok.Unusable())
	require.True(t, ok.Offered())

	for name, tool := range map[string]Tool{
		"space in name":  {FullName: "notes__search all", Schema: object},
		"slash in name":  {FullName: "notes__a/b", Schema: object},
		"too long":       {FullName: "notes__" + strings.Repeat("a", 122), Schema: object},
		"no schema":      {FullName: "notes__a", Schema: json.RawMessage(`null`)},
		"array schema":   {FullName: "notes__a", Schema: json.RawMessage(`[]`)},
		"string schema":  {FullName: "notes__a", Schema: json.RawMessage(`{"type":"string"}`)},
		"untyped schema": {FullName: "notes__a", Schema: json.RawMessage(`{}`)},
		"type list":      {FullName: "notes__a", Schema: json.RawMessage(`{"type":["object","null"]}`)},
	} {
		tool.Mode = ModeDirect
		require.NotEmpty(t, tool.Unusable(), name)
		require.False(t, tool.Offered(), name)
	}
}

func TestReadListing(t *testing.T) {
	schema := map[string]any{"type": "object", "properties": map[string]any{"b": 1, "a": 2}}
	entries, skipped := readListing([]*mcp.Tool{
		{Name: "a", Description: "one\x00two", InputSchema: schema, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		{Name: "a", InputSchema: schema},
		nil,
		{Name: "", InputSchema: schema},
		{Name: "line\nbreak", InputSchema: schema},
		{Name: strings.Repeat("n", maxStoredName+1), InputSchema: schema},
		{Name: "big", Description: strings.Repeat("d", maxDescription+1), InputSchema: schema},
		{Name: "long-title", Title: strings.Repeat("t", maxTitle+1), InputSchema: schema},
		{Name: "bad-text", Description: "not \xff text", InputSchema: schema},
		{Name: "bad-title", Title: "not \xff text", InputSchema: schema},
		{Name: "bad-\xff-name", InputSchema: schema},
		{Name: "b", InputSchema: nil},
	})
	require.Equal(t, 10, skipped)
	require.Len(t, entries, 2)
	require.Equal(t, "onetwo", entries[0].Description)
	require.True(t, entries[0].readOnly)
	require.JSONEq(t, `{"type":"object","properties":{"a":2,"b":1}}`, string(entries[0].Schema))
	// A tool without a schema is kept, so its owner can see why it is not offered.
	require.Equal(t, "null", string(entries[1].Schema))

	// The hash covers what an agent is shown, and nothing else.
	same := entries[0]
	same.readOnly = false
	require.Equal(t, entries[0].hash(), same.hash())
	other := entries[0]
	other.Description = "onetwo."
	require.NotEqual(t, entries[0].hash(), other.hash())
}

// loopbackOnly lets a test reach the server it started.
var loopbackOnly = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}

func itoa(n int) string { return strconv.Itoa(n) }
