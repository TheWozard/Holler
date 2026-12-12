// Package server builds holler's HTTP handler.
package server

import (
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"

	"github.com/TheWozard/holler/server/internal/auth"
	"github.com/TheWozard/holler/server/internal/centrifugo"
	"github.com/TheWozard/holler/server/internal/config"
	"github.com/TheWozard/holler/server/internal/session"
)

// MaxBodyBytes is the largest request body holler reads. API requests are a
// few hundred bytes.
const MaxBodyBytes = 64 << 10

// New returns holler's HTTP handler. app is the built front end; in dev mode
// it is unused, and requests go to the Vite dev server instead.
//
// Every response, errors included, passes through the same middleware:
// request logging, security headers, the cross-site check and the body size
// limit.
func New(cfg config.Config, app fs.FS, logger *slog.Logger) (http.Handler, error) {
	if cfg.OIDC == nil {
		logger.Warn("host sign-in is off: set OIDC_ISSUER_URL, OIDC_CLIENT_ID and OIDC_CLIENT_SECRET")
	}
	signIn, err := auth.New(auth.Options{
		PublicURL:  cfg.PublicURL,
		CookieKeys: cfg.CookieKeys,
		OIDC:       cfg.OIDC,
		Logger:     logger,
	})
	if err != nil {
		return nil, fmt.Errorf("sign-in: %w", err)
	}

	sessions := &session.API{
		User:       signIn.User,
		SessionKey: cfg.SessionKey,
		Relay:      centrifugo.New(cfg.CentrifugoAPIURL, cfg.CentrifugoAPIKey),
		Logger:     logger,
	}

	mux := http.NewServeMux()
	signIn.Register(mux)
	sessions.Register(mux)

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
	h = sameOrigin(h, cfg.Origin())
	h = securityHeaders(h, cfg)
	h = logRequests(h, logger, cfg.BehindProxy, cfg.LogClientIP)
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
