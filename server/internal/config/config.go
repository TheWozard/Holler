// Package config loads holler's settings from the environment. holler
// refuses to start if a key is missing or weak. Errors name the variable but
// never include its value.
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

const (
	// SessionKeyMinBytes is the shortest HMAC key accepted for host secrets.
	SessionKeyMinBytes = 32
	// CookieKeyBytes is one login cookie key: 32 bytes to sign, 32 to encrypt.
	CookieKeyBytes = 64
	// CentrifugoAPIKeyMinChars is the shortest Centrifugo API key accepted.
	CentrifugoAPIKeyMinChars = 32
)

// Config holds holler's settings.
type Config struct {
	// Addr is the address to listen on, such as ":8080".
	Addr string

	// PublicURL is holler's public origin, such as https://holler.example.com.
	PublicURL *url.URL

	// SessionKey is the HMAC key for host secrets.
	SessionKey []byte
	// CookieKeys are the login cookie keys, newest first. Older keys still
	// verify cookies during rotation.
	CookieKeys [][]byte
	// CentrifugoAPIURL is Centrifugo's server API, on its internal port,
	// such as http://centrifugo:9000. holler publishes the host's messages
	// through it.
	CentrifugoAPIURL *url.URL
	// CentrifugoAPIKey is the server API's key. Only holler and Centrifugo
	// hold it.
	CentrifugoAPIKey string

	// OIDC is the login provider. Nil when none is configured, which turns
	// host sign-in off: holler still starts, so the stack can run before the
	// provider is set up.
	OIDC *OIDC

	// Dev turns on dev mode: holler proxies WebSockets to Centrifugo and the
	// front end to the Vite dev server, standing in for the edge proxy.
	Dev bool
	// BehindProxy says holler is only reachable through the edge proxy,
	// which sets X-Forwarded-For to the client's address. holler then takes
	// the client IP from that header; otherwise from the connection.
	BehindProxy bool
	// LogClientIP adds the client IP to request logs. Off by default: an IP
	// is personal data, and nothing needs it in the logs.
	LogClientIP bool

	// CentrifugoURL is where WebSockets go in dev mode.
	CentrifugoURL *url.URL
	// DevWebURL is the Vite dev server, used in dev mode.
	DevWebURL *url.URL
}

// OIDC holds the login provider's settings.
type OIDC struct {
	// IssuerURL is the provider's issuer, exactly as its discovery document
	// gives it.
	IssuerURL    string
	ClientID     string
	ClientSecret string
	// InternalURL, if set, is where holler reaches the provider: its requests
	// for the issuer's origin go here instead, such as http://pocket-id:1411
	// inside Docker when the issuer's public address only works from outside.
	// Tokens are still checked against IssuerURL.
	InternalURL string
}

// Addr returns the listen address alone, for commands such as healthcheck
// that don't need the keys.
func Addr(getenv func(string) string) string {
	if a := getenv("HOLLER_ADDR"); a != "" {
		return a
	}
	return ":8080"
}

// Load reads and checks the config through getenv, usually os.Getenv. It
// reports every problem it finds, not just the first.
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{Addr: Addr(getenv)}
	var errs []error
	check := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	var err error
	cfg.PublicURL, err = publicURL(getenv("HOLLER_PUBLIC_URL"))
	check(err)
	cfg.SessionKey, err = sessionKey(getenv("HOLLER_SESSION_KEY"))
	check(err)
	cfg.CookieKeys, err = CookieKeys(getenv("HOLLER_COOKIE_KEYS"))
	check(err)
	cfg.CentrifugoAPIURL, err = centrifugoAPIURL(getenv("HOLLER_CENTRIFUGO_API_URL"))
	check(err)
	cfg.CentrifugoAPIKey, err = centrifugoAPIKey(getenv("HOLLER_CENTRIFUGO_API_KEY"))
	check(err)
	cfg.OIDC, err = oidcConfig(getenv)
	check(err)

	cfg.Dev, err = boolVar(getenv, "HOLLER_DEV")
	check(err)
	cfg.BehindProxy, err = boolVar(getenv, "HOLLER_BEHIND_PROXY")
	check(err)
	cfg.LogClientIP, err = boolVar(getenv, "HOLLER_LOG_CLIENT_IP")
	check(err)
	if cfg.Dev {
		cfg.CentrifugoURL, err = devURL("CENTRIFUGO_URL", getenv("CENTRIFUGO_URL"))
		check(err)
		cfg.DevWebURL, err = devURL("HOLLER_DEV_WEB_URL", getenv("HOLLER_DEV_WEB_URL"))
		check(err)
	}

	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return cfg, nil
}

// SecureOrigin reports whether the public URL is HTTPS. Only localhost may
// use plain HTTP, for development.
func (c Config) SecureOrigin() bool { return c.PublicURL.Scheme == "https" }

func publicURL(v string) (*url.URL, error) {
	const name = "HOLLER_PUBLIC_URL"
	if v == "" {
		return nil, fmt.Errorf("%s is required", name)
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("%s: want an origin such as https://holler.example.com", name)
	}
	// Centrifugo compares the token issuer and the browser's Origin with
	// this exact string, so it must already be in origin form.
	if u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.Fragment != "" || strings.HasSuffix(v, "?") {
		return nil, fmt.Errorf("%s: want an origin only, with no path (not even a trailing /), query or fragment", name)
	}
	if (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "http" && u.Port() == "80") {
		return nil, fmt.Errorf("%s: leave out the default port, as browsers do in the Origin header", name)
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && IsLoopbackHost(u.Hostname()):
	default:
		return nil, fmt.Errorf("%s: must use https (plain http is only allowed for localhost)", name)
	}
	return u, nil
}

