package config

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
)

func randKey(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// ValidEnv returns a complete, valid environment, as `just keys` makes it.
func validEnv(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{
		"HOLLER_PUBLIC_URL":         "https://holler.example.com",
		"HOLLER_SESSION_KEY":        randKey(t, 32),
		"HOLLER_COOKIE_KEYS":        randKey(t, 64),
		"HOLLER_CENTRIFUGO_API_URL": "http://centrifugo:9000",
		"HOLLER_CENTRIFUGO_API_KEY": randKey(t, 32),
	}
}

func getenv(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadValid(t *testing.T) {
	env := validEnv(t)
	env["HOLLER_COOKIE_KEYS"] = randKey(t, 64) + "," + randKey(t, 64)
	cfg, err := Load(getenv(env))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Addr != ":8080" || cfg.Dev {
		t.Errorf("defaults: Addr = %q, Dev = %v", cfg.Addr, cfg.Dev)
	}
	if cfg.PublicURL.String() != "https://holler.example.com" || !cfg.SecureOrigin() {
		t.Errorf("PublicURL = %v", cfg.PublicURL)
	}
	if len(cfg.SessionKey) != 32 || len(cfg.CookieKeys) != 2 || cfg.CentrifugoAPIKey != env["HOLLER_CENTRIFUGO_API_KEY"] {
		t.Errorf("keys not loaded: %d, %d, %v", len(cfg.SessionKey), len(cfg.CookieKeys), cfg.CentrifugoAPIKey != "")
	}
	if cfg.CentrifugoAPIURL.String() != "http://centrifugo:9000" {
		t.Errorf("CentrifugoAPIURL = %v", cfg.CentrifugoAPIURL)
	}
}

// Origin is exactly HOLLER_PUBLIC_URL, which Centrifugo also reads as is.
func TestOriginIsThePublicURL(t *testing.T) {
	for _, in := range []string{"https://holler.example.com", "https://localhost:8443", "http://localhost:8080"} {
		env := validEnv(t)
		env["HOLLER_PUBLIC_URL"] = in
		cfg, err := Load(getenv(env))
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if got := cfg.Origin(); got != in {
			t.Errorf("Origin() = %q, want %q", got, in)
		}
	}
}

func TestLoadPublicURL(t *testing.T) {
	for _, ok := range []string{
		"https://holler.example.com",
		"https://localhost:8443",
		"http://localhost:8080",
		"http://127.0.0.1:8080",
		"http://holler.localhost:8088",
	} {
		env := validEnv(t)
		env["HOLLER_PUBLIC_URL"] = ok
		cfg, err := Load(getenv(env))
		if err != nil {
			t.Errorf("%s: %v", ok, err)
			continue
		}
		if cfg.PublicURL.Path != "" {
			t.Errorf("%s: path %q kept", ok, cfg.PublicURL.Path)
		}
	}
}

// Every missing or weak setting stops startup, and the error names it.
func TestLoadRefused(t *testing.T) {
	tests := []struct {
		name, key, value string
	}{
		{"missing public URL", "HOLLER_PUBLIC_URL", ""},
		{"plain http public URL", "HOLLER_PUBLIC_URL", "http://holler.example.com"},
		{"plain http public URL that only starts with localhost", "HOLLER_PUBLIC_URL", "http://localhost.example.com"},
		{"plain http public URL that only ends in localhost", "HOLLER_PUBLIC_URL", "http://notlocalhost:8080"},
		{"public URL with a path", "HOLLER_PUBLIC_URL", "https://example.com/holler"},
		{"public URL with a trailing slash", "HOLLER_PUBLIC_URL", "https://example.com/"},
		{"public URL with the default https port", "HOLLER_PUBLIC_URL", "https://example.com:443"},
		{"public URL with the default http port", "HOLLER_PUBLIC_URL", "http://localhost:80"},
		{"public URL with a query", "HOLLER_PUBLIC_URL", "https://example.com?x=1"},
		{"public URL with user info", "HOLLER_PUBLIC_URL", "https://user:pw@example.com"},
		{"relative public URL", "HOLLER_PUBLIC_URL", "holler.example.org"},
		{"missing session key", "HOLLER_SESSION_KEY", ""},
		{"short session key", "HOLLER_SESSION_KEY", randKey(t, 31)},
		{"placeholder session key", "HOLLER_SESSION_KEY", "replace-me"},
		{"padded session key", "HOLLER_SESSION_KEY", base64.URLEncoding.EncodeToString(make([]byte, 32))},
		{"missing cookie keys", "HOLLER_COOKIE_KEYS", ""},
		{"short cookie key", "HOLLER_COOKIE_KEYS", randKey(t, 32)},
		{"long cookie key", "HOLLER_COOKIE_KEYS", randKey(t, 96)},
		{"one bad cookie key of two", "HOLLER_COOKIE_KEYS", randKey(t, 64) + "," + randKey(t, 16)},
		{"empty cookie key in list", "HOLLER_COOKIE_KEYS", randKey(t, 64) + ","},
		{"missing Centrifugo API URL", "HOLLER_CENTRIFUGO_API_URL", ""},
		{"Centrifugo API URL without scheme", "HOLLER_CENTRIFUGO_API_URL", "relay.internal:9000"},
		{"Centrifugo API URL with a path", "HOLLER_CENTRIFUGO_API_URL", "http://centrifugo:9000/api"},
		{"Centrifugo API URL with a query", "HOLLER_CENTRIFUGO_API_URL", "http://centrifugo:9000?x=1"},
		{"Centrifugo API URL with user info", "HOLLER_CENTRIFUGO_API_URL", "http://user:pw@centrifugo:9000"},
		{"missing Centrifugo API key", "HOLLER_CENTRIFUGO_API_KEY", ""},
		{"placeholder Centrifugo API key", "HOLLER_CENTRIFUGO_API_KEY", "replace-me"},
		{"short Centrifugo API key", "HOLLER_CENTRIFUGO_API_KEY", strings.Repeat("k", 31)},
		{"Centrifugo API key with a space", "HOLLER_CENTRIFUGO_API_KEY", strings.Repeat("k", 32) + " x"},
		{"bad dev flag", "HOLLER_DEV", "maybe"},
		{"bad behind-proxy flag", "HOLLER_BEHIND_PROXY", "yes please"},
		{"bad log-IP flag", "HOLLER_LOG_CLIENT_IP", "sometimes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := validEnv(t)
			env[tt.key] = tt.value
			_, err := Load(getenv(env))
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), tt.key) {
				t.Errorf("error %q doesn't name %s", err, tt.key)
			}
			if len(tt.value) >= 8 && strings.Contains(err.Error(), tt.value) {
				t.Errorf("error includes the value")
			}
		})
	}
}

