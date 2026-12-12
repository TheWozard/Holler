package config

import (
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Addr != ":8080" {
		t.Errorf("Addr = %q, want :8080", cfg.Addr)
	}
	if cfg.Dev {
		t.Error("Dev = true, want false")
	}
}

func TestLoadDev(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"HOLLER_DEV":         "true",
		"CENTRIFUGO_URL":     "http://localhost:8000",
		"HOLLER_DEV_WEB_URL": "http://localhost:5173",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Dev || cfg.CentrifugoURL.Host != "localhost:8000" || cfg.DevWebURL.Host != "localhost:5173" {
		t.Errorf("unexpected config: %+v", cfg)
	}
}

func TestLoadRefused(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"bad dev flag", map[string]string{"HOLLER_DEV": "maybe"}, "HOLLER_DEV"},
		{"dev without centrifugo", map[string]string{"HOLLER_DEV": "1", "HOLLER_DEV_WEB_URL": "http://localhost:5173"}, "CENTRIFUGO_URL"},
		{"dev without web", map[string]string{"HOLLER_DEV": "1", "CENTRIFUGO_URL": "http://localhost:8000"}, "HOLLER_DEV_WEB_URL"},
		{"dev with bad scheme", map[string]string{"HOLLER_DEV": "1", "CENTRIFUGO_URL": "ws://localhost:8000", "HOLLER_DEV_WEB_URL": "http://localhost:5173"}, "CENTRIFUGO_URL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(env(tt.env))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want one naming %s", err, tt.want)
			}
		})
	}
}

func TestLoopbackAddr(t *testing.T) {
	for in, want := range map[string]string{
		":8080":          "127.0.0.1:8080",
		"0.0.0.0:9000":   "127.0.0.1:9000",
		"[::]:9000":      "127.0.0.1:9000",
		"127.0.0.1:8080": "127.0.0.1:8080",
	} {
		if got := LoopbackAddr(in); got != want {
			t.Errorf("LoopbackAddr(%q) = %q, want %q", in, got, want)
		}
	}
}
