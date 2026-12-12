// Package deploypanel is the root package of the DeployPanel module. It hosts
// process-wide embeds, notably the control plane SPA (web/build), which is
// compiled into the dpd binary so dpd remains a single-file distribution.
//
// The SPA is produced by `cd web && npm run build` (see web/README.md) and
// must be built before `go build` so the embedded copy is current.
package deploypanel

import (
	"bytes"
	"embed"
	"io/fs"
	"net/http"
	"strings"
	"time"
)

//go:embed web/build
var WebUI embed.FS

// WebUIHandler serves the embedded SPA build (web/build). /healthz and
// /v1/* are delegated to apiHandler; every other path serves an embedded
// asset, and unknown paths fall back to index.html so SvelteKit client-side
// routing works in the single binary.
func WebUIHandler(apiHandler http.Handler) http.Handler {
	static, err := fs.Sub(WebUI, "web/build")
	if err != nil {
		panic("deploypanel: embedded web/build missing: " + err.Error())
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path

		// The control plane API owns these prefixes.
		if path == "/healthz" || strings.HasPrefix(path, "/v1/") {
			apiHandler.ServeHTTP(w, r)
			return
		}

		name := strings.TrimPrefix(path, "/")
		if name == "" {
			name = "index.html"
		}
		data, err := fs.ReadFile(static, name)
		if err != nil {
			// Unknown client-side route: serve the SPA entrypoint.
			data, err = fs.ReadFile(static, "index.html")
			if err != nil {
				http.Error(w, "ui not embedded in binary", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
			return
		}
		http.ServeContent(w, r, path, time.Time{}, bytes.NewReader(data))
	})
}
