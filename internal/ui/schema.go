package ui

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
)

// A tool's schema is its server's own text. It is read here to be listed
// for a person, and for nothing else: what cannot be read lists nothing,
// and every bound below holds whatever the server sent.
const (
	// fieldsShown is how many fields of a schema are listed, fieldDepth
	// how far below the top, and hopsFollowed how many references in a row
	// are followed to find what one field is.
	fieldsShown  = 200
	fieldDepth   = 6
	hopsFollowed = 8
	// fieldAbout is how much of a field's description is shown, typeShown
	// of the name of its type, and valueShown of a value it allows or
	// starts from; valuesShown is how many allowed values are listed.
	fieldAbout  = 600
	typeShown   = 80
	valueShown  = 60
	valuesShown = 20
)

// schemaField is one field a schema names.
type schemaField struct {
	// Name is the field's path from the top: "filter.tags[].name". Key is
	// its own name, and Depth how far below the top it is.
	Name, Key string
	Depth     int
	// Type is what the schema says the field holds: "string",
	// "integer[]", "string | null".
	Type string
	// About is the start of the schema's description of it.
	About string
	// Required says the schema requires the field.
	Required bool
	// Values are the values the schema allows, when it lists them, and
	// Default the one it says the field starts from, each as JSON. More
	// says not every allowed value is listed.
	Values  []string
	More    bool
	Default string
}

// schemaFields is the fields of a schema, laid out to be read.
type schemaFields struct {
	Fields []schemaField
	// Cut says the schema names more fields than are listed.
	Cut bool
}

// fieldsOf lists the fields a schema names: those it requires first, in the
// order it requires them, then the rest by name, each followed by the
// fields under it.
func fieldsOf(schema json.RawMessage) schemaFields {
	var root map[string]any
	if json.Unmarshal(schema, &root) != nil {
		return schemaFields{}
	}
	w := walk{root: root}
	w.fields(root, "", 0, nil)
	return schemaFields{Fields: w.out, Cut: w.cut}
}

// walk reads one schema.
type walk struct {
	root map[string]any
	out  []schemaField
	cut  bool
}

// resolve follows the references of a node to what they name inside the
// schema. refs are the references followed to reach the node: one that
// comes round again is left as it is, and so is one that names nothing.
func (w *walk) resolve(node map[string]any, refs []string) (map[string]any, []string) {
	for range hopsFollowed {
		ref, ok := node["$ref"].(string)
		if !ok || slices.Contains(refs, ref) {
			break
		}
		target, ok := w.at(ref)
		if !ok {
			break
		}
		refs = append(slices.Clone(refs), ref)
		node = target
	}
	return node, refs
}

// at returns the part of the schema a reference names. Only a reference
// into the schema itself names one.
func (w *walk) at(ref string) (map[string]any, bool) {
	path, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		return nil, false
	}
	node := w.root
	for _, key := range strings.Split(path, "/") {
		key = strings.NewReplacer("~1", "/", "~0", "~").Replace(key)
		if node, ok = node[key].(map[string]any); !ok {
			return nil, false
		}
	}
	return node, true
}

