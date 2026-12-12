package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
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

func pemKey(t *testing.T, key any) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func ecKey(t *testing.T, curve elliptic.Curve) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// ValidEnv returns a complete, valid environment, as `just keys` makes it.
func validEnv(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{
		"HOLLER_PUBLIC_URL":        "https://holler.example.com",
		"HOLLER_SESSION_KEY":       randKey(t, 32),
		"HOLLER_COOKIE_KEYS":       randKey(t, 64),
		"HOLLER_TOKEN_SIGNING_KEY": pemKey(t, ecKey(t, elliptic.P256())),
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
	if len(cfg.SessionKey) != 32 || len(cfg.CookieKeys) != 2 || cfg.TokenSigningKey == nil {
		t.Errorf("keys not loaded: %d, %d, %v", len(cfg.SessionKey), len(cfg.CookieKeys), cfg.TokenSigningKey != nil)
	}
}

func TestLoadAcceptsEscapedNewlinesAndSEC1(t *testing.T) {
	env := validEnv(t)
	env["HOLLER_TOKEN_SIGNING_KEY"] = strings.ReplaceAll(env["HOLLER_TOKEN_SIGNING_KEY"], "\n", `\n`)
	if _, err := Load(getenv(env)); err != nil {
		t.Errorf("escaped newlines: %v", err)
	}

	der, err := x509.MarshalECPrivateKey(ecKey(t, elliptic.P256()))
	if err != nil {
		t.Fatal(err)
	}
	env["HOLLER_TOKEN_SIGNING_KEY"] = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
	if _, err := Load(getenv(env)); err != nil {
		t.Errorf("SEC 1 key: %v", err)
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
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p256 := ecKey(t, elliptic.P256())
	pubDER, err := x509.MarshalPKIXPublicKey(&p256.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	publicPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))

	tests := []struct {
		name, key, value string
	}{
		{"missing public URL", "HOLLER_PUBLIC_URL", ""},
		{"plain http public URL", "HOLLER_PUBLIC_URL", "http://holler.example.com"},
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
		{"missing signing key", "HOLLER_TOKEN_SIGNING_KEY", ""},
		{"signing key not PEM", "HOLLER_TOKEN_SIGNING_KEY", "replace-me"},
		{"public key as signing key", "HOLLER_TOKEN_SIGNING_KEY", publicPEM},
		{"P-384 signing key", "HOLLER_TOKEN_SIGNING_KEY", pemKey(t, ecKey(t, elliptic.P384()))},
		{"RSA signing key", "HOLLER_TOKEN_SIGNING_KEY", pemKey(t, rsaKey)},
		{"corrupt signing key", "HOLLER_TOKEN_SIGNING_KEY", "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"},
		{"bad dev flag", "HOLLER_DEV", "maybe"},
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
	for _, name := range []string{"HOLLER_PUBLIC_URL", "HOLLER_SESSION_KEY", "HOLLER_COOKIE_KEYS", "HOLLER_TOKEN_SIGNING_KEY"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error doesn't mention %s: %v", name, err)
		}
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
