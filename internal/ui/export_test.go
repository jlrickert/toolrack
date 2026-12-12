package ui

import "github.com/jlrickert/toolrack/internal/core"

// NamespacePage is a namespace's page as a test sees it.
type NamespacePage struct {
	Title, Path string
	Planned     bool
}

// NamespacePages returns the pages of a person's own namespace on a server
// with a gateway, or without one: the list the routes and the rail are
// made from.
func NamespacePages(tools bool) []NamespacePage {
	return pagesIn(tools, core.Namespace{Personal: true})
}

// SharedNamespacePages is NamespacePages for a shared namespace, as
// somebody who runs it has them.
func SharedNamespacePages(tools bool) []NamespacePage {
	return pagesIn(tools, core.Namespace{Role: core.RoleOwner})
}

// MemberNamespacePages is NamespacePages for a shared namespace, as a
// plain member has them.
func MemberNamespacePages(tools bool) []NamespacePage {
	return pagesIn(tools, core.Namespace{Role: core.RoleMember})
}

func pagesIn(tools bool, ns core.Namespace) []NamespacePage {
	var out []NamespacePage
	for _, p := range pagesOf(tools) {
		if p.in(ns) {
			out = append(out, NamespacePage{Title: p.Title, Path: p.Path, Planned: p.Planned()})
		}
	}
	return out
}