func TestLoadReportsEveryProblem(t *testing.T) {
	_, err := Load(getenv(nil))
	if err == nil {
		t.Fatal("Load succeeded with an empty environment")
	}
	for _, name := range []string{"HOLLER_PUBLIC_URL", "HOLLER_SESSION_KEY", "HOLLER_COOKIE_KEYS", "HOLLER_CENTRIFUGO_API_URL", "HOLLER_CENTRIFUGO_API_KEY"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error doesn't mention %s: %v", name, err)
		}
	}
}

func TestLoadFlags(t *testing.T) {
	env := validEnv(t)
	cfg, err := Load(getenv(env))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BehindProxy || cfg.LogClientIP {
		t.Errorf("flags on by default: %+v", cfg)
	}
	env["HOLLER_BEHIND_PROXY"] = "true"
	env["HOLLER_LOG_CLIENT_IP"] = "1"
	if cfg, err = Load(getenv(env)); err != nil {
		t.Fatal(err)
	}
	if !cfg.BehindProxy || !cfg.LogClientIP {
		t.Errorf("flags not read: %+v", cfg)
	}
}

func TestLoadDev(t *testing.T) {
	env := validEnv(t)
	env["HOLLER_DEV"] = "true"
	if _, err := Load(getenv(env)); err == nil ||
		!strings.Contains(err.Error(), "CENTRIFUGO_URL") || !strings.Contains(err.Error(), "HOLLER_DEV_WEB_URL") {
		t.Errorf("dev without proxy targets: err = %v", err)
	}

	env["CENTRIFUGO_URL"] = "http://127.0.0.1:8000"
	env["HOLLER_DEV_WEB_URL"] = "http://127.0.0.1:5173"
	cfg, err := Load(getenv(env))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Dev || cfg.CentrifugoURL.Host != "127.0.0.1:8000" || cfg.DevWebURL.Host != "127.0.0.1:5173" {
		t.Errorf("unexpected dev config: %+v", cfg)
	}

	env["CENTRIFUGO_URL"] = "ws://127.0.0.1:8000"
	if _, err := Load(getenv(env)); err == nil || !strings.Contains(err.Error(), "CENTRIFUGO_URL") {
		t.Errorf("ws scheme: err = %v", err)
	}
}

