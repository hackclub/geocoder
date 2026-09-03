package api

import (
	"html/template"
	"net/http"
	"os"
	"path/filepath"
)

// serveStaticFile writes a file from web/static with an explicit content type.
// Callers pass a fixed file name, so no user input reaches the filesystem path.
func (h *Handlers) serveStaticFile(w http.ResponseWriter, name, contentType string) {
	data, err := os.ReadFile(filepath.Join("web", "static", name))
	if err != nil {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=3600") // Cache for 1 hour
	_, _ = w.Write(data)
}

// HandleRobotsTxt serves /robots.txt (Robots Exclusion Protocol, RFC 9309).
func (h *Handlers) HandleRobotsTxt(w http.ResponseWriter, r *http.Request) {
	h.serveStaticFile(w, "robots.txt", "text/plain; charset=utf-8")
}

// HandleLLMsTxt serves /llms.txt, the llmstxt.org summary of this service for
// LLMs and agents that need the API's shape without parsing the HTML docs.
func (h *Handlers) HandleLLMsTxt(w http.ResponseWriter, r *http.Request) {
	h.serveStaticFile(w, "llms.txt", "text/plain; charset=utf-8")
}

// HandleOpenAPISpec serves /openapi.json, the OpenAPI 3.1 description of every
// public endpoint.
func (h *Handlers) HandleOpenAPISpec(w http.ResponseWriter, r *http.Request) {
	h.serveStaticFile(w, "openapi.json", "application/json")
}

func (h *Handlers) HandleAdminDashboard(w http.ResponseWriter, r *http.Request) {
	tmplPath := filepath.Join("web", "templates", "dashboard.html")
	tmpl, err := template.ParseFiles(tmplPath)
	if err != nil {
		http.Error(w, "Template not found", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html")
	err = tmpl.Execute(w, nil)
	if err != nil {
		http.Error(w, "Template execution failed", http.StatusInternalServerError)
		return
	}
}

func (h *Handlers) HandleDocs(w http.ResponseWriter, r *http.Request) {
	tmplPath := filepath.Join("web", "templates", "docs.html")
	tmpl, err := template.ParseFiles(tmplPath)
	if err != nil {
		http.Error(w, "Documentation template not found", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html")
	w.Header().Set("Cache-Control", "public, max-age=3600") // Cache for 1 hour
	err = tmpl.Execute(w, nil)
	if err != nil {
		http.Error(w, "Template execution failed", http.StatusInternalServerError)
		return
	}
}

func (h *Handlers) HandleTestMap(w http.ResponseWriter, r *http.Request) {
	tmplPath := filepath.Join("web", "templates", "test_map.html")
	tmpl, err := template.ParseFiles(tmplPath)
	if err != nil {
		http.Error(w, "Test template not found", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html")
	err = tmpl.Execute(w, nil)
	if err != nil {
		http.Error(w, "Template execution failed", http.StatusInternalServerError)
		return
	}
}
