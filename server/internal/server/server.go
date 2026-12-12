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

// MaxBodyBytes is the largest request body holler reads. API requests are a
// few hundred bytes.
const MaxBodyBytes = 64 << 10

// New returns holler's HTTP handler. app is the built front end; in dev mode
// it is unused, and requests go to the Vite dev server instead.
//
// Every response, errors included, passes through the same middleware:
// request logging, security headers and the body size limit.
func New(cfg config.Config, app fs.FS, logger *slog.Logger) (http.Handler, error) {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte("ok\n"))
	})

	if cfg.Dev {
		// In production the edge proxy routes WebSockets straight to Centrifugo
		// and holler is never on that path. In dev, holler stands in for it so
		// everything stays on one origin.
		mux.Handle("/connection/websocket", devProxy(cfg.CentrifugoURL, logger))
		mux.Handle("/", devProxy(cfg.DevWebURL, logger))
	} else {
		appHandler(mux, app)
	}

	var h http.Handler = mux
	h = limitBody(h, MaxBodyBytes)
	h = securityHeaders(h, cfg)
	h = logRequests(h, logger)
	return h, nil
}

func devProxy(target *url.URL, logger *slog.Logger) http.Handler {
	p := httputil.NewSingleHostReverseProxy(target)
	p.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		logger.Warn("dev proxy", "target", target.Host, "path", r.URL.Path, "err", err)
		w.WriteHeader(http.StatusBadGateway)
	}
	return p
}
