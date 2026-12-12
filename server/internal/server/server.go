// Package server builds holler's HTTP handler.
package server

import (
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"

	"github.com/TheWozard/holler/server/internal/config"
)

// New returns holler's HTTP handler. app is the built front end; in dev mode
// it is unused, and requests go to the Vite dev server instead.
func New(cfg config.Config, app fs.FS, logger *slog.Logger) (http.Handler, error) {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})

	if cfg.Dev {
		// In production the edge proxy routes WebSockets straight to Centrifugo
		// and holler is never on that path. In dev, holler stands in for it so
		// everything stays on one origin.
		mux.Handle("/connection/websocket", devProxy(cfg.CentrifugoURL, logger))
		mux.Handle("/", devProxy(cfg.DevWebURL, logger))
	} else {
		mux.Handle("GET /", http.FileServerFS(app))
	}

	return mux, nil
}

func devProxy(target *url.URL, logger *slog.Logger) http.Handler {
	p := httputil.NewSingleHostReverseProxy(target)
	p.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		// Log the path only: the query could one day carry something private.
		logger.Warn("dev proxy", "target", target.Host, "path", r.URL.Path, "err", err)
		w.WriteHeader(http.StatusBadGateway)
	}
	return p
}