// fields lists the properties of an object, and under each its own.
func (w *walk) fields(node map[string]any, prefix string, depth int, refs []string) {
	node, refs = w.resolve(node, refs)
	props, _ := node["properties"].(map[string]any)
	required, _ := node["required"].([]any)
	var names []string
	for _, r := range required {
		if name, ok := r.(string); ok && props[name] != nil && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	needed := len(names)
	for name := range props {
		if !slices.Contains(names[:needed], name) {
			names = append(names, name)
		}
	}
	sort.Strings(names[needed:])

	for i, name := range names {
		if len(w.out) >= fieldsShown {
			w.cut = true
			return
		}
		own, ok := props[name].(map[string]any)
		if !ok {
			// A schema may say only that a field is allowed.
			own = map[string]any{}
		}
		child, below := w.resolve(own, refs)
		f := schemaField{
			Name: prefix + name, Key: name, Depth: depth, Required: i < needed,
			Type:    short(w.typeOf(child, below, 0), typeShown),
			About:   short(text(own, child, "description"), fieldAbout),
			Default: value(own, child, "default"),
		}
		f.Values, f.More = allowed(child)
		w.out = append(w.out, f)

		// What is under the field: its own properties, or those of what a
		// list of it holds, or of the one thing it is when it is not null.
		under, suffix := child, ""
		for range hopsFollowed {
			if items, ok := under["items"].(map[string]any); ok {
				under, below = w.resolve(items, below)
				suffix += "[]"
				continue
			}
			if one, ok := w.only(under, below); ok {
				under, below = w.resolve(one, below)
				continue
			}
			break
		}
		if _, ok := under["properties"].(map[string]any); !ok {
			continue
		}
		if depth+1 >= fieldDepth {
			w.cut = true
			continue
		}
		w.fields(under, prefix+name+suffix+".", depth+1, below)
	}
}

// alternatives are the nodes a node says it is one of.
func alternatives(node map[string]any) []map[string]any {
	var out []map[string]any
	for _, key := range []string{"anyOf", "oneOf"} {
		list, _ := node[key].([]any)
		for _, v := range list {
			if alt, ok := v.(map[string]any); ok {
				out = append(out, alt)
			}
		}
	}
	return out
}

// only returns the one alternative of a node that is not null, when there
// is exactly one: how a schema writes a field that may be left empty.
func (w *walk) only(node map[string]any, refs []string) (map[string]any, bool) {
	var found map[string]any
	for _, alt := range alternatives(node) {
		resolved, _ := w.resolve(alt, refs)
		if resolved["type"] == "null" {
			continue
		}
		if found != nil {
			return nil, false
		}
		found = alt
	}
	return found, found != nil
}

// typeOf names what a node holds. Null is said last, a list is what it
// holds followed by "[]", and alternatives are joined by a bar.
func (w *walk) typeOf(node map[string]any, refs []string, depth int) string {
	if depth >= fieldDepth {
		return "…"
	}
	if c, ok := node["const"]; ok {
		return compact(c)
	}
	if ref, ok := node["$ref"].(string); ok {
		// A reference that was not followed: one that comes round again,
		// or names nothing here. Its last word is the name it goes by.
		return ref[strings.LastIndex(ref, "/")+1:]
	}
	var kinds []string
	add := func(kind string) {
		if kind != "" && !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	one := func(kind string) string {
		if kind != "array" {
			return kind
		}
		items, ok := node["items"].(map[string]any)
		if !ok {
			return "array"
		}
		items, below := w.resolve(items, refs)
		of := w.typeOf(items, below, depth+1)
		if strings.Contains(of, " | ") {
			of = "(" + of + ")"
		}
		return of + "[]"
	}
	switch t := node["type"].(type) {
	case string:
		add(one(t))
	case []any:
		for _, v := range t {
			if s, ok := v.(string); ok {
				add(one(s))
			}
		}
	}
	for _, alt := range alternatives(node) {
		alt, below := w.resolve(alt, refs)
		for _, kind := range strings.Split(w.typeOf(alt, below, depth+1), " | ") {
			add(kind)
		}
	}
	if len(kinds) == 0 {
		switch {
		case node["enum"] != nil:
			add("one of the values")
		case node["properties"] != nil:
			add("object")
		case node["items"] != nil:
			add(one("array"))
		default:
			add("any")
		}
	}
	if i := slices.Index(kinds, "null"); i >= 0 && len(kinds) > 1 {
		kinds = append(slices.Delete(kinds, i, i+1), "null")
	}
	return strings.Join(kinds, " | ")
}

// text is a word a field's own node says, or else what it refers to says.
func text(own, resolved map[string]any, key string) string {
	if s, ok := own[key].(string); ok {
		return s
	}
	s, _ := resolved[key].(string)
	return s
}

// value is a value a field's own node gives, or else what it refers to
// gives, as JSON, or empty when neither does.
func value(own, resolved map[string]any, key string) string {
	if v, ok := own[key]; ok {
		return compact(v)
	}
	if v, ok := resolved[key]; ok {
		return compact(v)
	}
	return ""
}

// allowed is the values a node lists as the only ones it takes, and
// whether there are more than are returned.
func allowed(node map[string]any) ([]string, bool) {
	list, _ := node["enum"].([]any)
	if len(list) == 0 {
		// A list of words says what each word may be.
		if items, ok := node["items"].(map[string]any); ok {
			list, _ = items["enum"].([]any)
		}
	}
	var out []string
	for _, v := range list {
		if len(out) == valuesShown {
			return out, true
		}
		out = append(out, compact(v))
	}
	return out, false
}

// compact writes a value of a schema as JSON on one line, cut short.
func compact(v any) string {
	// Written as the schema wrote it: the page escapes it, as it does all
	// of a server's text.
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return ""
	}
	return short(strings.ToValidUTF8(b.String(), "\uFFFD"), valueShown)
}
