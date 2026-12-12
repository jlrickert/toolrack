package ui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// named returns the field of a listing with a name.
func named(t *testing.T, s schemaFields, name string) schemaField {
	t.Helper()
	for _, f := range s.Fields {
		if f.Name == name {
			return f
		}
	}
	require.Failf(t, "no field", "%s is not among %d fields", name, len(s.Fields))
	return schemaField{}
}

func TestASchemaIsListedFieldByField(t *testing.T) {
	got := fieldsOf(json.RawMessage(`{
		"type": "object",
		"required": ["title", "kind", "absent"],
		"properties": {
			"zeta": {"type": ["null", "string"], "description": "  Last\n word. "},
			"alpha": {"type": "integer", "default": 3},
			"kind": {"enum": ["note", "task"]},
			"title": {"type": "string", "description": "The title."},
			"tags": {"type": "array", "items": {"type": "string", "enum": ["a", "b"]}},
			"where": {"anyOf": [{"$ref": "#/$defs/Place"}, {"type": "null"}], "description": "Where it goes."},
			"steps": {"type": "array", "items": {"$ref": "#/$defs/Step"}},
			"mixed": {"type": "array", "items": {"oneOf": [{"type": "string"}, {"type": "number"}]}},
			"loose": true
		},
		"$defs": {
			"Place": {"type": "object", "description": "A place.", "properties": {"path": {"type": "string"}}, "required": ["path"]},
			"Step": {"type": "object", "properties": {"n": {"type": "integer"}, "next": {"$ref": "#/$defs/Step"}}}
		}
	}`))
	require.False(t, got.Cut)

	// Rule: the fields a schema requires come first, in the order it
	// requires them, and the rest follow by name.
	var top []string
	for _, f := range got.Fields {
		if f.Depth == 0 {
			top = append(top, f.Name)
		}
	}
	require.Equal(t, []string{"title", "kind", "alpha", "loose", "mixed", "steps", "tags", "where", "zeta"}, top)
	require.True(t, named(t, got, "title").Required)
	require.False(t, named(t, got, "alpha").Required)

	// Rule: a type is said as it would be written: null last, a list as
	// what it holds, alternatives joined.
	require.Equal(t, "string | null", named(t, got, "zeta").Type)
	require.Equal(t, "Last word.", named(t, got, "zeta").About)
	require.Equal(t, "string[]", named(t, got, "tags").Type)
	require.Equal(t, "(string | number)[]", named(t, got, "mixed").Type)
	require.Equal(t, "object | null", named(t, got, "where").Type)
	require.Equal(t, "object[]", named(t, got, "steps").Type)
	require.Equal(t, "one of the values", named(t, got, "kind").Type)
	require.Equal(t, "any", named(t, got, "loose").Type)

	// Rule: the values a field allows and the one it starts from are shown
	// as the schema wrote them.
	require.Equal(t, []string{`"note"`, `"task"`}, named(t, got, "kind").Values)
	require.Equal(t, []string{`"a"`, `"b"`}, named(t, got, "tags").Values)
	require.Equal(t, "3", named(t, got, "alpha").Default)

	// Rule: a reference inside the schema is followed, a field's own words
	// about itself win over those of what it refers to, and what is under
	// a field is listed under its name.
	require.Equal(t, "Where it goes.", named(t, got, "where").About)
	path := named(t, got, "where.path")
	require.Equal(t, 1, path.Depth)
	require.True(t, path.Required)
	require.Equal(t, "integer", named(t, got, "steps[].n").Type)

	// Rule: a schema that refers to itself is listed once round and no
	// further: the field is then called by the name it refers to.
	require.Equal(t, "Step", named(t, got, "steps[].next").Type)
	for _, f := range got.Fields {
		require.NotContains(t, f.Name, "next.next")
	}
}

func TestASchemaThatIsTooMuchIsCutAndSaysSo(t *testing.T) {
	// Rule: a schema lists at most a fixed number of fields, however many
	// it names, and says that it stopped.
	var props []string
	for i := range fieldsShown + 50 {
		props = append(props, fmt.Sprintf(`"f%04d": {"type": "string"}`, i))
	}
	wide := fieldsOf(json.RawMessage(`{"type":"object","properties":{` + strings.Join(props, ",") + `}}`))
	require.Len(t, wide.Fields, fieldsShown)
	require.True(t, wide.Cut)

	// Rule: and goes a fixed number of levels down.
	deep := `{"type":"string"}`
	for range fieldDepth + 3 {
		deep = `{"type":"object","properties":{"in":` + deep + `}}`
	}
	nested := fieldsOf(json.RawMessage(deep))
	require.Len(t, nested.Fields, fieldDepth)
	require.True(t, nested.Cut)

	// Rule: what is not a schema lists nothing, and nothing a server sends
	// stops the page.
	for _, bad := range []string{``, `null`, `[]`, `"text"`, `{"properties": 7}`, `{"properties": {"a": {"$ref": "#/nowhere"}}}`,
		`{"properties": {"a": {"$ref": "#/properties/a"}}}`, `{"properties": {"a": {"items": {"$ref": "#/properties/a"}}}}`,
		`{"properties": {"a": {"anyOf": [{"$ref": "#/properties/a"}]}}}`} {
		require.NotPanics(t, func() { fieldsOf(json.RawMessage(bad)) }, bad)
	}
	long := fieldsOf(json.RawMessage(`{"properties":{"a":{"description":"` + strings.Repeat("d", fieldAbout*2) + `","default":"` + strings.Repeat("v", 500) + `"}}}`))
	require.Len(t, []rune(long.Fields[0].About), fieldAbout+1)
	require.Len(t, []rune(long.Fields[0].Default), valueShown+1)
}
