package server

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/TheWozard/holler/server/internal/config"
)

var discard = slog.New(slog.DiscardHandler)

var testApp = fstest.MapFS{
	"index.html":       {Data: []byte("<title>Holler</title>")},
	"assets/app-1.js":  {Data: []byte("console.log(1)")},
	"assets/app-1.css": {Data: []byte("body{}")},
	"favicon.svg":      {Data: []byte("<svg/>")},
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

const origin = "https://holler.example.com"

func prodConfig(t *testing.T) config.Config {
	return config.Config{PublicURL: mustURL(t, origin), CookieKeys: [][]byte{make([]byte, 64)}}
}

func newHandler(t *testing.T, cfg config.Config, logger *slog.Logger) http.Handler {
	t.Helper()
	h, err := New(cfg, testApp, logger)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return h
}

// do sends a request from holler's own origin, as the app would.
func do(h http.Handler, method, path string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, body)
	req.Header.Set("Origin", origin)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHealthz(t *testing.T) {
	rec := do(newHandler(t, prodConfig(t), discard), "GET", "/healthz", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Fatalf("status = %d, body = %q", rec.Code, rec.Body.String())
	}
}

func TestServesApp(t *testing.T) {
	h := newHandler(t, prodConfig(t), discard)
	tests := []struct {
		path   string
		status int
		body   string
		cache  string
	}{
		{"/", 200, "<title>Holler</title>", "no-cache"},
		{"/j/q8Zr3vKfT0aW1nYbLx5uHg", 200, "<title>Holler</title>", "no-cache"},
		{"/assets/app-1.js", 200, "console.log(1)", "public, max-age=31536000, immutable"},
		{"/favicon.svg", 200, "<svg/>", ""},
		// Not files: no directory listings, no index fallback.
		{"/assets/", 404, "", ""},
		{"/assets", 404, "", ""},
		{"/missing", 404, "", ""},
		{"/j/", 404, "", ""},
		{"/j/a/b", 404, "", ""},
		{"/index.html", 404, "", ""},
		// The router redirects to the cleaned path, which is itself a 404.
		{"/../index.html", 307, "", ""},
	}
	for _, tt := range tests {
		rec := do(h, "GET", tt.path, nil)
		if rec.Code != tt.status {
			t.Errorf("GET %s: status %d, want %d", tt.path, rec.Code, tt.status)
			continue
		}
		if tt.body != "" && rec.Body.String() != tt.body {
			t.Errorf("GET %s: body %q, want %q", tt.path, rec.Body.String(), tt.body)
		}
		if got := rec.Header().Get("Cache-Control"); tt.cache != "" && got != tt.cache {
			t.Errorf("GET %s: Cache-Control %q, want %q", tt.path, got, tt.cache)
		}
	}
	if loc := do(h, "GET", "/../index.html", nil).Header().Get("Location"); loc != "/index.html" {
		t.Errorf("GET /../index.html redirects to %q", loc)
	}
	if rec := do(h, "POST", "/", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /: status %d, want 405", rec.Code)
	}
}

var requiredHeaders = map[string]string{
	"Strict-Transport-Security": "max-age=63072000; includeSubDomains",
	"X-Content-Type-Options":    "nosniff",
	"Referrer-Policy":           "no-referrer",
	"X-Frame-Options":           "DENY",
}

func checkSecurityHeaders(t *testing.T, label string, h http.Header, wantHSTS bool) {
	t.Helper()
	for name, want := range requiredHeaders {
		if name == "Strict-Transport-Security" && !wantHSTS {
			if got := h.Get(name); got != "" {
				t.Errorf("%s: unexpected %s %q", label, name, got)
			}
			continue
		}
		if got := h.Get(name); got != want {
			t.Errorf("%s: %s = %q, want %q", label, name, got, want)
		}
	}
	csp := h.Get("Content-Security-Policy")
	for _, directive := range []string{
		"default-src 'self'", "script-src 'self'", "object-src 'none'",
		"base-uri 'none'", "frame-ancestors 'none'",
	} {
		if !strings.Contains(csp, directive) {
			t.Errorf("%s: CSP %q lacks %q", label, csp, directive)
		}
	}
	if strings.Contains(csp, "unsafe-eval") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Errorf("%s: CSP allows unsafe scripts: %q", label, csp)
	}
}

