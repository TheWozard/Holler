package server

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// appHandler serves the built front end. index.html answers "/" and the
// routes the app handles itself ("/j/<id>"). Other paths must name a file:
// directories are never listed, and anything else is a 404.
func appHandler(mux *http.ServeMux, app fs.FS) {
	index := func(w http.ResponseWriter, r *http.Request) {
		// The page is small and changes with every deploy: always revalidate.
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, app, "index.html")
	}
	mux.HandleFunc("GET /{$}", index)
	mux.HandleFunc("GET /j/{id}", index)

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		info, err := fs.Stat(app, name)
		if err != nil || info.IsDir() || name == "index.html" {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(name, "assets/") {
			// Vite puts a content hash in every asset name.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		http.ServeFileFS(w, r, app, name)
	})
}