func TestLoadOIDC(t *testing.T) {
	env := validEnv(t)
	cfg, err := Load(getenv(env))
	if err != nil || cfg.OIDC != nil {
		t.Fatalf("no OIDC settings: OIDC = %+v, err = %v", cfg.OIDC, err)
	}

	env["OIDC_ISSUER_URL"] = "https://auth.example.com"
	env["OIDC_CLIENT_ID"] = "holler"
	env["OIDC_CLIENT_SECRET"] = "s3cret-value"
	cfg, err = Load(getenv(env))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.OIDC == nil || cfg.OIDC.IssuerURL != "https://auth.example.com" || cfg.OIDC.ClientID != "holler" {
		t.Errorf("OIDC = %+v", cfg.OIDC)
	}

	env["OIDC_ISSUER_URL"] = "http://localhost:1411"
	if _, err := Load(getenv(env)); err != nil {
		t.Errorf("localhost issuer: %v", err)
	}
	env["OIDC_ISSUER_URL"] = "http://auth.localhost:8088"
	if _, err := Load(getenv(env)); err != nil {
		t.Errorf("*.localhost issuer: %v", err)
	}
	env["OIDC_ISSUER_URL"] = "http://auth.localhost.example.com"
	if _, err := Load(getenv(env)); err == nil {
		t.Error("plain http issuer outside localhost was accepted")
	}

	env["OIDC_ISSUER_URL"] = "https://auth.localhost:8443"
	env["OIDC_INTERNAL_URL"] = "http://pocket-id:1411"
	cfg, err = Load(getenv(env))
	if err != nil || cfg.OIDC.InternalURL != "http://pocket-id:1411" {
		t.Errorf("internal URL: OIDC = %+v, err = %v", cfg.OIDC, err)
	}
}

func TestLoadOIDCRefused(t *testing.T) {
	full := map[string]string{
		"OIDC_ISSUER_URL":    "https://auth.example.com",
		"OIDC_CLIENT_ID":     "holler",
		"OIDC_CLIENT_SECRET": "s3cret-value",
	}
	tests := []struct{ name, key, value string }{
		{"missing issuer", "OIDC_ISSUER_URL", ""},
		{"missing client ID", "OIDC_CLIENT_ID", ""},
		{"missing client secret", "OIDC_CLIENT_SECRET", ""},
		{"plain http issuer", "OIDC_ISSUER_URL", "http://auth.example.com"},
		{"issuer with a query", "OIDC_ISSUER_URL", "https://auth.example.com?x=1"},
		{"internal URL with a path", "OIDC_INTERNAL_URL", "http://pocket-id:1411/api"},
		{"internal URL without a scheme", "OIDC_INTERNAL_URL", "pocket-id:1411"},
		{"internal URL with user info", "OIDC_INTERNAL_URL", "http://u:p@pocket-id:1411"},
		{"internal URL ftp", "OIDC_INTERNAL_URL", "ftp://pocket-id:1411"},
		{"relative issuer", "OIDC_ISSUER_URL", "auth.example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := validEnv(t)
			for k, v := range full {
				env[k] = v
			}
			env[tt.key] = tt.value
			_, err := Load(getenv(env))
			if err == nil || !strings.Contains(err.Error(), tt.key) {
				t.Errorf("err = %v, want one naming %s", err, tt.key)
			}
			if err != nil && strings.Contains(err.Error(), "s3cret-value") {
				t.Error("error includes the client secret")
			}
		})
	}
}

func TestAddr(t *testing.T) {
	if got := Addr(getenv(nil)); got != ":8080" {
		t.Errorf("default Addr = %q", got)
	}
	if got := Addr(getenv(map[string]string{"HOLLER_ADDR": "127.0.0.1:9000"})); got != "127.0.0.1:9000" {
		t.Errorf("Addr = %q", got)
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