// Every route, errors included, carries the security headers.
func TestSecurityHeadersOnEveryRoute(t *testing.T) {
	h := newHandler(t, prodConfig(t), discard)
	requests := []struct{ method, path string }{
		{"GET", "/healthz"},
		{"GET", "/"},
		{"GET", "/j/q8Zr3vKfT0aW1nYbLx5uHg"},
		{"GET", "/assets/app-1.js"},
		{"GET", "/missing"},
		{"GET", "/assets/"},
		{"POST", "/"},
		{"DELETE", "/healthz"},
		{"GET", "/auth/login"},
		{"GET", "/auth/callback"},
		{"POST", "/auth/logout"},
		{"GET", "/api/me"},
	}
	for _, r := range requests {
		rec := do(h, r.method, r.path, nil)
		checkSecurityHeaders(t, r.method+" "+r.path, rec.Header(), true)
	}

	rec := do(h, "POST", "/healthz", strings.NewReader(strings.Repeat("x", MaxBodyBytes+1)))
	checkSecurityHeaders(t, "oversized POST", rec.Header(), true)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/auth/logout", nil))
	checkSecurityHeaders(t, "cross-site POST", rec.Header(), true)

	csp := do(h, "GET", "/", nil).Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "connect-src 'self' wss://holler.example.com") {
		t.Errorf("CSP connect-src doesn't name the WebSocket origin: %q", csp)
	}
	if strings.Contains(csp, "unsafe-inline") {
		t.Errorf("production CSP allows inline styles: %q", csp)
	}
}

func TestNoHSTSOnLocalhost(t *testing.T) {
	for _, u := range []string{"https://localhost:8443", "http://localhost:8080", "https://127.0.0.1:8443"} {
		h := newHandler(t, config.Config{PublicURL: mustURL(t, u), CookieKeys: [][]byte{make([]byte, 64)}}, discard)
		checkSecurityHeaders(t, u, do(h, "GET", "/", nil).Header(), false)
	}
}

func TestOversizedBodiesRefused(t *testing.T) {
	h := newHandler(t, prodConfig(t), discard)

	// Refused from Content-Length alone, before any handler runs.
	rec := do(h, "POST", "/", strings.NewReader(strings.Repeat("x", MaxBodyBytes+1)))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("declared oversize: status %d, want 413", rec.Code)
	}

	// With no Content-Length (chunked), reading stops at the limit.
	var readErr error
	reader := limitBody(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, readErr = io.ReadAll(r.Body)
	}), MaxBodyBytes)
	req := httptest.NewRequest("POST", "/", io.MultiReader(strings.NewReader(strings.Repeat("x", MaxBodyBytes+1))))
	req.ContentLength = -1
	reader.ServeHTTP(httptest.NewRecorder(), req)
	var maxErr *http.MaxBytesError
	if !errors.As(readErr, &maxErr) {
		t.Errorf("chunked oversize: read error %v, want *http.MaxBytesError", readErr)
	}

	// A body at the limit is fine.
	readErr = nil
	req = httptest.NewRequest("POST", "/", strings.NewReader(strings.Repeat("x", MaxBodyBytes)))
	reader.ServeHTTP(httptest.NewRecorder(), req)
	if readErr != nil {
		t.Errorf("body at the limit: %v", readErr)
	}
}

