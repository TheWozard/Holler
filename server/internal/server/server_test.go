package server

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/TheWozard/holler/server/internal/config"
)

var discard = slog.New(slog.DiscardHandler)

func newHandler(t *testing.T, cfg config.Config) http.Handler {
	t.Helper()
	app := fstest.MapFS{"index.html": {Data: []byte("<title>Holler</title>")}}
	h, err := New(cfg, app, discard)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return h
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestHealthz(t *testing.T) {
	rec := get(t, newHandler(t, config.Config{}), "/healthz")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestServesApp(t *testing.T) {
	rec := get(t, newHandler(t, config.Config{}), "/")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Holler") {
		t.Fatalf("status = %d, body = %q", rec.Code, rec.Body.String())
	}
}

func TestDevModeProxies(t *testing.T) {
	backend := func(name string) *url.URL {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, name+" "+r.URL.Path)
		}))
		t.Cleanup(srv.Close)
		u, err := url.Parse(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}

	h := newHandler(t, config.Config{
		Dev:           true,
		CentrifugoURL: backend("centrifugo"),
		DevWebURL:     backend("vite"),
	})

	for path, want := range map[string]string{
		"/connection/websocket": "centrifugo /connection/websocket",
		"/":                     "vite /",
		"/j/abc":                "vite /j/abc",
	} {
		if got := get(t, h, path).Body.String(); got != want {
			t.Errorf("GET %s = %q, want %q", path, got, want)
		}
	}

	// holler still answers its own routes in dev mode.
	if rec := get(t, h, "/healthz"); rec.Body.String() != "ok\n" {
		t.Errorf("GET /healthz = %q", rec.Body.String())
	}
}
