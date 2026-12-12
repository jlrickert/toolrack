package ui

import (
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"

	"github.com/jlrickert/toolrack/internal/core"
)

// The pages of a person's projects: the directories whose own MCP servers
// the CLI forwards while an agent works there. Nothing is set here. A
// project's servers and the mode of each tool are what its file says, on
// the machine the project is on, so these pages show them and offer one
// act: forgetting a project.

const projectsPath = "/projects"

func (h *handler) mountProjects(r chi.Router) {
	list, one := namespacePattern+projectsPath, namespacePattern+projectsPath+"/{project}"
	r.Get(list, h.serveProjects)
	r.Get(one, h.serveProject)
	r.Post(one+"/forget", h.postProjectForget)
}

// projectsURL is the address of a namespace's projects.
func projectsURL(namespace string) string { return namespaceURL(namespace) + projectsPath }

// projectURL is the address of one project's page.
func projectURL(namespace, key string) string {
	return projectsURL(namespace) + "/" + url.PathEscape(key)
}

// projectIn is the project's key in the request's address.
func projectIn(r *http.Request) string { return chi.URLParam(r, "project") }

// projectRow is a project as the pages show it. Label is the name its
// machine gave it, which is that machine's own text.
type projectRow struct {
	Key, Label, URL string
	Seen            string
	Connected       bool
	Servers, Tools  int
}

func projectRowOf(namespace string, p core.Project) projectRow {
	return projectRow{
		Key: p.Key, Label: p.Label, URL: projectURL(namespace, p.Key),
		Seen: p.SeenAt.UTC().Format(timeLayout), Connected: p.Connected,
		Servers: p.Servers, Tools: p.Tools,
	}
}

type projectsData struct {
	Projects []projectRow
	// File is the name of a project's file.
	File string
}

func (h *handler) serveProjects(w http.ResponseWriter, r *http.Request) {
	view, err := h.core.Projects(r.Context(), actor(r), namespaceIn(r))
	if !h.answer(w, r, "listing projects failed", err) {
		return
	}
	ns := view.Namespace.Name
	data := projectsData{File: projectFile}
	for _, p := range view.Projects {
		data.Projects = append(data.Projects, projectRowOf(ns, p))
	}
	show(h, w, h.t.projects, h.userView(r, "Projects", ns, projectsURL(ns)), data)
}

// projectFile is the name of the file a project's servers and modes are
// written in.
const projectFile = ".toolrack.yaml"

// projectTool is one tool of a project's server.
type projectTool struct {
	Name, Description string
	// Mode is the mode the project's file gives it, as a word, and Rule
	// the rule of a custom one.
	Mode, Rule string
	ReadOnly   bool
}

// projectServer is one server of a project.
type projectServer struct {
	Name   string
	Online bool
	Listed string
	Tools  []projectTool
}

type projectData struct {
	P       projectRow
	Servers []projectServer
	File    string
}

func (h *handler) renderProject(w http.ResponseWriter, r *http.Request, namespace, key, problem string) {
	view, err := h.core.Project(r.Context(), actor(r), namespace, key)
	if !h.answer(w, r, "reading a project failed", err) {
		return
	}
	ns := view.Namespace.Name
	data := projectData{P: projectRowOf(ns, view.Project), File: projectFile}
	for _, s := range view.Servers {
		row := projectServer{Name: s.Name, Online: s.Online}
		if s.ListedAt != nil {
			row.Listed = s.ListedAt.UTC().Format(timeLayout)
		}
		for _, t := range s.Tools {
			row.Tools = append(row.Tools, projectTool{
				Name: t.Name, Description: t.Description, Mode: modeLabels[t.Mode], Rule: t.Rule,
				ReadOnly: t.ReadOnly,
			})
		}
		data.Servers = append(data.Servers, row)
	}
	v := h.userView(r, view.Project.Label, ns, projectsURL(ns))
	v.Crumb, v.Error = &crumb{Title: "Projects", URL: projectsURL(ns)}, problem
	v.address = data.P.URL
	show(h, w, h.t.project, v, data)
}

func (h *handler) serveProject(w http.ResponseWriter, r *http.Request) {
	h.renderProject(w, r, namespaceIn(r), projectIn(r), "")
}

// postProjectForget removes a project with its servers and tools.
func (h *handler) postProjectForget(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	namespace, key := namespaceIn(r), projectIn(r)
	h.settle(w, r, h.core.ForgetProject(r.Context(), actor(r), namespace, key), change{
		what:  "project forgotten",
		attrs: []any{"namespace", namespace, "project", key},
		again: func(problem string) { h.renderProject(w, r, namespace, key, problem) },
		to:    projectsURL(namespace), notice: noticeProjectForgotten,
	})
}