// A full request's log line has no cookie, token, query or body values.
func TestLogsHoldNoSecrets(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	h := newHandler(t, prodConfig(t), logger)

	secrets := []string{"cookie-secret-1", "bearer-secret-2", "query-secret-3", "body-secret-4", "code-secret-5"}
	req := httptest.NewRequest("POST", "/j/q8Zr3vKfT0aW1nYbLx5uHg?token=query-secret-3&code=code-secret-5",
		strings.NewReader(`{"hostSecret":"body-secret-4"}`))
	req.Header.Set("Cookie", "__Host-holler=cookie-secret-1")
	req.Header.Set("Authorization", "Bearer bearer-secret-2")
	req.Header.Set("Origin", origin)
	h.ServeHTTP(httptest.NewRecorder(), req)

	req = httptest.NewRequest("GET", "/?token=query-secret-3", nil)
	req.Header.Set("Cookie", "__Host-holler=cookie-secret-1")
	h.ServeHTTP(httptest.NewRecorder(), req)

	out := buf.String()
	if !strings.Contains(out, `"path":"/j/q8Zr3vKfT0aW1nYbLx5uHg"`) || !strings.Contains(out, `"status":405`) {
		t.Fatalf("log line missing expected fields: %s", out)
	}
	for _, s := range secrets {
		if strings.Contains(out, s) {
			t.Errorf("log output contains %q: %s", s, out)
		}
	}
}

func backend(t *testing.T, name string) *url.URL {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, name+" "+r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	return mustURL(t, srv.URL)
}

func devConfig(t *testing.T, centrifugo, web *url.URL) config.Config {
	return config.Config{
		PublicURL:     mustURL(t, "http://localhost:8080"),
		CookieKeys:    [][]byte{make([]byte, 64)},
		Dev:           true,
		CentrifugoURL: centrifugo,
		DevWebURL:     web,
	}
}

func TestDevModeProxies(t *testing.T) {
	h := newHandler(t, devConfig(t, backend(t, "centrifugo"), backend(t, "vite")), discard)

	for path, want := range map[string]string{
		"/connection/websocket": "centrifugo /connection/websocket",
		"/":                     "vite /",
		"/j/abc":                "vite /j/abc",
		"/@vite/client":         "vite /@vite/client",
	} {
		rec := do(h, "GET", path, nil)
		if rec.Body.String() != want {
			t.Errorf("GET %s = %q, want %q", path, rec.Body.String(), want)
		}
		checkSecurityHeaders(t, "dev GET "+path, rec.Header(), false)
	}

	if rec := do(h, "GET", "/healthz", nil); rec.Body.String() != "ok\n" {
		t.Errorf("GET /healthz = %q", rec.Body.String())
	}
	csp := do(h, "GET", "/", nil).Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "style-src 'self' 'unsafe-inline'") || !strings.Contains(csp, "ws://localhost:8080") {
		t.Errorf("dev CSP = %q", csp)
	}
}

// WebSocket upgrades pass through the dev proxy and the logging wrapper.
func TestDevProxyUpgrades(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "echo" {
			http.Error(w, "want upgrade", http.StatusBadRequest)
			return
		}
		conn, brw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer conn.Close()
		_, _ = brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
		_ = brw.Flush()
		line, _ := brw.ReadString('\n')
		_, _ = brw.WriteString("echo: " + line)
		_ = brw.Flush()
	}))
	t.Cleanup(upstream.Close)

	srv := httptest.NewServer(newHandler(t, devConfig(t, mustURL(t, upstream.URL), backend(t, "vite")), discard))
	t.Cleanup(srv.Close)

	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "GET /connection/websocket HTTP/1.1\r\nHost: localhost\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status %d, want 101", resp.StatusCode)
	}
	_, _ = io.WriteString(conn, "hello\n")
	if line, _ := br.ReadString('\n'); line != "echo: hello\n" {
		t.Errorf("got %q after upgrade", line)
	}
}

