package httpapi

import (
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// spaHandler serves the built Nuxt SPA (ADR 0003). Existing files are served as-is;
// hashed assets under /_nuxt/ are cached forever. Every other path gets index.html,
// which is never cached so a deploy is picked up on the next load.
func spaHandler(fsys fs.FS) (http.Handler, error) {
	index, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		return nil, fmt.Errorf("reading spa index: %w", err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		hashed := strings.HasPrefix(name, "_nuxt/")
		if name != "" && name != "index.html" {
			if st, err := fs.Stat(fsys, name); err == nil && !st.IsDir() {
				if hashed {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					w.Header().Set("Cache-Control", "no-cache")
				}
				http.ServeFileFS(w, r, fsys, name)
				return
			}
			if hashed {
				// A stale asset must not come back as HTML with a 200.
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(index)
	}), nil
}
