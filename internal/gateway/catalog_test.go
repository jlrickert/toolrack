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
	yes, no := true, false
	entries, skipped := readListing([]*mcp.Tool{
		{
			Name: "a", Description: "one\x00two", InputSchema: schema, OutputSchema: map[string]any{"type": "object"},
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, DestructiveHint: &no, OpenWorldHint: &yes},
		},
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

	// Rule: what a server says about a tool beyond its definition is kept,
	// and what it left unsaid stays unsaid.
	require.True(t, entries[0].idempotent)
	require.Equal(t, &no, entries[0].destructive)
	require.Equal(t, &yes, entries[0].openWorld)
	require.JSONEq(t, `{"type":"object"}`, string(entries[0].output))
	require.Nil(t, entries[1].destructive)
	require.Nil(t, entries[1].openWorld)
	require.Nil(t, entries[1].output)

	// Rule: the hash covers what an agent is shown, and nothing else, so a
	// change to a claim or to the output schema holds no tool back.
	same := entries[0]
	same.readOnly, same.idempotent, same.destructive, same.openWorld, same.output = false, false, &yes, nil, nil
	require.Equal(t, entries[0].hash(), same.hash())
	other := entries[0]
	other.Description = "onetwo."
	require.NotEqual(t, entries[0].hash(), other.hash())
}

// loopbackOnly lets a test reach the server it started.
var loopbackOnly = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}

func itoa(n int) string { return strconv.Itoa(n) }