// Anything that can change something must come from holler's own origin.
func TestCrossSiteRequestsRefused(t *testing.T) {
	h := newHandler(t, prodConfig(t), discard)
	send := func(method, path, from string) int {
		req := httptest.NewRequest(method, path, nil)
		if from != "" {
			req.Header.Set("Origin", from)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	for _, from := range []string{"https://evil.example.com", "null", "", "http://holler.example.com", "https://holler.example.com.evil.com"} {
		for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
			if code := send(method, "/auth/logout", from); code != http.StatusForbidden {
				t.Errorf("%s /auth/logout from %q: %d, want 403", method, from, code)
			}
		}
	}

	if code := send("POST", "/auth/logout", origin); code != http.StatusSeeOther {
		t.Errorf("same-origin logout: %d, want 303", code)
	}
	// Reading is fine from anywhere; the browser keeps the answer from other sites.
	if code := send("GET", "/api/me", "https://evil.example.com"); code != http.StatusUnauthorized {
		t.Errorf("cross-site GET /api/me: %d, want 401", code)
	}
}

func TestSessionRoutesNeedSignIn(t *testing.T) {
	h := newHandler(t, prodConfig(t), discard)
	for _, path := range []string{"/api/sessions", "/api/sessions/q8Zr3vKfT0aW1nYbLx5uHg/messages", "/api/sessions/q8Zr3vKfT0aW1nYbLx5uHg/viewers"} {
		req := httptest.NewRequest("POST", path, strings.NewReader(`{"hostSecret":"x"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("POST %s signed out: %d, want 401", path, rec.Code)
		}
		checkSecurityHeaders(t, "POST "+path, rec.Header(), true)

		req = httptest.NewRequest("POST", path, nil)
		req.Header.Set("Origin", "https://evil.example.com")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("POST %s cross-site: %d, want 403", path, rec.Code)
		}
	}
}

func TestSignInRoutesWithoutProvider(t *testing.T) {
	h := newHandler(t, prodConfig(t), discard)
	if rec := do(h, "GET", "/auth/login", nil); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("/auth/login with no provider: %d, want 503", rec.Code)
	}
	if rec := do(h, "GET", "/api/me", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("/api/me: %d, want 401", rec.Code)
	}
}

func TestClientIP(t *testing.T) {
	tests := []struct {
		name        string
		remote      string
		xff         []string
		behindProxy bool
		want        string
	}{
		{"direct", "198.51.100.7:5555", nil, false, "198.51.100.7"},
		{"direct ignores the header", "198.51.100.7:5555", []string{"203.0.113.9"}, false, "198.51.100.7"},
		{"behind proxy", "172.18.0.5:40000", []string{"198.51.100.7"}, true, "198.51.100.7"},
		{"behind proxy takes the last entry", "172.18.0.5:40000", []string{"203.0.113.9, 198.51.100.7"}, true, "198.51.100.7"},
		{"behind proxy takes the last header", "172.18.0.5:40000", []string{"203.0.113.9", "198.51.100.7"}, true, "198.51.100.7"},
		{"IPv6", "[2001:db8::1]:5555", nil, false, "2001:db8::1"},
		{"IPv4-mapped IPv6", "172.18.0.5:40000", []string{"::ffff:198.51.100.7"}, true, "198.51.100.7"},
		{"no header falls back", "172.18.0.5:40000", nil, true, "172.18.0.5"},
		{"garbage falls back", "172.18.0.5:40000", []string{"<script>"}, true, "172.18.0.5"},
		{"empty last entry falls back", "172.18.0.5:40000", []string{"198.51.100.7,"}, true, "172.18.0.5"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = tt.remote
			for _, v := range tt.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			if got := clientIP(r, tt.behindProxy); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// The client IP is logged only when the operator asks for it.
func TestLogClientIP(t *testing.T) {
	for _, logIP := range []bool{false, true} {
		var buf bytes.Buffer
		cfg := prodConfig(t)
		cfg.BehindProxy, cfg.LogClientIP = true, logIP
		h := newHandler(t, cfg, slog.New(slog.NewJSONHandler(&buf, nil)))
		req := httptest.NewRequest("GET", "/healthz", nil)
		req.Header.Set("X-Forwarded-For", "198.51.100.7")
		h.ServeHTTP(httptest.NewRecorder(), req)
		if got := strings.Contains(buf.String(), `"ip":"198.51.100.7"`); got != logIP {
			t.Errorf("LogClientIP=%v: log %s", logIP, buf.String())
		}
	}
}
