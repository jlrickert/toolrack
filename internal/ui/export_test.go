package ui

// NamespacePage is a namespace's page as a test sees it.
type NamespacePage struct {
	Title, Path string
	Planned     bool
}

// NamespacePages returns the pages of a namespace on a server with a
// gateway, or without one: the list the routes and the rail are made from.
func NamespacePages(tools bool) []NamespacePage {
	var out []NamespacePage
	for _, p := range pagesOf(tools) {
		out = append(out, NamespacePage{Title: p.Title, Path: p.Path, Planned: p.Planned()})
	}
	return out
}