// Origin returns the public URL as a browser's Origin header gives it.
func (c Config) Origin() string { return c.PublicURL.Scheme + "://" + c.PublicURL.Host }

// IsLoopbackHost reports whether host is localhost, a name under .localhost
// (such as auth.localhost), or a loopback address. Those names always mean
// this machine (RFC 6761), and browsers treat them as secure over plain http.
func IsLoopbackHost(host string) bool {
	host = strings.ToLower(host)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func oidcConfig(getenv func(string) string) (*OIDC, error) {
	o := OIDC{
		IssuerURL:    getenv("OIDC_ISSUER_URL"),
		ClientID:     getenv("OIDC_CLIENT_ID"),
		ClientSecret: getenv("OIDC_CLIENT_SECRET"),
		InternalURL:  getenv("OIDC_INTERNAL_URL"),
	}
	// The internal URL alone doesn't turn sign-in on: .env can carry it
	// before Holler's client exists at the provider.
	if (o == OIDC{InternalURL: o.InternalURL}) {
		return nil, nil
	}
	var errs []error
	for name, v := range map[string]string{
		"OIDC_ISSUER_URL": o.IssuerURL, "OIDC_CLIENT_ID": o.ClientID, "OIDC_CLIENT_SECRET": o.ClientSecret,
	} {
		if v == "" {
			errs = append(errs, fmt.Errorf("%s is required when any OIDC_* variable is set", name))
		}
	}
	if o.IssuerURL != "" {
		u, err := url.Parse(o.IssuerURL)
		switch {
		case err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "":
			errs = append(errs, errors.New("OIDC_ISSUER_URL: want an https URL with no query or fragment"))
		case u.Scheme != "https" && !(u.Scheme == "http" && IsLoopbackHost(u.Hostname())):
			errs = append(errs, errors.New("OIDC_ISSUER_URL: must use https (plain http is only allowed for localhost)"))
		}
	}
	if o.InternalURL != "" {
		u, err := url.Parse(o.InternalURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
			u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			errs = append(errs, errors.New("OIDC_INTERNAL_URL: want an http or https origin, such as http://pocket-id:1411"))
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return &o, nil
}

func decodeKey(v string) ([]byte, error) {
	return base64.RawURLEncoding.Strict().DecodeString(strings.TrimSpace(v))
}

func sessionKey(v string) ([]byte, error) {
	const name = "HOLLER_SESSION_KEY"
	if v == "" {
		return nil, fmt.Errorf("%s is required (run `just keys`)", name)
	}
	key, err := decodeKey(v)
	if err != nil {
		return nil, fmt.Errorf("%s: want unpadded base64url", name)
	}
	if len(key) < SessionKeyMinBytes {
		return nil, fmt.Errorf("%s: too short, want at least %d bytes", name, SessionKeyMinBytes)
	}
	return key, nil
}

// CookieKeys parses HOLLER_COOKIE_KEYS: comma-separated keys, newest first.
func CookieKeys(v string) ([][]byte, error) {
	const name = "HOLLER_COOKIE_KEYS"
	if strings.TrimSpace(v) == "" {
		return nil, fmt.Errorf("%s is required (run `just keys`)", name)
	}
	var keys [][]byte
	for i, part := range strings.Split(v, ",") {
		key, err := decodeKey(part)
		if err != nil {
			return nil, fmt.Errorf("%s: key %d: want unpadded base64url", name, i+1)
		}
		if len(key) != CookieKeyBytes {
			return nil, fmt.Errorf("%s: key %d: want exactly %d bytes", name, i+1, CookieKeyBytes)
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// boolVar reads an optional true/false setting; unset is false.
func boolVar(getenv func(string) string, name string) (bool, error) {
	v := getenv(name)
	if v == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s: want true or false", name)
	}
	return b, nil
}

func centrifugoAPIURL(v string) (*url.URL, error) {
	const name = "HOLLER_CENTRIFUGO_API_URL"
	if v == "" {
		return nil, fmt.Errorf("%s is required", name)
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return nil, fmt.Errorf("%s: want an http or https origin, such as http://centrifugo:9000", name)
	}
	u.Path = ""
	return u, nil
}

func centrifugoAPIKey(v string) (string, error) {
	const name = "HOLLER_CENTRIFUGO_API_KEY"
	if v == "" {
		return "", fmt.Errorf("%s is required (run `just keys`)", name)
	}
	if len(v) < CentrifugoAPIKeyMinChars || strings.ContainsAny(v, " \t\r\n") {
		return "", fmt.Errorf("%s: want at least %d characters and no spaces", name, CentrifugoAPIKeyMinChars)
	}
	return v, nil
}

func devURL(name, v string) (*url.URL, error) {
	if v == "" {
		return nil, fmt.Errorf("%s is required in dev mode", name)
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%s: want an http or https URL with a host", name)
	}
	return u, nil
}

// LoopbackAddr turns a listen address such as ":8080" into one a local
// client can dial, such as "127.0.0.1:8080".
func LoopbackAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}
