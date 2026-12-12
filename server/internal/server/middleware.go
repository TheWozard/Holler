package server

import (
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/TheWozard/holler/server/internal/config"
)

// securityHeaders sets the headers every response carries
// (docs/architecture.md, "holler server").
func securityHeaders(next http.Handler, cfg config.Config) http.Handler {
	wsScheme := "ws"
	if cfg.SecureOrigin() {
		wsScheme = "wss"
	}
	styleSrc := "'self'"
	if cfg.Dev {
		// Vite injects component styles as <style> elements in dev.
		styleSrc += " 'unsafe-inline'"
	}
	csp := strings.Join([]string{
		"default-src 'self'",
		"script-src 'self'",
		"style-src " + styleSrc,
		"img-src 'self' data:",
		"font-src 'self'",
		// 'self' doesn't cover WebSockets in every browser, so name the origin.
		"connect-src 'self' " + wsScheme + "://" + cfg.PublicURL.Host,
		"manifest-src 'self'",
		"worker-src 'self'",
		"object-src 'none'",
		"base-uri 'none'",
		"form-action 'self'",
		"frame-ancestors 'none'",
	}, "; ")

	// HSTS is per host, not per port, so setting it on https://localhost
	// would also force https on the dev server at http://localhost.
	hsts := cfg.SecureOrigin() && !config.IsLoopbackHost(cfg.PublicURL.Hostname())

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		if hsts {
			h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		}
		h.Set("X-Content-Type-Options", "nosniff")
		// A backstop so the join link, with its key, never goes to another site.
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), geolocation=(), microphone=(self), payment=(), usb=()")
		next.ServeHTTP(w, r)
	})
}

// sameOrigin refuses any request that can change something (anything but
// GET, HEAD and OPTIONS) unless the browser says it comes from holler's own
// origin. A request with no Origin header is refused too: every browser
// sends one on such requests.
func sameOrigin(next http.Handler, origin string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if r.Header.Get("Origin") != origin {
				http.Error(w, "cross-site request refused", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// limitBody refuses bodies over max bytes: at once when Content-Length says
// so, and otherwise when a handler reads past the limit.
func limitBody(next http.Handler, max int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > max {
			w.Header().Set("Connection", "close")
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, max)
		next.ServeHTTP(w, r)
	})
}

// logRequests writes one line per request. It logs the method, path, status,
// size and time only: never headers (cookies, tokens), the query string
// (OIDC codes) or bodies. Browsers never send the URL fragment, where the
// session key lives.
// logRequests logs each request's method, path, status, size and time, and
// the client IP only if logIP is set. Never headers, cookies, the query
// string or bodies.
func logRequests(next http.Handler, logger *slog.Logger, behindProxy, logIP bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		attrs := []any{
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"bytes", rec.bytes,
			"ms", time.Since(start).Milliseconds(),
		}
		if logIP {
			attrs = append(attrs, "ip", clientIP(r, behindProxy))
		}
		logger.Info("request", attrs...)
	})
}

// clientIP returns the address of the client that sent r. Behind the edge
// proxy that is the last X-Forwarded-For entry: Caddy ignores the header
// from clients and sets it to the address it saw, so a client can't choose
// it. Otherwise, or if the header is missing or not an IP, it is the
// connection's address.
func clientIP(r *http.Request, behindProxy bool) string {
	if behindProxy {
		xff := r.Header.Values("X-Forwarded-For")
		if len(xff) > 0 {
			last := xff[len(xff)-1]
			if i := strings.LastIndexByte(last, ','); i >= 0 {
				last = last[i+1:]
			}
			if ip, err := netip.ParseAddr(strings.TrimSpace(last)); err == nil {
				return ip.Unmap().String()
			}
		}
	}
	if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		return ap.Addr().Unmap().String()
	}
	return ""
}

type statusRecorder struct {
	http.ResponseWriter
	status      int
	bytes       int
	wroteHeader bool
}

func (s *statusRecorder) WriteHeader(code int) {
	if !s.wroteHeader {
		s.status = code
		s.wroteHeader = true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	s.wroteHeader = true
	n, err := s.ResponseWriter.Write(b)
	s.bytes += n
	return n, err
}

// Unwrap lets http.ResponseController reach the underlying writer, which the
// dev proxy needs to upgrade WebSockets.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }
